//go:build windows

package platform

import (
	"fmt"
	"golang.org/x/sys/windows"
	"unsafe"
)

var testUser32 = windows.NewLazySystemDLL("user32.dll")

type AutomatedWindowState struct {
	Left, Top, Right, Bottom int32
	ForegroundPID            uint32
	Visible, Minimized       bool
}

func automatedWindowHandle() uintptr {
	hwnd, _, _ := testUser32.NewProc("GetTopWindow").Call(0)
	for count := 0; hwnd != 0 && count < 4096; count++ {
		var owner uint32
		testUser32.NewProc("GetWindowThreadProcessId").Call(hwnd, uintptr(unsafe.Pointer(&owner)))
		if owner == windows.GetCurrentProcessId() {
			var className [256]uint16
			testUser32.NewProc("GetClassNameW").Call(hwnd, uintptr(unsafe.Pointer(&className[0])), uintptr(len(className)))
			style, _, _ := testUser32.NewProc("GetWindowLongPtrW").Call(hwnd, ^uintptr(15)) // GWL_STYLE=-16
			// GLFW also creates a small helper HWND with the same class. It can
			// precede the real window while the latter is minimized. Only the
			// application window has the system-menu capability.
			if windows.UTF16ToString(className[:]) == "GLFW30" && style&0x00080000 != 0 {
				return hwnd
			}
		}
		hwnd, _, _ = testUser32.NewProc("GetWindow").Call(hwnd, 2)
	}
	return 0
}

// Read-only evidence. Tests never show or activate their native window.
func AutomatedWindowStateNow() (AutomatedWindowState, error) {
	var state AutomatedWindowState
	hwnd := automatedWindowHandle()
	if hwnd == 0 {
		return state, fmt.Errorf("automated render window not found")
	}
	var bounds struct{ Left, Top, Right, Bottom int32 }
	testUser32.NewProc("GetWindowRect").Call(hwnd, uintptr(unsafe.Pointer(&bounds)))
	state.Left, state.Top, state.Right, state.Bottom = bounds.Left, bounds.Top, bounds.Right, bounds.Bottom
	visible, _, _ := testUser32.NewProc("IsWindowVisible").Call(hwnd)
	state.Visible = visible != 0
	minimized, _, _ := testUser32.NewProc("IsIconic").Call(hwnd)
	state.Minimized = minimized != 0
	foreground, _, _ := testUser32.NewProc("GetForegroundWindow").Call()
	testUser32.NewProc("GetWindowThreadProcessId").Call(foreground, uintptr(unsafe.Pointer(&state.ForegroundPID)))
	if state.Visible {
		return state, fmt.Errorf("automated render window is visible")
	}
	if state.ForegroundPID == windows.GetCurrentProcessId() {
		return state, fmt.Errorf("automated render unexpectedly took focus")
	}
	return state, nil
}
