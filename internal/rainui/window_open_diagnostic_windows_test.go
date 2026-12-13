//go:build windows && amd64

package rainui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"rain/internal/platform"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/hajimehoshi/ebiten/v2"
	"golang.org/x/sys/windows"
)

var windowCheckUser32 = windows.NewLazySystemDLL("user32.dll")

func windowCheckDesktopName(handle uintptr) (string, error) {
	var name [256]uint16
	var needed uint32
	r, _, err := windowCheckUser32.NewProc("GetUserObjectInformationW").Call(handle, 2, uintptr(unsafe.Pointer(&name[0])), uintptr(unsafe.Sizeof(name)), uintptr(unsafe.Pointer(&needed)))
	if r == 0 {
		return "", err
	}
	return windows.UTF16ToString(name[:]), nil
}

// The opt-in launcher creates a different desktop and starts a child on it.
// It never switches the input desktop. The child refuses to show any window
// unless it can independently prove that it is not on the input desktop.
func TestIndependentDesktopMainWindowOpen(t *testing.T) {
	out := os.Getenv("RAIN_WINDOW_OPEN_CHECK_OUTPUT")
	if out == "" {
		t.Skip("requires explicit independent-desktop window-state diagnostic")
	}
	if name := os.Getenv("RAIN_WINDOW_OPEN_CHILD_DESKTOP"); name != "" {
		runWindowOpenChild(t, out, name)
		return
	}
	if err := os.MkdirAll(out, 0700); err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("RainWindowCheck_%d_%d", os.Getpid(), time.Now().UnixNano())
	h, _, err := windowCheckUser32.NewProc("CreateDesktopW").Call(uintptr(unsafe.Pointer(windows.StringToUTF16Ptr(name))), 0, 0, 0, 0x01ff, 0)
	if h == 0 {
		t.Fatal("independent desktop could not be created; no visible test was attempted:", err)
	}
	defer windowCheckUser32.NewProc("CloseDesktop").Call(h)
	log, err := os.Create(filepath.Join(out, "window-open-child.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	logHandle := windows.Handle(log.Fd())
	if err = windows.SetHandleInformation(logHandle, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT); err != nil {
		t.Fatal(err)
	}
	defer windows.SetHandleInformation(logHandle, windows.HANDLE_FLAG_INHERIT, 0)
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var env []uint16
	for _, variable := range append(os.Environ(), "RAIN_WINDOW_OPEN_CHILD_DESKTOP="+name) {
		u, e := windows.UTF16FromString(variable)
		if e != nil {
			t.Fatal(e)
		}
		env = append(env, u...)
	}
	env = append(env, 0)
	command := windows.StringToUTF16Ptr(`"` + executable + `" -test.run=^TestIndependentDesktopMainWindowOpen$ -test.count=1 -test.v`)
	startup := windows.StartupInfo{Cb: uint32(unsafe.Sizeof(windows.StartupInfo{})), Desktop: windows.StringToUTF16Ptr(name), Flags: windows.STARTF_USESTDHANDLES,
		StdOutput: logHandle, StdErr: logHandle, StdInput: logHandle}
	var process windows.ProcessInformation
	if err = windows.CreateProcess(nil, command, nil, nil, true, windows.CREATE_UNICODE_ENVIRONMENT|windows.CREATE_NO_WINDOW, &env[0], nil, &startup, &process); err != nil {
		t.Fatal("independent-desktop child could not be started:", err)
	}
	defer windows.CloseHandle(process.Process)
	windows.CloseHandle(process.Thread)
	finished := false
	defer func() {
		if !finished {
			windows.TerminateProcess(process.Process, 1)
			windows.WaitForSingleObject(process.Process, 10000)
		}
	}()
	state, err := windows.WaitForSingleObject(process.Process, 90000)
	if err != nil || state != windows.WAIT_OBJECT_0 {
		t.Fatalf("independent-desktop child timed out/failed: wait=%d err=%v", state, err)
	}
	finished = true
	var exit uint32
	if err = windows.GetExitCodeProcess(process.Process, &exit); err != nil || exit != 0 {
		t.Fatalf("independent-desktop child exit=%d err=%v; see %s", exit, err, log.Name())
	}
	report, err := os.ReadFile(filepath.Join(out, "window-open-report.json"))
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Passed  bool
		Samples []windowOpenState
	}
	if err = json.Unmarshal(report, &result); err != nil || !result.Passed || len(result.Samples) != 12 {
		t.Fatalf("incomplete child report: %s (%v)", report, err)
	}
	t.Logf("12 native window state checks passed on independent desktop %s; no SwitchDesktop; see %s", name, out)
	if app := os.Getenv("RAIN_WINDOW_OPEN_APP_EXE"); app != "" {
		checkVisibleAppOnIndependentDesktop(t, h, name, app, out, &env[0], logHandle)
	}
}

func checkVisibleAppOnIndependentDesktop(t *testing.T, desktop uintptr, desktopName, executable, out string, env *uint16, logHandle windows.Handle) {
	t.Helper()
	executable, err := filepath.Abs(executable)
	if err != nil {
		t.Fatal(err)
	}
	account := t.TempDir()
	command := windows.StringToUTF16Ptr(`"` + executable + `" --data-dir "` + account + `"`)
	startup := windows.StartupInfo{Cb: uint32(unsafe.Sizeof(windows.StartupInfo{})), Desktop: windows.StringToUTF16Ptr(desktopName), Flags: windows.STARTF_USESTDHANDLES,
		StdOutput: logHandle, StdErr: logHandle, StdInput: logHandle}
	var process windows.ProcessInformation
	if err = windows.CreateProcess(nil, command, nil, nil, true, windows.CREATE_UNICODE_ENVIRONMENT|windows.CREATE_NO_WINDOW, env, nil, &startup, &process); err != nil {
		t.Fatal("normal candidate startup on independent desktop:", err)
	}
	defer windows.CloseHandle(process.Process)
	windows.CloseHandle(process.Thread)
	exited := false
	defer func() {
		if !exited {
			windows.TerminateProcess(process.Process, 1)
			windows.WaitForSingleObject(process.Process, 10000)
		}
	}()
	var mainWindow, trayWindow uintptr
	windowsSeen := map[uintptr]map[string]any{}
	callback := syscall.NewCallback(func(hwnd, unused uintptr) uintptr {
		var owner uint32
		windowCheckUser32.NewProc("GetWindowThreadProcessId").Call(hwnd, uintptr(unsafe.Pointer(&owner)))
		if owner == process.ProcessId {
			var class [256]uint16
			windowCheckUser32.NewProc("GetClassNameW").Call(hwnd, uintptr(unsafe.Pointer(&class[0])), uintptr(len(class)))
			var title [2048]uint16
			windowCheckUser32.NewProc("GetWindowTextW").Call(hwnd, uintptr(unsafe.Pointer(&title[0])), uintptr(len(title)))
			windowsSeen[hwnd] = map[string]any{"hwnd": hwnd, "class": windows.UTF16ToString(class[:]), "title": windows.UTF16ToString(title[:])}
			if windows.UTF16ToString(class[:]) == "#32770" {
				var texts []string
				childCallback := syscall.NewCallback(func(child, unused uintptr) uintptr {
					var text [4096]uint16
					windowCheckUser32.NewProc("GetWindowTextW").Call(child, uintptr(unsafe.Pointer(&text[0])), uintptr(len(text)))
					texts = append(texts, windows.UTF16ToString(text[:]))
					return 1
				})
				windowCheckUser32.NewProc("EnumChildWindows").Call(hwnd, childCallback, 0)
				windowsSeen[hwnd]["dialog_text"] = texts
			}
			switch windows.UTF16ToString(class[:]) {
			case "GLFW30":
				mainWindow = hwnd
			case "Rain.Native.TrayMenu":
				trayWindow = hwnd
			}
		}
		return 1
	})
	start := time.Now()
	visibleSamples := 0
	var bounds [4]int32
	var enumResult uintptr
	var enumError error
	for time.Since(start) < 8*time.Second {
		state, waitErr := windows.WaitForSingleObject(process.Process, 0)
		if waitErr != nil || state == windows.WAIT_OBJECT_0 {
			t.Fatalf("normal visible candidate exited early: wait=%d err=%v", state, waitErr)
		}
		mainWindow, trayWindow = 0, 0
		enumResult, _, enumError = windowCheckUser32.NewProc("EnumDesktopWindows").Call(desktop, callback, 0)
		if mainWindow != 0 {
			visible, _, _ := windowCheckUser32.NewProc("IsWindowVisible").Call(mainWindow)
			if visible != 0 {
				visibleSamples++
				windowCheckUser32.NewProc("GetWindowRect").Call(mainWindow, uintptr(unsafe.Pointer(&bounds)))
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if visibleSamples < 40 || bounds[2] <= bounds[0] || bounds[3] <= bounds[1] || trayWindow == 0 {
		failure := map[string]any{"pid": process.ProcessId, "windows": windowsSeen, "enum_result": enumResult, "enum_error": fmt.Sprint(enumError), "desktop": desktopName}
		b, _ := json.MarshalIndent(failure, "", "  ")
		os.WriteFile(filepath.Join(out, "visible-app-startup-failure.json"), b, 0600)
		t.Fatalf("incomplete normal visible startup: visible-samples=%d bounds=%v tray=%#x enum=%d/%v windows=%v", visibleSamples, bounds, trayWindow, enumResult, enumError, windowsSeen)
	}
	// Invoke the real native menu's End + Enter handlers on its hidden HWND.
	// There is no physical keyboard input and no change of input desktop.
	windowCheckUser32.NewProc("PostMessageW").Call(trayWindow, 0x0100, 0x23, 0)
	windowCheckUser32.NewProc("PostMessageW").Call(trayWindow, 0x0100, 0x0d, 0)
	state, err := windows.WaitForSingleObject(process.Process, 10000)
	if err != nil || state != windows.WAIT_OBJECT_0 {
		t.Fatalf("candidate did not finish native Exit cleanup: wait=%d err=%v", state, err)
	}
	exited = true
	var exit uint32
	if err = windows.GetExitCodeProcess(process.Process, &exit); err != nil || exit != 0 {
		t.Fatalf("candidate native exit=%d err=%v", exit, err)
	}
	report := map[string]any{"passed": true, "executable": executable, "desktop": desktopName, "switch_desktop_called": false,
		"tray_start_flag": false, "preview_or_check_flags": false, "isolated_empty_account": true,
		"visible_samples": visibleSamples, "sample_interval_ms": 100, "native_bounds": bounds,
		"alive_seconds": time.Since(start).Seconds(), "native_exit_code": exit, "production_data_used": false}
	b, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(out, "visible-app-startup-report.json"), b, 0600); err != nil {
		t.Fatal(err)
	}
	t.Logf("normal candidate visible startup stayed alive on independent desktop with %d visible samples; native Exit returned zero", visibleSamples)
}

type windowOpenState struct {
	Name                          string
	Visible, Minimized, Maximized bool
	Width, Height                 int
	Native                        map[string]any
}

func windowOpenNativeState() map[string]any {
	var hwnd uintptr
	callback := syscall.NewCallback(func(h, unused uintptr) uintptr {
		var pid uint32
		windowCheckUser32.NewProc("GetWindowThreadProcessId").Call(h, uintptr(unsafe.Pointer(&pid)))
		var class [256]uint16
		windowCheckUser32.NewProc("GetClassNameW").Call(h, uintptr(unsafe.Pointer(&class[0])), uintptr(len(class)))
		style, _, _ := windowCheckUser32.NewProc("GetWindowLongPtrW").Call(h, ^uintptr(15))
		if pid == windows.GetCurrentProcessId() && windows.UTF16ToString(class[:]) == "GLFW30" && style&0x00080000 != 0 {
			hwnd = h
			return 0
		}
		return 1
	})
	desktop, _, _ := windowCheckUser32.NewProc("GetThreadDesktop").Call(uintptr(windows.GetCurrentThreadId()))
	windowCheckUser32.NewProc("EnumDesktopWindows").Call(desktop, callback, 0)
	var outer, client [4]int32
	windowCheckUser32.NewProc("GetWindowRect").Call(hwnd, uintptr(unsafe.Pointer(&outer)))
	windowCheckUser32.NewProc("GetClientRect").Call(hwnd, uintptr(unsafe.Pointer(&client)))
	var origin [2]int32
	windowCheckUser32.NewProc("ClientToScreen").Call(hwnd, uintptr(unsafe.Pointer(&origin)))
	monitor, _, _ := windowCheckUser32.NewProc("MonitorFromWindow").Call(hwnd, 2)
	info := struct {
		Size          uint32
		Monitor, Work [4]int32
		Flags         uint32
	}{}
	info.Size = uint32(unsafe.Sizeof(info))
	windowCheckUser32.NewProc("GetMonitorInfoW").Call(monitor, uintptr(unsafe.Pointer(&info)))
	style, _, _ := windowCheckUser32.NewProc("GetWindowLongPtrW").Call(hwnd, ^uintptr(15))
	exstyle, _, _ := windowCheckUser32.NewProc("GetWindowLongPtrW").Call(hwnd, ^uintptr(19))
	placement := struct {
		Length, Flags, Show uint32
		Min, Max            [2]int32
		Normal              [4]int32
	}{}
	placement.Length = uint32(unsafe.Sizeof(placement))
	windowCheckUser32.NewProc("GetWindowPlacement").Call(hwnd, uintptr(unsafe.Pointer(&placement)))
	return map[string]any{"hwnd": hwnd, "outer": outer, "client": client, "client_origin": origin, "work_area": info.Work, "style": fmt.Sprintf("%08x", style), "exstyle": fmt.Sprintf("%08x", exstyle), "normal": placement.Normal}
}

type windowOpenDiagnostic struct {
	*Game
	tick                int
	samples             []windowOpenState
	maxWidth, maxHeight int
	err                 error
}

func (v *windowOpenDiagnostic) check(name string, visible, minimized, maximized bool, width, height int) {
	w, h := ebiten.WindowSize()
	s := windowOpenState{Name: name, Visible: ebiten.IsWindowVisible(), Minimized: ebiten.IsWindowMinimized(), Maximized: ebiten.IsWindowMaximized(), Width: w, Height: h, Native: windowOpenNativeState()}
	v.samples = append(v.samples, s)
	if maximized && !minimized {
		client := s.Native["client"].([4]int32)
		origin := s.Native["client_origin"].([2]int32)
		work := s.Native["work_area"].([4]int32)
		if origin != [2]int32{work[0], work[1]} || client[2] != work[2]-work[0] || client[3] != work[3]-work[1] {
			v.err = fmt.Errorf("%s: maximized UI extends outside work area: %+v", name, s.Native)
		}
	}
	if s.Visible != visible || s.Minimized != minimized || s.Maximized != maximized || width > 0 && (w != width || h != height) {
		v.err = fmt.Errorf("%s: got %+v, expected visible=%v minimized=%v maximized=%v size=%dx%d", name, s, visible, minimized, maximized, width, height)
	}
}

func (v *windowOpenDiagnostic) Update() error {
	if err := v.Game.Update(); err != nil {
		return err
	}
	v.tick++
	switch v.tick {
	case 1:
		if err := platform.ConfigureMainWindowTransitions(false); err != nil {
			return err
		}
	case 30:
		v.check("initial-hidden-normal", false, false, false, 1280, 800)
		v.openMainWindow()
	case 60:
		v.check("opened-hidden-normal", true, false, false, 1280, 800)
		v.openMainWindow()
		v.openMainWindow()
		if err := platform.ConfigureMainWindowTransitions(true); err != nil {
			return err
		}
	case 90:
		v.check("repeated-open-normal", true, false, false, 1280, 800)
		if err := platform.ConfigureMainWindowTransitions(platform.SystemVisualPreferences().Animations); err != nil {
			return err
		}
		ebiten.SetWindowVisible(false)
	case 120:
		v.check("hidden-normal-again", false, false, false, 1280, 800)
		v.openMainWindow()
	case 150:
		v.check("reopened-hidden-normal", true, false, false, 1280, 800)
		ebiten.MinimizeWindow()
	case 180:
		v.check("minimized", true, true, false, 1280, 800)
		v.openMainWindow()
	case 210:
		v.check("opened-minimized", true, false, false, 1280, 800)
		ebiten.MaximizeWindow()
	case 240:
		v.check("maximized", true, false, true, 0, 0)
		v.maxWidth, v.maxHeight = ebiten.WindowSize()
		ebiten.SetWindowVisible(false)
	case 270:
		v.check("hidden-maximized", false, false, true, v.maxWidth, v.maxHeight)
		v.openMainWindow()
	case 300:
		v.check("opened-hidden-maximized", true, false, true, v.maxWidth, v.maxHeight)
		v.openMainWindow()
		v.openMainWindow()
	case 330:
		v.check("repeated-open-maximized", true, false, true, v.maxWidth, v.maxHeight)
		ebiten.RestoreWindow()
	case 360:
		v.check("restored-original-size", true, false, false, 1280, 800)
		return ebiten.Termination
	}
	if v.err != nil {
		return v.err
	}
	return nil
}

func runWindowOpenChild(t *testing.T, out, expected string) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if !strings.HasPrefix(expected, "RainWindowCheck_") {
		t.Fatal("refusing an unrecognized test desktop")
	}
	threadDesktop, _, _ := windowCheckUser32.NewProc("GetThreadDesktop").Call(uintptr(windows.GetCurrentThreadId()))
	actual, err := windowCheckDesktopName(threadDesktop)
	if err != nil || actual != expected {
		t.Fatalf("not on expected isolated desktop: got=%s want=%s err=%v", actual, expected, err)
	}
	input, _, err := windowCheckUser32.NewProc("OpenInputDesktop").Call(0, 0, 1)
	if input == 0 {
		t.Fatal("cannot verify input desktop; refusing visible test:", err)
	}
	inputName, err := windowCheckDesktopName(input)
	windowCheckUser32.NewProc("CloseDesktop").Call(input)
	if err != nil || inputName == actual {
		t.Fatalf("cannot prove isolation from input desktop: current=%s input=%s err=%v", actual, inputName, err)
	}
	ebiten.SetWindowTitle("Rain independent window state diagnostic")
	ebiten.SetWindowSize(1280, 800)
	ebiten.SetWindowSizeLimits(900, 600, -1, -1)
	ebiten.SetWindowDecorated(false)
	ebiten.SetWindowResizingMode(ebiten.WindowResizingModeEnabled)
	ebiten.SetWindowClosingHandled(true)
	ebiten.SetRunnableOnUnfocused(true)
	ebiten.SetTPS(60)
	ebiten.SetScreenClearedEveryFrame(false)
	ebiten.SetWindowVisible(false)
	g, err := New(t.TempDir(), Options{Measure: true})
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	g.measure, g.check = nil, nil
	v := &windowOpenDiagnostic{Game: g}
	err = ebiten.RunGameWithOptions(v, &ebiten.RunGameOptions{ScreenTransparent: true, GraphicsLibrary: ebiten.GraphicsLibraryVulkan, InitUnfocused: true, SkipTaskbar: true})
	report := map[string]any{"Passed": err == nil && v.err == nil && len(v.samples) == 12, "Samples": v.samples,
		"desktop": actual, "input_desktop": inputName, "switch_desktop_called": false, "real_game_update_draw": true,
		"real_product_openMainWindow": true, "network_actions": false, "production_data_used": false}
	if err != nil {
		report["error"] = err.Error()
	}
	if v.err != nil {
		report["state_error"] = v.err.Error()
	}
	b, marshalErr := json.MarshalIndent(report, "", "  ")
	if marshalErr != nil {
		t.Fatal(marshalErr)
	}
	if writeErr := os.WriteFile(filepath.Join(out, "window-open-report.json"), b, 0600); writeErr != nil {
		t.Fatal(writeErr)
	}
	if err != nil {
		t.Fatal(err)
	}
	if v.err != nil {
		t.Fatal(v.err)
	}
	if len(v.samples) != 12 {
		t.Fatal("incomplete window-state checks")
	}
}
