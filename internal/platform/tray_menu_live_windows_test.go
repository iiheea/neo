//go:build windows && amd64

package platform

import (
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Exercise the real menu HWND on a separate, non-input desktop. No physical
// input, foreground activation on the user's desktop or Explorer restart.
func TestTrayMenuIndependentDesktop(t *testing.T) {
	out := os.Getenv("RAIN_TRAY_MENU_CHECK_OUTPUT")
	if out == "" {
		t.Skip("requires independent-desktop native menu check")
	}
	if os.Getenv("RAIN_TRAY_MENU_CHILD") == "1" {
		checkTrayMenuChild(t, out)
		return
	}
	if err := os.MkdirAll(out, 0700); err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("RainTrayCheck_%d_%d", os.Getpid(), time.Now().UnixNano())
	desktop, _, err := trayUser32.NewProc("CreateDesktopW").Call(uintptr(unsafe.Pointer(windows.StringToUTF16Ptr(name))), 0, 0, 0, 0x1ff, 0)
	if desktop == 0 {
		t.Fatal(err)
	}
	defer trayUser32.NewProc("CloseDesktop").Call(desktop)
	log, err := os.Create(filepath.Join(out, "tray-menu-child.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	handle := windows.Handle(log.Fd())
	if err = windows.SetHandleInformation(handle, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT); err != nil {
		t.Fatal(err)
	}
	defer windows.SetHandleInformation(handle, windows.HANDLE_FLAG_INHERIT, 0)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	env := []uint16{}
	for _, v := range append(os.Environ(), "RAIN_TRAY_MENU_CHILD=1") {
		u, e := windows.UTF16FromString(v)
		if e != nil {
			t.Fatal(e)
		}
		env = append(env, u...)
	}
	env = append(env, 0)
	command := windows.StringToUTF16Ptr(`"` + exe + `" -test.run=^TestTrayMenuIndependentDesktop$ -test.count=1 -test.v`)
	startup := windows.StartupInfo{Cb: uint32(unsafe.Sizeof(windows.StartupInfo{})), Desktop: windows.StringToUTF16Ptr(name), Flags: windows.STARTF_USESTDHANDLES, StdInput: handle, StdOutput: handle, StdErr: handle}
	var process windows.ProcessInformation
	if err = windows.CreateProcess(nil, command, nil, nil, true, windows.CREATE_UNICODE_ENVIRONMENT|windows.CREATE_NO_WINDOW, &env[0], nil, &startup, &process); err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(process.Process)
	windows.CloseHandle(process.Thread)
	state, err := windows.WaitForSingleObject(process.Process, 15000)
	if err != nil || state != windows.WAIT_OBJECT_0 {
		windows.TerminateProcess(process.Process, 1)
		windows.WaitForSingleObject(process.Process, 5000)
		t.Fatalf("native menu check wait=%d err=%v", state, err)
	}
	var exit uint32
	if err = windows.GetExitCodeProcess(process.Process, &exit); err != nil || exit != 0 {
		t.Fatalf("native menu child exit=%d err=%v; see %s", exit, err, log.Name())
	}
}

func checkTrayMenuChild(t *testing.T, out string) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	desktop, _, _ := trayUser32.NewProc("GetThreadDesktop").Call(uintptr(windows.GetCurrentThreadId()))
	input, _, err := trayUser32.NewProc("OpenInputDesktop").Call(0, 0, 1)
	if input == 0 {
		t.Fatal(err)
	}
	defer trayUser32.NewProc("CloseDesktop").Call(input)
	name := func(h uintptr) string {
		var b [256]uint16
		var needed uint32
		r, _, _ := trayUser32.NewProc("GetUserObjectInformationW").Call(h, 2, uintptr(unsafe.Pointer(&b[0])), unsafe.Sizeof(b), uintptr(unsafe.Pointer(&needed)))
		if r == 0 {
			return ""
		}
		return windows.UTF16ToString(b[:])
	}
	if name(desktop) == "" || name(desktop) == name(input) {
		t.Fatal("refusing native menu visibility on the input desktop")
	}
	if err := registerNativeClass(trayClassName, trayProc, 32512); err != nil {
		t.Fatal(err)
	}
	instance, _, _ := trayKernel32.NewProc("GetModuleHandleW").Call(0)
	hwnd, _, err := trayUser32.NewProc("CreateWindowExW").Call(0x80, uintptr(unsafe.Pointer(trayClassName)), uintptr(unsafe.Pointer(windows.StringToUTF16Ptr("Rain tray independent test"))), 0x80000000, 0, 0, 128, 80, 0, 0, instance, 0)
	if hwnd == 0 {
		t.Fatal(err)
	}
	menu := &Tray{events: make(chan TrayEvent, 4), hover: -1, scale: 1}
	menu.hwnd.Store(hwnd)
	trayWindows.Store(hwnd, menu)
	defer func() { menu.hide(); trayWindows.Delete(hwnd); trayUser32.NewProc("DestroyWindow").Call(hwnd) }()
	send := func(message uint32, w, l uintptr) {
		trayUser32.NewProc("SendMessageW").Call(hwnd, uintptr(message), w, l)
	}
	visible := func() bool { v, _, _ := trayUser32.NewProc("IsWindowVisible").Call(hwnd); return v != 0 }
	samples := []map[string]any{}
	check := func(label string, want bool) {
		actual := visible()
		samples = append(samples, map[string]any{"name": label, "visible": actual, "expected": want})
		if actual != want {
			t.Errorf("%s: menu visible=%v want=%v", label, actual, want)
		}
	}
	defer func() {
		b, _ := json.MarshalIndent(map[string]any{"passed": !t.Failed(), "desktop": name(desktop), "input_desktop": name(input), "samples": samples, "shell_icon_registration": false, "physical_input_used": false}, "", "  ")
		os.WriteFile(filepath.Join(out, "tray-menu-report.json"), b, 0600)
	}()
	send(trayCallback, 0, 0x0205)
	check("right-button-up", true)
	send(trayCallback, 0, 0x007b)
	check("paired-context-menu", true)
	if visible() {
		captureTrayMenu(t, menu, filepath.Join(out, "tray-menu.png"))
	}
	send(0x0100, 0x1b, 0)
	check("escape", false)
	send(trayCallback, 0, 0x007b)
	check("context-menu-only", true)
	send(0x0008, 0, 0)
	check("lost-focus", false)
	send(trayCallback, 0, 0x007b)
	check("open-again", true)
	send(0x0100, 0x24, 0)
	send(0x0100, 0x0d, 0)
	check("open-command-hides-menu", false)
	select {
	case event := <-menu.Events():
		if event != TrayOpen {
			t.Error("open command emitted wrong event")
		}
	default:
		t.Error("open command missing")
	}
	send(trayCallback, 0, 0x007b)
	send(0x0100, 0x23, 0)
	send(0x0100, 0x0d, 0)
	check("exit-command-hides-menu", false)
	select {
	case event := <-menu.Events():
		if event != TrayExit {
			t.Error("exit command emitted wrong event")
		}
	default:
		t.Error("exit command missing")
	}
	send(trayCallback, 0, 0x007b)
	send(trayDismiss, 0, 0)
	check("outside-dismiss-message", false)
	if menu.hook != 0 || trayActive.Load() == hwnd {
		t.Error("dismiss left a native hook or active menu")
	}
	process := uintptr(windows.CurrentProcess())
	beforeGDI, _, _ := trayUser32.NewProc("GetGuiResources").Call(process, 0)
	beforeUSER, _, _ := trayUser32.NewProc("GetGuiResources").Call(process, 1)
	for range 20 {
		send(trayCallback, 0, 0x007b)
		send(0x0100, 0x1b, 0)
	}
	afterGDI, _, _ := trayUser32.NewProc("GetGuiResources").Call(process, 0)
	afterUSER, _, _ := trayUser32.NewProc("GetGuiResources").Call(process, 1)
	if afterGDI > beforeGDI || afterUSER > beforeUSER || menu.hook != 0 {
		t.Fatalf("menu cycle leaked native resources: GDI %d->%d USER %d->%d", beforeGDI, afterGDI, beforeUSER, afterUSER)
	}
	t.Logf("20 popup cycles: GDI %d->%d USER %d->%d", beforeGDI, afterGDI, beforeUSER, afterUSER)
}

func captureTrayMenu(t *testing.T, menu *Tray, path string) {
	t.Helper()
	type bitmapHeader struct {
		Size                   uint32
		Width, Height          int32
		Planes, Bits           uint16
		Compression, ImageSize uint32
		XPels, YPels           int32
		Used, Important        uint32
	}
	type bitmapInfo struct {
		Header bitmapHeader
		Colors [3]uint32
	}
	dc, _, _ := trayUser32.NewProc("GetDC").Call(menu.hwnd.Load())
	if dc == 0 {
		t.Fatal("capture DC unavailable")
	}
	defer trayUser32.NewProc("ReleaseDC").Call(menu.hwnd.Load(), dc)
	memory, _, _ := trayGDI32.NewProc("CreateCompatibleDC").Call(dc)
	if memory == 0 {
		t.Fatal("capture memory DC unavailable")
	}
	defer trayGDI32.NewProc("DeleteDC").Call(memory)
	info := bitmapInfo{Header: bitmapHeader{Size: 40, Width: menu.width, Height: -menu.height, Planes: 1, Bits: 32}}
	var bits uintptr
	bitmap, _, err := trayGDI32.NewProc("CreateDIBSection").Call(memory, uintptr(unsafe.Pointer(&info)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bitmap == 0 {
		t.Fatal(err)
	}
	defer trayGDI32.NewProc("DeleteObject").Call(bitmap)
	old, _, _ := trayGDI32.NewProc("SelectObject").Call(memory, bitmap)
	defer trayGDI32.NewProc("SelectObject").Call(memory, old)
	trayUser32.NewProc("SendMessageW").Call(menu.hwnd.Load(), 0x318, memory, 0)
	trayGDI32.NewProc("GdiFlush").Call()
	pixels := make([]byte, int(menu.width*menu.height*4))
	trayKernel32.NewProc("RtlMoveMemory").Call(uintptr(unsafe.Pointer(&pixels[0])), bits, uintptr(len(pixels)))
	bright := [2]int{}
	for y := 0; y < int(menu.height); y++ {
		for x := 0; x < int(menu.width); x++ {
			offset := (y*int(menu.width) + x) * 4
			pixels[offset], pixels[offset+2] = pixels[offset+2], pixels[offset]
			pixels[offset+3] = 255
			if pixels[offset] > 180 && pixels[offset+1] > 180 && pixels[offset+2] > 180 {
				if row := menu.row(int32(y)); row >= 0 {
					bright[row]++
				}
			}
		}
	}
	if bright[0] < 70 || bright[1] < 70 {
		t.Errorf("menu rows failed to paint readable text: %v", bright)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err = png.Encode(f, &image.RGBA{Pix: pixels, Stride: int(menu.width) * 4, Rect: image.Rect(0, 0, int(menu.width), int(menu.height))}); err != nil {
		t.Fatal(err)
	}
}
