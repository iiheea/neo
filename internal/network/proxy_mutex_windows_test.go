package network

import (
	"fmt"
	"os"
	"runtime"
	"testing"

	"golang.org/x/sys/windows"
)

func TestProxyMutexAcrossGoroutineScheduling(t *testing.T) {
	key := fmt.Sprintf(`Local\Rain-Proxy-Test-%d`, os.Getpid())
	name, err := windows.UTF16PtrFromString(key)
	if err != nil {
		t.Fatal(err)
	}
	guard, err := windows.CreateMutex(nil, false, name)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(guard)
	unlock, err := lockProxyMutex(key)
	if err != nil {
		t.Fatal(err)
	}
	// Use the same competing thread before and after unlock. A dangling
	// mutex would otherwise be destroyed when the last handle closes.
	enter := make(chan struct{})
	states := make(chan uint32, 2)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		for i := 0; i < 2; i++ {
			if i == 1 {
				<-enter
			}
			status, err := windows.WaitForSingleObject(guard, 0)
			if err != nil {
				status = windows.WAIT_FAILED
			}
			if status == windows.WAIT_OBJECT_0 || status == windows.WAIT_ABANDONED {
				windows.ReleaseMutex(guard)
			}
			states <- status
		}
	}()
	before := <-states
	runtime.Gosched()
	unlock()
	close(enter)
	after := <-states
	if before != uint32(windows.WAIT_TIMEOUT) || after != windows.WAIT_OBJECT_0 {
		t.Fatalf("proxy lock states %d then %d", before, after)
	}
}
