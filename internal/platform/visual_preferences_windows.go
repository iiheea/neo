//go:build windows

package platform

import (
	"fmt"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"unsafe"
)

type VisualPreferences struct{ Animations, Transparency bool }

var mainWindowDWM = windows.NewLazySystemDLL("dwmapi.dll")

// Read only. The UI samples once a second so changes made in Windows settings
// take effect without a permanent native hook or changing the user's settings.
func SystemVisualPreferences() VisualPreferences {
	p := VisualPreferences{Animations: true, Transparency: true}
	var enabled int32 = 1
	if ok, _, _ := trayUser32.NewProc("SystemParametersInfoW").Call(0x1042, 0, uintptr(unsafe.Pointer(&enabled)), 0); ok != 0 {
		p.Animations = enabled != 0
	}
	minimize := struct {
		Size    uint32
		Enabled int32
	}{8, 1}
	if ok, _, _ := trayUser32.NewProc("SystemParametersInfoW").Call(0x0048, 8, uintptr(unsafe.Pointer(&minimize)), 0); ok != 0 {
		p.Animations = p.Animations && minimize.Enabled != 0
	}
	if k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`, registry.QUERY_VALUE); err == nil {
		defer k.Close()
		if v, _, e := k.GetIntegerValue("EnableTransparency"); e == nil {
			p.Transparency = v != 0
		}
	}
	return p
}

// Changes only this process main HWND, never the user system preferences.
func ConfigureMainWindowTransitions(animations bool) error {
	hwnd := automatedWindowHandle()
	if hwnd == 0 {
		return fmt.Errorf("主窗口尚未创建")
	}
	disabled := int32(0)
	if !animations {
		disabled = 1
	}
	r, _, _ := mainWindowDWM.NewProc("DwmSetWindowAttribute").Call(hwnd, 3, uintptr(unsafe.Pointer(&disabled)), 4)
	if int32(r) < 0 {
		return fmt.Errorf("主窗口过渡设置失败：0x%08X", uint32(r))
	}
	return nil
}
