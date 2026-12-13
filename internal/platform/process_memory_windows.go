//go:build windows

package platform

import (
	"os"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// MemoryValue is resident private RAM, never private commit or Go heap size.
// Unknown and a measured zero are deliberately different states.
type MemoryValue struct {
	Bytes uint64 `json:"bytes"`
	Known bool   `json:"known"`
}

type MemorySample struct {
	Host            MemoryValue `json:"host"`
	Kernel          MemoryValue `json:"kernel"`
	KernelProcesses int         `json:"kernel_processes"`
	Generation      uint64      `json:"generation"`
	SampledAt       time.Time   `json:"sampled_at"`
}

var ownedMemory = struct {
	sync.Mutex
	processes  map[*ownedMemoryProcess]struct{}
	generation uint64
	changed    chan struct{}
}{processes: make(map[*ownedMemoryProcess]struct{}), changed: make(chan struct{})}

type ownedMemoryProcess struct {
	mu     sync.Mutex
	handle windows.Handle
}

func memoryParticipantsChangedLocked() {
	ownedMemory.generation++
	close(ownedMemory.changed)
	ownedMemory.changed = make(chan struct{})
}

// Called only after assigning a child to this instance's kill-on-close job.
// Retain a handle, not a PID lookup on every sample: PID reuse cannot make an
// unrelated process appear in the total. Failure to query is an unknown member.
func trackOwnedProcess(pid int) func() {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_INFORMATION|windows.PROCESS_VM_READ|windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		h, _ = windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, uint32(pid))
	}
	p := &ownedMemoryProcess{handle: h}
	ownedMemory.Lock()
	ownedMemory.processes[p] = struct{}{}
	memoryParticipantsChangedLocked()
	ownedMemory.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			ownedMemory.Lock()
			delete(ownedMemory.processes, p)
			memoryParticipantsChangedLocked()
			ownedMemory.Unlock()
			p.mu.Lock()
			if p.handle != 0 {
				windows.CloseHandle(p.handle)
				p.handle = 0
			}
			p.mu.Unlock()
		})
	}
}

// MemoryChanges reads only local bookkeeping; it does not enumerate processes.
func MemoryChanges() (uint64, <-chan struct{}) {
	gen, _, changed := MemoryParticipants()
	return gen, changed
}

func MemoryParticipants() (uint64, int, <-chan struct{}) {
	ownedMemory.Lock()
	defer ownedMemory.Unlock()
	return ownedMemory.generation, len(ownedMemory.processes), ownedMemory.changed
}

// A reader owns its reusable legacy page buffer; never share it concurrently.
// Current Windows uses EX2 (one fixed-size API read per process). Older Windows
// falls back to counting resident nonshared pages, with a bounded buffer.
type MemoryReader struct{ reader processMemoryReader }

func (r *MemoryReader) Read() MemorySample {
	ownedMemory.Lock()
	s := MemorySample{Generation: ownedMemory.generation, SampledAt: time.Now(), Kernel: MemoryValue{Known: true}}
	participants := make([]*ownedMemoryProcess, 0, len(ownedMemory.processes))
	for p := range ownedMemory.processes {
		participants = append(participants, p)
	}
	ownedMemory.Unlock()
	_, _, s.Host = r.reader.read(windows.CurrentProcess())
	for _, p := range participants {
		p.mu.Lock()
		if p.handle != 0 {
			state, err := windows.WaitForSingleObject(p.handle, 0)
			if err == nil && state == windows.WAIT_OBJECT_0 {
				p.mu.Unlock()
				continue
			}
		}
		s.KernelProcesses++
		_, _, value := r.reader.read(p.handle)
		p.mu.Unlock()
		if !value.Known {
			s.Kernel.Known = false
		}
		s.Kernel.Bytes += value.Bytes
	}
	if !s.Kernel.Known {
		s.Kernel.Bytes = 0
	} // Never publish an incomplete sum.
	return s
}

type memoryCounters struct {
	Size, PageFaults                                                                                                         uint32
	PeakWorkingSet, WorkingSet, PeakPaged, Paged, PeakNonPaged, NonPaged, Pagefile, PeakPagefile, Private, PrivateWorkingSet uintptr
	SharedCommit                                                                                                             uint64
}

var memoryInfoProc = windows.NewLazySystemDLL("kernel32.dll").NewProc("K32GetProcessMemoryInfo")
var queryWorkingSetProc = windows.NewLazySystemDLL("psapi.dll").NewProc("QueryWorkingSet")

type processMemoryReader struct{ pages []uintptr }

func (r *processMemoryReader) read(h windows.Handle) (memoryCounters, bool, MemoryValue) {
	c := memoryCounters{}
	if h == 0 {
		return c, false, MemoryValue{}
	}
	c.Size = uint32(unsafe.Sizeof(c))
	ok, _, _ := memoryInfoProc.Call(uintptr(h), uintptr(unsafe.Pointer(&c)), uintptr(c.Size))
	if ok != 0 && c.PrivateWorkingSet <= c.WorkingSet && (c.PrivateWorkingSet > 0 || c.WorkingSet == 0) {
		return c, true, MemoryValue{Bytes: uint64(c.PrivateWorkingSet), Known: true}
	}
	if ok == 0 {
		c = memoryCounters{Size: uint32(unsafe.Offsetof(c.PrivateWorkingSet))}
		ok, _, _ = memoryInfoProc.Call(uintptr(h), uintptr(unsafe.Pointer(&c)), uintptr(c.Size))
	}
	return c, ok != 0, r.legacy(h)
}

func (r *processMemoryReader) legacy(h windows.Handle) MemoryValue {
	if h == 0 {
		return MemoryValue{}
	}
	const maxBytes = 16 << 20
	word := int(unsafe.Sizeof(uintptr(0)))
	if len(r.pages) == 0 {
		r.pages = make([]uintptr, (64<<10)/word)
	}
	for len(r.pages)*word <= maxBytes {
		r.pages[0] = 0
		ok, _, err := queryWorkingSetProc.Call(uintptr(h), uintptr(unsafe.Pointer(&r.pages[0])), uintptr(len(r.pages)*word))
		if ok != 0 {
			n := r.pages[0]
			if n >= uintptr(len(r.pages)) {
				return MemoryValue{}
			}
			private := uint64(0)
			for _, flags := range r.pages[1 : n+1] {
				if flags&0x100 == 0 {
					private++
				}
			}
			return MemoryValue{Bytes: private * uint64(os.Getpagesize()), Known: true}
		}
		if err != windows.ERROR_BAD_LENGTH {
			return MemoryValue{}
		}
		required := r.pages[0]
		if required > maxBytes/uintptr(word)-1 {
			return MemoryValue{}
		}
		next := max(len(r.pages)*2, int(required)+1+(64<<10)/word)
		if next > maxBytes/word {
			return MemoryValue{}
		}
		r.pages = make([]uintptr, next)
	}
	return MemoryValue{}
}
