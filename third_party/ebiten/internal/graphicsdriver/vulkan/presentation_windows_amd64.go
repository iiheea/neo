//go:build windows && amd64

package vulkan

import (
	"fmt"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

type win32SurfaceInfo struct {
	header
	Flags            uint32
	Instance, Window uintptr
}
type surfaceCapabilities struct {
	MinImages, MaxImages                                           uint32
	CurrentExtent, MinExtent, MaxExtent                            [2]uint32
	MaxLayers, Transforms, CurrentTransform, CompositeAlpha, Usage uint32
}
type surfaceFormat struct{ Format, ColorSpace uint32 }

type PresentationInfo struct {
	GraphicsQueueCanPresent    bool        `json:"graphics_queue_can_present"`
	CompositeAlphaMask         uint32      `json:"composite_alpha_mask"`
	SupportsPremultipliedAlpha bool        `json:"supports_premultiplied_alpha"`
	AlphaModes                 []string    `json:"alpha_modes"`
	Formats                    [][2]uint32 `json:"surface_formats"`
	NativeWindowCreated        bool        `json:"native_window_created"`
	WindowWasVisible           bool        `json:"window_was_visible"`
	WindowNoActivate           bool        `json:"window_no_activate"`
	SwapchainPresented         bool        `json:"swapchain_presented"`
}

// OpenForPresentationProbe enables only the required WSI instance extensions.
// It still creates no window; ProbePresentation owns a hidden temporary HWND.
func OpenForPresentationProbe() (*Device, error) { return open(true) }
func (d *Device) extension(name string, args ...any) (uintptr, error) {
	procName, err := windows.BytePtrFromString(name)
	if err != nil {
		return 0, err
	}
	address, _, _ := d.proc("vkGetInstanceProcAddr").Call(d.instance, uintptr(unsafe.Pointer(procName)))
	runtime.KeepAlive(procName)
	if address == 0 {
		return 0, fmt.Errorf("Vulkan WSI procedure unavailable: %s", name)
	}
	nativeArgs(d.callArgs[:], args)
	result, _, _ := syscall.SyscallN(address, d.callArgs[:len(args)]...)
	runtime.KeepAlive(args)
	return result, nil
}
func (d *Device) extensionResult(name string, args ...any) error {
	result, err := d.extension(name, args...)
	if err != nil {
		return err
	}
	if int32(result) != 0 {
		return fmt.Errorf("%s: VkResult %d", name, int32(result))
	}
	return nil
}

// ProbePresentation asks the real driver about the selected Windows surface.
// The HWND has neither WS_VISIBLE nor activation rights, is never shown and is
// destroyed on the creating thread. No swapchain is made or presented.
func (d *Device) ProbePresentation() (_ PresentationInfo, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if d.device == 0 {
		return PresentationInfo{}, fmt.Errorf("Vulkan device is closed")
	}
	user := windows.NewLazySystemDLL("user32.dll")
	kernel := windows.NewLazySystemDLL("kernel32.dll")
	class, _ := windows.UTF16PtrFromString("STATIC")
	title, _ := windows.UTF16PtrFromString("RainGo Vulkan hidden WSI probe")
	instance, _, _ := kernel.NewProc("GetModuleHandleW").Call(0)
	hwnd, _, winErr := user.NewProc("CreateWindowExW").Call(0x08000080, uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(title)), 0x80000000, 0, 0, 64, 64, 0, 0, instance, 0)
	runtime.KeepAlive(class)
	runtime.KeepAlive(title)
	if hwnd == 0 {
		return PresentationInfo{}, fmt.Errorf("hidden Vulkan HWND: %w", winErr)
	}
	defer user.NewProc("DestroyWindow").Call(hwnd)
	visible, _, _ := user.NewProc("IsWindowVisible").Call(hwnd)
	result := PresentationInfo{NativeWindowCreated: true, WindowWasVisible: visible != 0, WindowNoActivate: true}
	if result.WindowWasVisible {
		return result, fmt.Errorf("Vulkan probe HWND unexpectedly visible")
	}
	create := win32SurfaceInfo{header: header{SType: 1000009000}, Instance: instance, Window: hwnd}
	var surface uint64
	if err = d.extensionResult("vkCreateWin32SurfaceKHR", d.instance, pointer(&create), 0, pointer(&surface)); err != nil {
		return result, err
	}
	defer d.extension("vkDestroySurfaceKHR", d.instance, uintptr(surface), 0)
	var supported uint32
	if err = d.extensionResult("vkGetPhysicalDeviceSurfaceSupportKHR", d.physical, d.info.QueueFamily, uintptr(surface), pointer(&supported)); err != nil {
		return result, err
	}
	result.GraphicsQueueCanPresent = supported != 0
	var capabilities surfaceCapabilities
	if err = d.extensionResult("vkGetPhysicalDeviceSurfaceCapabilitiesKHR", d.physical, uintptr(surface), pointer(&capabilities)); err != nil {
		return result, err
	}
	result.CompositeAlphaMask = capabilities.CompositeAlpha
	result.SupportsPremultipliedAlpha = capabilities.CompositeAlpha&2 != 0
	for _, mode := range []struct {
		Bit  uint32
		Name string
	}{{1, "opaque"}, {2, "premultiplied"}, {4, "postmultiplied"}, {8, "inherit"}} {
		if capabilities.CompositeAlpha&mode.Bit != 0 {
			result.AlphaModes = append(result.AlphaModes, mode.Name)
		}
	}
	var count uint32
	if err = d.extensionResult("vkGetPhysicalDeviceSurfaceFormatsKHR", d.physical, uintptr(surface), pointer(&count), 0); err != nil {
		return result, err
	}
	if count == 0 || count > 1024 {
		return result, fmt.Errorf("Vulkan surface format count %d", count)
	}
	formats := make([]surfaceFormat, count)
	if err = d.extensionResult("vkGetPhysicalDeviceSurfaceFormatsKHR", d.physical, uintptr(surface), pointer(&count), pointer(&formats[0])); err != nil {
		return result, err
	}
	for _, format := range formats[:count] {
		result.Formats = append(result.Formats, [2]uint32{format.Format, format.ColorSpace})
	}
	return result, nil
}
