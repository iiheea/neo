//go:build windows

package glfw

import "testing"

func TestRainMaximizedContentStaysInsideMonitorWorkArea(t *testing.T) {
	for _, c := range []struct{ proposed, work, want _RECT }{
		{_RECT{left: -8, top: -8, right: 1928, bottom: 1040}, _RECT{right: 1920, bottom: 1032}, _RECT{right: 1920, bottom: 1032}},
		{_RECT{left: -2576, top: -16, right: 16, bottom: 1456}, _RECT{left: -2560, top: 40, right: 0, bottom: 1440}, _RECT{left: -2560, top: 40, right: 0, bottom: 1440}},
		{_RECT{left: 1920, right: 3840, bottom: 1080}, _RECT{left: 1920, right: 3840, bottom: 1040}, _RECT{left: 1920, right: 3840, bottom: 1040}},
	} {
		if got := rainMaximizedClientRect(c.proposed, c.work); got != c.want {
			t.Fatalf("off-screen maximized client: got %+v want %+v", got, c.want)
		}
	}
}

func TestRainBorderlessNativeCapabilitiesKeepExactClientGeometry(t *testing.T) {
	w := &Window{resizable: true, maxwidth: DontCare, maxheight: DontCare}
	style := w.getWindowStyle()
	want := uint32(_WS_CAPTION | _WS_THICKFRAME | _WS_MINIMIZEBOX | _WS_MAXIMIZEBOX | _WS_SYSMENU)
	if style&want != want {
		t.Fatalf("native animation and resize capabilities missing: %#x", style)
	}
	for _, dpi := range []uint32{96, 120, 144, 192} {
		r := _RECT{right: 1280, bottom: 800}
		if err := _AdjustWindowRectExForDpi(&r, style, false, w.getWindowExStyle(), dpi); err != nil {
			t.Fatal(err)
		}
		if r.left != 0 || r.top != 0 || r.right != 1280 || r.bottom != 800 {
			t.Fatalf("DPI %d introduced a phantom frame: %+v", dpi, r)
		}
	}
	w.decorated = true
	decorated := w.getWindowStyle()
	if rainClientFrameStyle(decorated) != decorated {
		t.Fatal("ordinary decorated windows changed")
	}
	w.decorated, w.resizable = false, false
	if w.getWindowStyle()&_WS_THICKFRAME != 0 {
		t.Fatal("fixed windows acquired resize borders")
	}
}
