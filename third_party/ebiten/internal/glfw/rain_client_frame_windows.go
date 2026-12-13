//go:build windows

package glfw

// A POPUP with CAPTION is Rain custom chrome with native frame capabilities.
// Its WM_NCCALCSIZE uses the whole window as client space, including at high DPI.
// Passing the native capabilities to AdjustWindowRect would add a phantom
// title-bar margin and grow the restored client size on each round trip.
func rainClientFrameStyle(style uint32) uint32 {
	if style&(_WS_POPUP|_WS_CAPTION) == _WS_POPUP|_WS_CAPTION {
		return style &^ (_WS_CAPTION | _WS_THICKFRAME)
	}
	return style
}

// A maximized thick-frame window extends its invisible resize margin beyond
// the monitor work area. Keep client content inside that work area instead of
// treating the off-screen margin as drawable UI.
func rainMaximizedClientRect(proposed, work _RECT) _RECT {
	return _RECT{left: max(proposed.left, work.left), top: max(proposed.top, work.top), right: min(proposed.right, work.right), bottom: min(proposed.bottom, work.bottom)}
}
