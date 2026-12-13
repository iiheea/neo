//go:build windows

package platform

// The native menu follows Neo.App/Ui/TrayMenuWindow.cs: two content-sized
// rows, matching round HWND region, 140ms fade, dismissal on outside click,
// deactivation and Escape. No web runtime or permanently polling mouse hook.
import (
	"encoding/binary"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

type TrayEvent uint8

const (
	TrayOpen TrayEvent = iota + 1
	TrayExit
)

type Tray struct {
	owner           nativeOwner
	events          chan TrayEvent
	errors          chan error
	done            chan struct{}
	hwnd            atomic.Uintptr
	icon            uintptr
	hook            uintptr
	hover, selected int
	scale           float64
	width, height   int32
	showing         bool
}

var trayWindows sync.Map
var trayActive atomic.Uintptr
var trayUser32 = windows.NewLazySystemDLL("user32.dll")
var trayGDI32 = windows.NewLazySystemDLL("gdi32.dll")
var trayShell32 = windows.NewLazySystemDLL("shell32.dll")
var trayKernel32 = windows.NewLazySystemDLL("kernel32.dll")
var trayProc = syscall.NewCallback(trayWindowProcedure)
var trayHookProc = syscall.NewCallback(trayMouseProcedure)
var trayMessageOnce sync.Once
var trayTaskbarCreated uint32
var trayClassName = windows.StringToUTF16Ptr("Rain.Native.TrayMenu")

const trayCallback = 0x8001
const trayDismiss = 0x8003

type trayPoint struct{ X, Y int32 }
type trayRect struct{ Left, Top, Right, Bottom int32 }
type trayMessage struct {
	HWND           uintptr
	Message        uint32
	WParam, LParam uintptr
	Time           uint32
	Point          trayPoint
	Private        uint32
}
type trayWindowClass struct {
	Size, Style                        uint32
	Proc                               uintptr
	ClsExtra, WndExtra                 int32
	Instance, Icon, Cursor, Background uintptr
	MenuName, ClassName                *uint16
	SmallIcon                          uintptr
}
type trayNotifyIcon struct {
	Size                uint32
	HWND                uintptr
	ID, Flags, Callback uint32
	Icon                uintptr
	Tip                 [128]uint16
	State, StateMask    uint32
	Info                [256]uint16
	Version             uint32
	InfoTitle           [64]uint16
	InfoFlags           uint32
	GUID                [16]byte
	BalloonIcon         uintptr
}
type trayPaint struct {
	DC                 uintptr
	Erase              int32
	Bounds             trayRect
	Restore, IncUpdate int32
	Reserved           [32]byte
}
type trayMonitorInfo struct {
	Size          uint32
	Monitor, Work trayRect
	Flags         uint32
}

func NewTray(iconData []byte) (*Tray, error) {
	t := &Tray{events: make(chan TrayEvent, 4), errors: make(chan error, 4), done: make(chan struct{}), hover: -1, selected: 0, scale: 1}
	ready := make(chan error, 1)
	t.owner.start(t.done, ready, func() { t.run(iconData, ready) })
	if err := <-ready; err != nil {
		t.owner.join(t.done)
		return nil, err
	}
	return t, nil
}

func (t *Tray) Events() <-chan TrayEvent { return t.events }
func (t *Tray) Errors() <-chan error     { return t.errors }

func (t *Tray) reportError(err error) {
	select {
	case t.errors <- err:
	default:
	}
}

// Activation happens only in direct response to the user's tray Open command.
func ActivateMainWindow() {
	if hwnd := automatedWindowHandle(); hwnd != 0 {
		trayUser32.NewProc("SetForegroundWindow").Call(hwnd)
	}
}
func (t *Tray) Close() {
	t.owner.requestStop()
	t.owner.join(t.done)
}

func (t *Tray) emit(event TrayEvent) {
	select {
	case t.events <- event:
	default:
	}
}

func (t *Tray) run(iconData []byte, ready chan<- error) {
	if err := registerNativeClass(trayClassName, trayProc, 32512); err != nil {
		ready <- fmt.Errorf("托盘窗口注册失败：%w", err)
		return
	}
	trayMessageOnce.Do(func() {
		v, _, _ := trayUser32.NewProc("RegisterWindowMessageW").Call(uintptr(unsafe.Pointer(windows.StringToUTF16Ptr("TaskbarCreated"))))
		trayTaskbarCreated = uint32(v)
	})
	icon, err := trayIcon(iconData)
	if err != nil {
		ready <- err
		return
	}
	t.icon = icon
	defer func() {
		trayUser32.NewProc("DestroyIcon").Call(icon)
		t.icon = 0
	}()
	instance, _, _ := trayKernel32.NewProc("GetModuleHandleW").Call(0)
	hwnd, _, createErr := trayUser32.NewProc("CreateWindowExW").Call(0x80, uintptr(unsafe.Pointer(trayClassName)), uintptr(unsafe.Pointer(windows.StringToUTF16Ptr("Rain · 托盘菜单"))), 0x80000000, 0, 0, 128, 80, 0, 0, instance, 0)
	if hwnd == 0 {
		ready <- fmt.Errorf("托盘窗口创建失败：%w", createErr)
		return
	}
	t.hwnd.Store(hwnd)
	trayWindows.Store(hwnd, t)
	defer func() {
		t.hide()
		t.notify(2)
		trayWindows.Delete(hwnd)
		t.hwnd.Store(0)
		trayUser32.NewProc("DestroyWindow").Call(hwnd)
	}()
	if !t.notify(0) {
		ready <- fmt.Errorf("无法添加 Rain 托盘图标")
		return
	}
	t.notify(4)
	ready <- nil
	var msg trayMessage
	for t.owner.nextMessage(&msg) {
		trayUser32.NewProc("TranslateMessage").Call(uintptr(unsafe.Pointer(&msg)))
		trayUser32.NewProc("DispatchMessageW").Call(uintptr(unsafe.Pointer(&msg)))
	}
}

func trayIcon(data []byte) (uintptr, error) {
	if len(data) < 6 || binary.LittleEndian.Uint16(data[2:4]) != 1 {
		return 0, fmt.Errorf("Rain 图标文件无效")
	}
	count := int(binary.LittleEndian.Uint16(data[4:6]))
	best, score := -1, 10000
	for i := 0; i < count; i++ {
		o := 6 + i*16
		if o+16 > len(data) {
			break
		}
		size := int(data[o])
		if size == 0 {
			size = 256
		}
		distance := size - 32
		if distance < 0 {
			distance = -distance
		}
		if distance < score {
			best = o
			score = distance
		}
	}
	if best < 0 {
		return 0, fmt.Errorf("Rain 图标缺少图像")
	}
	n := int(binary.LittleEndian.Uint32(data[best+8:]))
	offset := int(binary.LittleEndian.Uint32(data[best+12:]))
	if n <= 0 || offset < 0 || offset > len(data)-n {
		return 0, fmt.Errorf("Rain 图标数据范围无效")
	}
	icon, _, err := trayUser32.NewProc("CreateIconFromResourceEx").Call(uintptr(unsafe.Pointer(&data[offset])), uintptr(n), 1, 0x00030000, 32, 32, 0)
	runtime.KeepAlive(data)
	if icon == 0 {
		return 0, fmt.Errorf("Rain 托盘图标加载失败：%w", err)
	}
	return icon, nil
}

func (t *Tray) notify(action uintptr) bool {
	n := trayNotifyIcon{Size: uint32(unsafe.Sizeof(trayNotifyIcon{})), HWND: t.hwnd.Load(), ID: 1, Flags: 1 | 2 | 4, Callback: trayCallback, Icon: t.icon, Version: 4}
	copy(n.Tip[:], windows.StringToUTF16("Rain"))
	result, _, _ := trayShell32.NewProc("Shell_NotifyIconW").Call(action, uintptr(unsafe.Pointer(&n)))
	return result != 0
}

func trayWindowProcedure(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	v, ok := trayWindows.Load(hwnd)
	if !ok {
		r, _, _ := trayUser32.NewProc("DefWindowProcW").Call(hwnd, uintptr(message), wParam, lParam)
		return r
	}
	t := v.(*Tray)
	if message == trayTaskbarCreated && message != 0 {
		if !t.notify(0) {
			t.reportError(fmt.Errorf("资源管理器重启后无法恢复 Rain 托盘图标"))
		} else {
			t.notify(4)
		}
		return 0
	}
	switch message {
	case trayDismiss:
		t.hide()
		return 0
	case trayCallback:
		switch uint32(lParam) & 0xffff {
		case 0x0203, 0x0400:
			t.hide()
			t.emit(TrayOpen)
		case 0x0205, 0x007b:
			t.show()
		}
		return 0
	case 0x001c:
		if wParam == 0 {
			t.hide()
		}
		return 0 // WM_ACTIVATEAPP
	case 0x0006:
		if wParam&0xffff == 0 {
			t.hide()
		}
		return 0 // WM_ACTIVATE
	case 0x0008:
		t.hide()
		return 0
	case 0x0014:
		return 1
	case 0x000f:
		t.paint()
		return 0
	case 0x0318: // WM_PRINTCLIENT: native window capture uses the same paint.
		t.paintDC(wParam)
		return 0
	case 0x0200:
		y := int32(int16(lParam >> 16))
		row := t.row(y)
		if row != t.hover {
			t.hover = row
			trayUser32.NewProc("InvalidateRect").Call(hwnd, 0, 0)
		}
		return 0
	case 0x0202:
		row := t.row(int32(int16(lParam >> 16)))
		if row >= 0 {
			t.hide()
			if row == 0 {
				t.emit(TrayOpen)
			} else {
				t.emit(TrayExit)
			}
		}
		return 0
	case 0x0100:
		switch wParam {
		case 0x1b:
			t.hide()
		case 0x26, 0x28:
			t.selected = 1 - t.selected
			t.hover = t.selected
			trayUser32.NewProc("InvalidateRect").Call(hwnd, 0, 0)
		case 0x24:
			t.selected = 0
			t.hover = 0
			trayUser32.NewProc("InvalidateRect").Call(hwnd, 0, 0)
		case 0x23:
			t.selected = 1
			t.hover = 1
			trayUser32.NewProc("InvalidateRect").Call(hwnd, 0, 0)
		case 0x0d:
			t.hide()
			if t.selected == 0 {
				t.emit(TrayOpen)
			} else {
				t.emit(TrayExit)
			}
		}
		return 0
	}
	r, _, _ := trayUser32.NewProc("DefWindowProcW").Call(hwnd, uintptr(message), wParam, lParam)
	return r
}

func (t *Tray) row(y int32) int {
	padding := int32(8 * t.scale)
	height := int32(32 * t.scale)
	if y < padding || y >= padding+height*2 {
		return -1
	}
	return int((y - padding) / height)
}

func (t *Tray) show() {
	if t.showing {
		// Shell versions may deliver both WM_RBUTTONUP and WM_CONTEXTMENU
		// for one gesture. Opening an already visible menu is idempotent.
		return
	}
	hwnd := t.hwnd.Load()
	var point trayPoint
	trayUser32.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&point)))
	dpi, _, _ := trayUser32.NewProc("GetDpiForWindow").Call(hwnd)
	if dpi < 96 {
		dpi = 96
	}
	t.scale = float64(dpi) / 96
	t.width, t.height = int32(128*t.scale), int32(80*t.scale)
	monitor, _, _ := trayUser32.NewProc("MonitorFromPoint").Call(uintptr(uint64(uint32(point.X))|uint64(uint32(point.Y))<<32), 2)
	info := trayMonitorInfo{Size: uint32(unsafe.Sizeof(trayMonitorInfo{}))}
	trayUser32.NewProc("GetMonitorInfoW").Call(monitor, uintptr(unsafe.Pointer(&info)))
	x, y := fitTrayMenu(point.X, point.Y, t.width, t.height, info.Work)
	trayUser32.NewProc("SetWindowPos").Call(hwnd, ^uintptr(0), uintptr(x), uintptr(y), uintptr(t.width), uintptr(t.height), 0x10)
	if !applyTrayRoundRegion(hwnd, t.width, t.height, t.scale) {
		t.reportError(fmt.Errorf("托盘菜单圆角区域创建失败"))
		return
	}
	t.selected, t.hover = 0, -1
	t.showing = true
	trayActive.Store(hwnd)
	instance, _, _ := trayKernel32.NewProc("GetModuleHandleW").Call(0)
	hook, _, hookErr := trayUser32.NewProc("SetWindowsHookExW").Call(14, trayHookProc, instance, 0)
	if hook == 0 {
		// Focus/deactivation/Escape dismissal still work without the optional
		// outside-click hook. A denied hook must not make the menu disappear.
		t.reportError(fmt.Errorf("托盘外部点击监听不可用，仍可失焦或按 Escape 关闭：%w", hookErr))
	}
	t.hook = hook
	trayUser32.NewProc("SetForegroundWindow").Call(hwnd)
	animated, _, _ := trayUser32.NewProc("AnimateWindow").Call(hwnd, 140, 0x80000|0x20000)
	if animated == 0 {
		trayUser32.NewProc("ShowWindow").Call(hwnd, 5)
	}
	trayUser32.NewProc("SetFocus").Call(hwnd)
	trayUser32.NewProc("InvalidateRect").Call(hwnd, 0, 0)
}

func applyTrayRoundRegion(hwnd uintptr, width, height int32, scale float64) bool {
	region, _, _ := trayGDI32.NewProc("CreateRoundRectRgn").Call(0, 0, uintptr(width), uintptr(height), uintptr(int(16*scale)), uintptr(int(16*scale)))
	if region == 0 {
		return false
	}
	ok, _, _ := trayUser32.NewProc("SetWindowRgn").Call(hwnd, region, 1)
	if ok == 0 {
		trayGDI32.NewProc("DeleteObject").Call(region)
		return false
	}
	// Windows owns the HRGN after success, matching the original native menu.
	return true
}

func fitTrayMenu(x, y, width, height int32, work trayRect) (int32, int32) {
	if x+width > work.Right {
		x -= width
	}
	if y+height > work.Bottom {
		y -= height
	}
	x = max(work.Left, min(x, max(work.Left, work.Right-width)))
	y = max(work.Top, min(y, max(work.Top, work.Bottom-height)))
	return x, y
}

func (t *Tray) hide() {
	if t.hook != 0 {
		trayUser32.NewProc("UnhookWindowsHookEx").Call(t.hook)
		t.hook = 0
	}
	if t.showing {
		t.showing = false
		trayActive.CompareAndSwap(t.hwnd.Load(), 0)
		trayUser32.NewProc("ShowWindow").Call(t.hwnd.Load(), 0)
	}
}

func trayMouseProcedure(code int32, wParam, lParam uintptr) uintptr {
	if code >= 0 && (wParam == 0x0201 || wParam == 0x0204 || wParam == 0x0207 || wParam == 0x020b) {
		hwnd := trayActive.Load()
		if hwnd != 0 {
			var point trayPoint
			// The hook parameter is Windows-owned memory; copy it while the
			// callback is active without converting its integer address to a Go
			// pointer, keeping checkptr/vet valid on the native callback path.
			trayKernel32.NewProc("RtlMoveMemory").Call(uintptr(unsafe.Pointer(&point)), lParam, unsafe.Sizeof(point))
			var r trayRect
			trayUser32.NewProc("GetWindowRect").Call(hwnd, uintptr(unsafe.Pointer(&r)))
			if point.X < r.Left || point.X >= r.Right || point.Y < r.Top || point.Y >= r.Bottom {
				trayUser32.NewProc("PostMessageW").Call(hwnd, trayDismiss, 0, 0)
			}
		}
	}
	r, _, _ := trayUser32.NewProc("CallNextHookEx").Call(0, uintptr(code), wParam, lParam)
	return r
}

func (t *Tray) paint() {
	hwnd := t.hwnd.Load()
	var ps trayPaint
	dc, _, _ := trayUser32.NewProc("BeginPaint").Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	if dc == 0 {
		return
	}
	defer trayUser32.NewProc("EndPaint").Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	t.paintDC(dc)
}

func (t *Tray) paintDC(dc uintptr) {
	if dc == 0 {
		return
	}
	r := trayRect{0, 0, t.width, t.height}
	brush, _, _ := trayGDI32.NewProc("CreateSolidBrush").Call(0x282522)
	trayUser32.NewProc("FillRect").Call(dc, uintptr(unsafe.Pointer(&r)), brush)
	trayGDI32.NewProc("DeleteObject").Call(brush)
	if t.hover >= 0 {
		y := int32(8*t.scale) + int32(t.hover)*int32(32*t.scale)
		region, _, _ := trayGDI32.NewProc("CreateRoundRectRgn").Call(uintptr(int32(5*t.scale)), uintptr(y), uintptr(t.width-int32(5*t.scale)), uintptr(y+int32(32*t.scale)), uintptr(int32(10*t.scale)), uintptr(int32(10*t.scale)))
		hoverBrush, _, _ := trayGDI32.NewProc("CreateSolidBrush").Call(0x403A34)
		trayGDI32.NewProc("FillRgn").Call(dc, region, hoverBrush)
		trayGDI32.NewProc("DeleteObject").Call(region)
		trayGDI32.NewProc("DeleteObject").Call(hoverBrush)
	}
	font, _, _ := trayGDI32.NewProc("CreateFontW").Call(uintptr(int64(-14*t.scale)), 0, 0, 0, 400, 0, 0, 0, 1, 0, 0, 5, 0, uintptr(unsafe.Pointer(windows.StringToUTF16Ptr("Microsoft YaHei UI"))))
	old, _, _ := trayGDI32.NewProc("SelectObject").Call(dc, font)
	defer func() { trayGDI32.NewProc("SelectObject").Call(dc, old); trayGDI32.NewProc("DeleteObject").Call(font) }()
	trayGDI32.NewProc("SetBkMode").Call(dc, 1)
	trayGDI32.NewProc("SetTextColor").Call(dc, 0xF5F3F1)
	for i, label := range []string{"打开软件", "退出软件"} {
		y := int32(8*t.scale) + int32(i)*int32(32*t.scale)
		bounds := trayRect{int32(8 * t.scale), y, t.width - int32(8*t.scale), y + int32(32*t.scale)}
		text := windows.StringToUTF16(label)
		trayUser32.NewProc("DrawTextW").Call(dc, uintptr(unsafe.Pointer(&text[0])), uintptr(len(text)-1), uintptr(unsafe.Pointer(&bounds)), 0x25)
	}
}
