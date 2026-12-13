//go:build windows

package platform

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Package initialization runs on Go's startup thread. The runtime deliberately
// parks that thread instead of terminating it, so it cannot own a joinable UI.
var nativeStartupThread = windows.GetCurrentThreadId()

func registerNativeClass(name *uint16, procedure, cursorID uintptr) error {
	// A previous owning thread may already have exited. Ensure registration
	// on each owner, rather than treating one successful RegisterClassEx as a
	// permanent process-level guarantee. An existing class is safe to reuse.
	instance, _, _ := trayKernel32.NewProc("GetModuleHandleW").Call(0)
	cursor, _, _ := trayUser32.NewProc("LoadCursorW").Call(0, cursorID)
	wc := trayWindowClass{Size: uint32(unsafe.Sizeof(trayWindowClass{})), Proc: procedure, Instance: instance, Cursor: cursor, ClassName: name}
	atom, _, err := trayUser32.NewProc("RegisterClassExW").Call(uintptr(unsafe.Pointer(&wc)))
	if atom == 0 && !errors.Is(err, windows.ERROR_CLASS_ALREADY_EXISTS) {
		return err
	}
	return nil
}

type nativeOwner struct {
	handle atomic.Uintptr
	id     uint32
	joined atomic.Bool
	once   sync.Once
	err    error
	stopMu sync.Mutex
	stop   windows.Handle
}

func (n *nativeOwner) start(done chan struct{}, ready chan<- error, run func()) {
	go func() {
		runtime.LockOSThread()
		if windows.GetCurrentThreadId() == nativeStartupThread {
			// Keep the startup thread occupied until the replacement has locked
			// another thread. Do not return m0 with a native USER message queue.
			locked := make(chan struct{})
			go func() {
				runtime.LockOSThread()
				close(locked)
				n.runLocked(done, ready, run)
			}()
			<-locked
			runtime.UnlockOSThread()
			return
		}
		n.runLocked(done, ready, run)
	}()
}

func (n *nativeOwner) runLocked(done chan struct{}, ready chan<- error, run func()) {
	// Intentionally do not UnlockOSThread: Go terminates this dedicated thread
	// when the goroutine returns, releasing its Windows USER message queue.
	defer close(done)
	n.id = windows.GetCurrentThreadId()
	var handle windows.Handle
	if err := windows.DuplicateHandle(windows.CurrentProcess(), windows.CurrentThread(), windows.CurrentProcess(), &handle, windows.SYNCHRONIZE, false, 0); err != nil {
		ready <- fmt.Errorf("无法建立原生窗口线程：%w", err)
		return
	}
	n.handle.Store(uintptr(handle))
	stop, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		ready <- fmt.Errorf("无法建立原生窗口退出事件：%w", err)
		return
	}
	n.stopMu.Lock()
	n.stop = stop
	n.stopMu.Unlock()
	defer func() {
		n.stopMu.Lock()
		windows.CloseHandle(n.stop)
		n.stop = 0
		n.stopMu.Unlock()
	}()
	run()
}

func (n *nativeOwner) requestStop() {
	// SetEvent is a kernel operation. PostMessage from arbitrary Go callers
	// initializes their USER thread state and leaves it in the Go thread pool.
	n.stopMu.Lock()
	if n.stop != 0 {
		windows.SetEvent(n.stop)
	}
	n.stopMu.Unlock()
}

func (n *nativeOwner) nextMessage(msg *trayMessage) bool {
	for {
		// QS_ALLINPUT | MWMO_INPUTAVAILABLE: process queued input and the
		// close event with one blocking wait, without an idle polling timer.
		state, _, _ := trayUser32.NewProc("MsgWaitForMultipleObjectsEx").Call(1, uintptr(unsafe.Pointer(&n.stop)), uintptr(windows.INFINITE), 0x04ff, 4)
		if state != 1 {
			return false
		}
		found, _, _ := trayUser32.NewProc("PeekMessageW").Call(uintptr(unsafe.Pointer(msg)), 0, 0, 0, 1)
		if found != 0 {
			return msg.Message != 0x0012 // WM_QUIT
		}
	}
}

// done means window cleanup finished; the native thread may not yet have
// terminated. Join it as well before Close returns, then release the wait handle.
func (n *nativeOwner) join(done <-chan struct{}) {
	<-done
	n.once.Do(func() {
		handle := windows.Handle(n.handle.Load())
		if handle == 0 {
			return
		}
		state, err := windows.WaitForSingleObject(handle, windows.INFINITE)
		if err != nil {
			n.err = err
		} else if state != windows.WAIT_OBJECT_0 {
			n.err = fmt.Errorf("原生窗口线程未退出：%d", state)
		} else {
			n.joined.Store(true)
		}
		if err := windows.CloseHandle(handle); n.err == nil {
			n.err = err
		}
		n.handle.Store(0)
	})
}
