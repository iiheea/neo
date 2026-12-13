//go:build windows

package platform

import (
	"runtime"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

var mainWindowTestProcedure = windows.NewCallback(func(h uintptr, m uint32, w, l uintptr) uintptr {
	r, _, _ := trayUser32.NewProc("DefWindowProcW").Call(h, uintptr(m), w, l)
	return r
})

func TestMainWindowLookupSkipsGLFWHelper(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	name := windows.StringToUTF16Ptr("GLFW30")
	if err := registerNativeClass(name, mainWindowTestProcedure, 32512); err != nil {
		t.Fatal(err)
	}
	instance, _, _ := trayKernel32.NewProc("GetModuleHandleW").Call(0)
	var owned []uintptr
	defer func() {
		for i := len(owned) - 1; i >= 0; i-- {
			trayUser32.NewProc("DestroyWindow").Call(owned[i])
		}
	}()
	makeWindow := func(style uintptr) uintptr {
		t.Helper()
		h, _, err := trayUser32.NewProc("CreateWindowExW").Call(0, uintptr(unsafe.Pointer(name)), 0, style, 0, 0, 128, 80, 0, 0, instance, 0)
		if h == 0 {
			t.Fatal(err)
		}
		owned = append(owned, h)
		return h
	}
	main := makeWindow(0x80cf0000)
	makeWindow(0x06c00000) // Same class; no system menu, as GLFW's message helper.
	if got := automatedWindowHandle(); got != main {
		t.Fatalf("resolved helper instead of main: got %#x want %#x", got, main)
	}
	for _, enabled := range []bool{false, true, false, true} {
		if err := ConfigureMainWindowTransitions(enabled); err != nil {
			t.Fatal(err)
		}
	}
}
