//go:build windows && amd64 && !microsoftgdk

package vulkan

import (
	"github.com/hajimehoshi/ebiten/v2/internal/graphicsdriver"
	"golang.org/x/sys/windows"
	"image"
	"os"
	"runtime"
	"testing"
	"unsafe"
)

func TestSharedGPUTransparentPresentationAndResize(t *testing.T) {
	if os.Getenv("RAIN_VULKAN_SHADER_PACK") == "" {
		t.Skip("explicit Vulkan GPU test opt-in required")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	user := windows.NewLazySystemDLL("user32.dll")
	class, _ := windows.UTF16PtrFromString("STATIC")
	title, _ := windows.UTF16PtrFromString("Rain Vulkan hidden GPU composition test")
	hwnd, _, err := user.NewProc("CreateWindowExW").Call(0x08200080, uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(title)), 0x80000000, 0, 0, 64, 64, 0, 0, 0, 0)
	runtime.KeepAlive(class)
	runtime.KeepAlive(title)
	if hwnd == 0 {
		t.Fatal(err)
	}
	defer user.NewProc("DestroyWindow").Call(hwnd)
	g, openErr := NewGraphics()
	if openErr != nil {
		t.Fatal(openErr)
	}
	defer g.Close()
	g.SetWindow(hwnd)
	g.SetVsyncEnabled(false)
	if err := g.Initialize(); err != nil {
		t.Fatal(err)
	}
	frame := 0
	for _, size := range []image.Point{{13, 9}, {37, 23}, {5, 7}} {
		img, err := g.NewScreenFramebufferImage(size.X, size.Y)
		if err != nil {
			t.Fatal(err)
		}
		for repeat := 0; repeat < 3; repeat++ {
			before := g.submissions.Load()
			pixels := make([]byte, size.X*size.Y*4)
			for y := 0; y < size.Y; y++ {
				for x := 0; x < size.X; x++ {
					offset := (y*size.X + x) * 4
					alpha := byte((x + y + repeat) % 4 * 85)
					pixels[offset], pixels[offset+1], pixels[offset+2], pixels[offset+3] = alpha/2, alpha/3, alpha/5, alpha
				}
			}
			if err = img.WritePixels([]graphicsdriver.PixelsArgs{{Pixels: pixels, Region: image.Rect(0, 0, size.X, size.Y)}}); err != nil {
				t.Fatal(err)
			}
			if err = g.End(graphicsdriver.FlushModePresent); err != nil {
				t.Fatal(err)
			}
			if submitted := g.submissions.Load() - before; submitted != 1 {
				t.Fatalf("frame upload and shared copy used %d submissions; want one completed batch", submitted)
			}
			actual, err := g.shared.dx.ReadSharedRGBA()
			if err != nil {
				t.Fatal(err)
			}
			for n := range pixels {
				if pixels[n] != actual[n] {
					t.Fatalf("shared GPU frame%d %dx%d byte%d got%d want%d", frame, size.X, size.Y, n, actual[n], pixels[n])
				}
			}
			// Present the same completed framebuffer without an intervening draw.
			// The image layout can stay unchanged while the shared copy is real work.
			before = g.submissions.Load()
			if err = g.End(graphicsdriver.FlushModePresent); err != nil {
				t.Fatal(err)
			}
			if g.submissions.Load() != before+1 {
				t.Fatal("unchanged framebuffer presentation was treated as an empty batch")
			}
			visible, _, _ := user.NewProc("IsWindowVisible").Call(hwnd)
			if visible != 0 {
				t.Fatal("diagnostic window became visible")
			}
			frame++
		}
		img.Dispose()
	}
	if g.sharedPresents.Load() != 18 || g.readbacks.Load() != 0 || g.presents.Load() != 0 {
		t.Fatalf("unexpected shared/CPU presentation counters: %+v", g.DebugInfo())
	}
	t.Logf("18 native Vulkan -> shared RGBA GPU texture -> premultiplied DirectComposition presents; 3 sizes, including repeated unchanged framebuffers; full transferred bytes exact; diagnostic D3D staging only; window invisible; no Vulkan CPU readback: %+v", g.DeviceInfo())
	if err = g.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if g.d != nil || g.shared != nil || len(g.images) != 0 || len(g.shaders) != 0 || !g.closed.Load() || !g.resourcesReleased.Load() {
		t.Fatalf("native resources still retained after shutdown: %+v", g.DebugInfo())
	}
	if err = g.Shutdown(); err != nil {
		t.Fatal("repeated shutdown:", err)
	}
}
func TestWindows64InteropABI(t *testing.T) {
	for _, row := range []struct {
		name         string
		actual, want uintptr
	}{{"VkExternalMemoryImageCreateInfo", unsafe.Sizeof(externalImageInfo{}), 24}, {"VkImportMemoryWin32HandleInfoKHR", unsafe.Sizeof(importWin32Info{}), 40}, {"VkMemoryDedicatedAllocateInfo", unsafe.Sizeof(dedicatedMemoryInfo{}), 32}, {"VkWin32KeyedMutexAcquireReleaseInfoKHR", unsafe.Sizeof(keyedMutexInfo{}), 72}, {"VkImageCopy", unsafe.Sizeof(imageToImageCopy{}), 68}, {"VkSamplerCreateInfo", unsafe.Sizeof(samplerInfo{}), 80}, {"VkDescriptorImageInfo", unsafe.Sizeof(descriptorImageInfo{}), 24}} {
		if row.actual != row.want {
			t.Errorf("%s got%d want%d", row.name, row.actual, row.want)
		}
	}
}
