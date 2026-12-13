//go:build windows && amd64

package vulkan

import (
	"fmt"
	"image"
	"runtime"
	"unsafe"

	"github.com/hajimehoshi/ebiten/v2/internal/graphicsdriver"
	"golang.org/x/sys/windows"
)

// This first presenter preserves premultiplied pixel alpha through Win32's
// layered-window API. Rendering remains entirely Vulkan. Readback presentation
// is a correctness path; GPU shared-surface composition replaces it before
// resource acceptance. It is never represented as a zero-copy path.
type layeredPresenter struct {
	user, gdi               *windows.LazyDLL
	window, dc, bitmap, old uintptr
	bits                    unsafe.Pointer
	width, height           int
	pixels                  []byte
}
type bitmapInfo struct {
	Size                   uint32
	Width, Height          int32
	Planes, BitCount       uint16
	Compression, SizeImage uint32
	XPels, YPels           int32
	Used, Important        uint32
	Colors                 [1]uint32
}
type winRect struct{ Left, Top, Right, Bottom int32 }
type winPoint struct{ X, Y int32 }
type winSize struct{ W, H int32 }

func (g *Graphics) presentLayered(img *Image) error {
	g.presentationReadbacks.Add(1)
	if g.presenter == nil {
		g.presenter = &layeredPresenter{window: g.window, user: windows.NewLazySystemDLL("user32.dll"), gdi: windows.NewLazySystemDLL("gdi32.dll")}
	}
	p := g.presenter
	if len(p.pixels) != img.width*img.height*4 {
		p.pixels = make([]byte, img.width*img.height*4)
	}
	if err := img.ReadPixels([]graphicsdriver.PixelsArgs{{Pixels: p.pixels, Region: image.Rect(0, 0, img.width, img.height)}}); err != nil {
		return err
	}
	var result error
	update := func() { result = p.update(img.width, img.height) }
	if g.mainThread != nil {
		g.mainThread(update)
	} else {
		update()
	}
	if result == nil {
		g.presents.Add(1)
	}
	return result
}
func (p *layeredPresenter) update(width, height int) error {
	if p.width != width || p.height != height {
		p.closeBitmap()
		dc, _, err := p.gdi.NewProc("CreateCompatibleDC").Call(0)
		if dc == 0 {
			return fmt.Errorf("Vulkan layered memory DC: %w", err)
		}
		p.dc = dc
		info := bitmapInfo{Size: 40, Width: int32(width), Height: -int32(height), Planes: 1, BitCount: 32}
		bitmap, _, err := p.gdi.NewProc("CreateDIBSection").Call(p.dc, uintptr(unsafe.Pointer(&info)), 0, uintptr(unsafe.Pointer(&p.bits)), 0, 0)
		runtime.KeepAlive(info)
		if bitmap == 0 {
			return fmt.Errorf("Vulkan layered DIB: %w", err)
		}
		p.bitmap = bitmap
		p.old, _, _ = p.gdi.NewProc("SelectObject").Call(p.dc, bitmap)
		p.width, p.height = width, height
	}
	bgra := unsafe.Slice((*byte)(p.bits), len(p.pixels))
	for i := 0; i < len(p.pixels); i += 4 {
		bgra[i], bgra[i+1], bgra[i+2], bgra[i+3] = p.pixels[i+2], p.pixels[i+1], p.pixels[i], p.pixels[i+3]
	}
	style, _, _ := p.user.NewProc("GetWindowLongPtrW").Call(p.window, ^uintptr(19)) // GWL_EXSTYLE=-20
	if style&0x80000 == 0 {
		p.user.NewProc("SetWindowLongPtrW").Call(p.window, ^uintptr(19), style|0x80000)
	}
	var rect winRect
	ok, _, err := p.user.NewProc("GetWindowRect").Call(p.window, uintptr(unsafe.Pointer(&rect)))
	if ok == 0 {
		return fmt.Errorf("Vulkan layered window bounds: %w", err)
	}
	destination := winPoint{rect.Left, rect.Top}
	source := winPoint{}
	size := winSize{int32(width), int32(height)}
	blend := [4]byte{0, 0, 255, 1}
	ok, _, err = p.user.NewProc("UpdateLayeredWindow").Call(p.window, 0, uintptr(unsafe.Pointer(&destination)), uintptr(unsafe.Pointer(&size)), p.dc, uintptr(unsafe.Pointer(&source)), 0, uintptr(unsafe.Pointer(&blend)), 2)
	runtime.KeepAlive(destination)
	runtime.KeepAlive(source)
	runtime.KeepAlive(size)
	runtime.KeepAlive(blend)
	if ok == 0 {
		return fmt.Errorf("Vulkan premultiplied layered presentation: %w", err)
	}
	return nil
}
func (p *layeredPresenter) closeBitmap() {
	if p.dc != 0 {
		if p.old != 0 {
			p.gdi.NewProc("SelectObject").Call(p.dc, p.old)
		}
		if p.bitmap != 0 {
			p.gdi.NewProc("DeleteObject").Call(p.bitmap)
		}
		p.gdi.NewProc("DeleteDC").Call(p.dc)
	}
	p.dc, p.bitmap, p.old = 0, 0, 0
	p.bits = nil
	p.width, p.height = 0, 0
}
func (p *layeredPresenter) close() { p.closeBitmap(); p.pixels = nil }
