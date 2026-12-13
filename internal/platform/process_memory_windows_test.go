//go:build windows

package platform

import (
	"os"
	"os/exec"
	"strconv"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Child has stable, touched resident pages and no GUI or network activity.
func TestMemoryChild(t *testing.T) {
	if os.Getenv("RAIN_MEMORY_CHILD") != "1" {
		return
	}
	pages := make([]byte, 16<<20)
	for i := 0; i < len(pages); i += os.Getpagesize() {
		pages[i] = 71
	}
	if err := os.WriteFile(os.Getenv("RAIN_MEMORY_READY"), []byte(strconv.Itoa(os.Getpid())), 0600); err != nil {
		os.Exit(2)
	}
	var b [1]byte
	os.Stdin.Read(b[:])
	if pages[0] != 71 {
		os.Exit(3)
	}
	os.Exit(0)
}

func TestResidentPrivateReadAndLegacyAgree(t *testing.T) {
	r := &MemoryReader{}
	s := r.Read()
	if !s.Host.Known || s.Host.Bytes == 0 || s.KernelProcesses != 0 || !s.Kernel.Known || s.Kernel.Bytes != 0 {
		t.Fatalf("invalid initial memory: %+v", s)
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_INFORMATION|windows.PROCESS_VM_READ, false, uint32(os.Getpid()))
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	reader := processMemoryReader{}
	reader.legacy(h) // Allocate the reusable page buffer before comparison.
	before := UsageNow()
	legacy := reader.legacy(h)
	after := UsageNow()
	if !before.PrivateKnown || !after.PrivateKnown || !legacy.Known {
		t.Fatal("missing actual resident sample")
	}
	lo, hi := min(before.PrivateWorkingSet, after.PrivateWorkingSet), max(before.PrivateWorkingSet, after.PrivateWorkingSet)
	// Different API calls are not simultaneous; allow touched code/buffers.
	if legacy.Bytes+(2<<20) < lo || legacy.Bytes > hi+(2<<20) {
		t.Fatalf("EX2 %d..%d and nonshared resident page count %d disagree", lo, hi, legacy.Bytes)
	}
	if v := reader.legacy(0); v.Known {
		t.Fatal("invalid handle became measured zero")
	}
	if _, ok, v := reader.read(0); ok || v.Known {
		t.Fatal("read failure became known")
	}
	if unsafe.Offsetof(memoryCounters{}.PrivateWorkingSet) != 80 && strconv.IntSize == 64 {
		t.Fatal("EX counter ABI mismatch")
	}
	t.Logf("pid=%d private resident EX2=%d..%d, page count=%d, commit=%d", os.Getpid(), before.PrivateWorkingSet, after.PrivateWorkingSet, legacy.Bytes, after.PrivateCommit)
}

func TestOwnedMemoryExcludesUntrackedAndRemovesExitedProcesses(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestMemoryChild$")
	ready := t.TempDir() + "\\ready"
	cmd.Env = append(os.Environ(), "RAIN_MEMORY_CHILD=1", "RAIN_MEMORY_READY="+ready)
	HideCommand(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { stdin.Close(); cmd.Process.Kill() }()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("memory child not ready")
		}
		time.Sleep(5 * time.Millisecond)
	}
	r := &MemoryReader{}
	if s := r.Read(); s.KernelProcesses != 0 {
		t.Fatalf("untracked child counted: %+v", s)
	}
	_, changed := MemoryChanges()
	release := trackOwnedProcess(cmd.Process.Pid)
	defer release()
	select {
	case <-changed:
	default:
		t.Fatal("new child did not wake sampler")
	}
	s := r.Read()
	if s.KernelProcesses != 1 || !s.Kernel.Known || s.Kernel.Bytes == 0 {
		t.Fatalf("owned child not measured: %+v", s)
	}
	if s.Kernel.Bytes < 16<<20 {
		t.Fatalf("touched resident pages not included: %+v", s)
	}
	stdin.Close()
	if err = cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	s = r.Read()
	if s.KernelProcesses != 0 || !s.Kernel.Known || s.Kernel.Bytes != 0 {
		t.Fatalf("exited process still counted: %+v", s)
	}
	_, changed = MemoryChanges()
	release()
	release()
	select {
	case <-changed:
	default:
		t.Fatal("release did not wake sampler")
	}
	_, count, _ := MemoryParticipants()
	if count != 0 {
		t.Fatal("handle/participant leaked")
	}
}

func TestIncompleteProcessGroupIsUnknown(t *testing.T) {
	release := trackOwnedProcess(-1)
	defer release()
	s := (&MemoryReader{}).Read()
	if !s.Host.Known || s.KernelProcesses != 1 || s.Kernel.Known || s.Kernel.Bytes != 0 {
		t.Fatalf("incomplete group reported as complete: %+v", s)
	}
}
