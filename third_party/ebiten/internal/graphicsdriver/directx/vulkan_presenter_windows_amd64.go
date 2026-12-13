//go:build windows && amd64 && !microsoftgdk

package directx

import (
	"fmt"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// SharedVulkanPresenter owns presentation and a shared transport texture only.
// There are no D3D draw/shader calls here: the canvas remains native Vulkan.
// A keyed mutex transfers ownership between Vulkan (0->1) and DXGI (1->0).
type SharedVulkanPresenter struct {
	device           *_ID3D11Device
	context          *_ID3D11DeviceContext
	factory          *_IDXGIFactory4
	swap             *_IDXGISwapChain
	texture          *_ID3D11Texture2D
	mutex            unsafe.Pointer
	handle           windows.Handle
	composition      *_IDCompositionDevice
	target           *_IDCompositionTarget
	visual           *_IDCompositionVisual
	width, height    int
	vendor, deviceID uint32
}

var iidResource1 = windows.GUID{Data1: 0x30961379, Data2: 0x4609, Data3: 0x4a41, Data4: [8]byte{0x99, 0x8e, 0x54, 0xfe, 0x56, 0x7e, 0xe0, 0xc1}}
var iidKeyedMutex = windows.GUID{Data1: 0x9d8e1289, Data2: 0xd7b3, Data3: 0x465f, Data4: [8]byte{0x81, 0x26, 0x25, 0x0e, 0x34, 0x9a, 0xf8, 0x5d}}

func sharedMethod(object unsafe.Pointer, index int) uintptr {
	return unsafe.Slice(*(**uintptr)(object), index+1)[index]
}
func sharedQuery(object unsafe.Pointer, iid *windows.GUID) (unsafe.Pointer, error) {
	var result unsafe.Pointer
	r, _, _ := syscall.SyscallN(sharedMethod(object, 0), uintptr(object), uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&result)))
	runtime.KeepAlive(iid)
	if int32(r) < 0 {
		return nil, fmt.Errorf("Vulkan DXGI QueryInterface HRESULT %#x", uint32(r))
	}
	return result, nil
}
func sharedRelease(object unsafe.Pointer) {
	if object != nil {
		syscall.SyscallN(sharedMethod(object, 2), uintptr(object))
	}
}

// A DXGI 1.0 factory remains in compatibility mode even after QueryInterface.
// Keyed shared textures require a factory created by CreateDXGIFactory1.
func newVulkanDXGIFactory() (*_IDXGIFactory4, error) {
	var factory *_IDXGIFactory4
	r, _, _ := dxgi.NewProc("CreateDXGIFactory1").Call(uintptr(unsafe.Pointer(&_IID_IDXGIFactory4)), uintptr(unsafe.Pointer(&factory)))
	if int32(r) < 0 {
		return nil, fmt.Errorf("Vulkan CreateDXGIFactory1 HRESULT %#x", uint32(r))
	}
	return factory, nil
}

func NewSharedVulkanPresenter(window uintptr, vendor, deviceID uint32) (p *SharedVulkanPresenter, err error) {
	p = &SharedVulkanPresenter{vendor: vendor, deviceID: deviceID}
	defer func(owned *SharedVulkanPresenter) {
		if err != nil {
			owned.Close()
		}
	}(p)
	factory, err := newVulkanDXGIFactory()
	if err != nil {
		return nil, err
	}
	p.factory = factory
	var adapter *_IDXGIAdapter1
	for n := uint32(0); n < 32; n++ {
		a, e := p.factory.EnumAdapters1(n)
		if e != nil {
			break
		}
		desc, e := a.GetDesc1()
		if e == nil && desc.VendorId == vendor && desc.DeviceId == deviceID {
			adapter = a
			break
		}
		a.Release()
	}
	if adapter == nil {
		return nil, fmt.Errorf("no DXGI adapter matches Vulkan %04x:%04x", vendor, deviceID)
	}
	defer adapter.Release()
	dev, _, ctx, err := _D3D11CreateDevice(unsafe.Pointer(adapter), _D3D_DRIVER_TYPE_UNKNOWN, 0, 0x20, []_D3D_FEATURE_LEVEL{_D3D_FEATURE_LEVEL_11_0}, true, true)
	if err != nil {
		return nil, err
	}
	p.device = (*_ID3D11Device)(dev)
	p.context = (*_ID3D11DeviceContext)(ctx)
	p.composition, err = _DCompositionCreateDevice(nil)
	if err != nil {
		return nil, err
	}
	p.target, err = p.composition.CreateTargetForHwnd(windows.HWND(window), false)
	if err != nil {
		return nil, err
	}
	p.visual, err = p.composition.CreateVisual()
	if err != nil {
		return nil, err
	}
	if err = p.target.SetRoot(p.visual); err != nil {
		return nil, err
	}
	return p, nil
}

// Prepare requires the caller to release its old Vulkan import first on resize.
func (p *SharedVulkanPresenter) Prepare(width, height int) (windows.Handle, error) {
	if p.width == width && p.height == height {
		return p.handle, nil
	}
	p.releaseTexture()
	desc := _D3D11_TEXTURE2D_DESC{Width: uint32(width), Height: uint32(height), MipLevels: 1, ArraySize: 1, Format: _DXGI_FORMAT_R8G8B8A8_UNORM, SampleDesc: _DXGI_SAMPLE_DESC{Count: 1}, BindFlags: 0x28, MiscFlags: 0x900}
	var err error
	p.texture, err = p.device.CreateTexture2D(&desc, nil)
	if err != nil {
		return 0, fmt.Errorf("shared transport texture %+v: %w", desc, err)
	}
	resource, err := sharedQuery(unsafe.Pointer(p.texture), &iidResource1)
	if err != nil {
		return 0, err
	}
	defer sharedRelease(resource)
	r, _, _ := syscall.SyscallN(sharedMethod(resource, 13), uintptr(resource), 0, 0x80000001, 0, uintptr(unsafe.Pointer(&p.handle)))
	if int32(r) < 0 {
		return 0, fmt.Errorf("Vulkan CreateSharedHandle HRESULT %#x", uint32(r))
	}
	p.mutex, err = sharedQuery(unsafe.Pointer(p.texture), &iidKeyedMutex)
	if err != nil {
		return 0, err
	}
	if p.swap == nil {
		swap := &_DXGI_SWAP_CHAIN_DESC1{Width: uint32(width), Height: uint32(height), Format: _DXGI_FORMAT_R8G8B8A8_UNORM, SampleDesc: _DXGI_SAMPLE_DESC{Count: 1}, BufferUsage: _DXGI_USAGE_RENDER_TARGET_OUTPUT, BufferCount: 2, Scaling: _DXGI_SCALING_STRETCH, SwapEffect: _DXGI_SWAP_EFFECT_FLIP_SEQUENTIAL, AlphaMode: _DXGI_ALPHA_MODE(1)}
		p.swap, err = p.factory.CreateSwapChainForComposition(unsafe.Pointer(p.device), swap, nil)
		if err != nil {
			return 0, err
		}
		if err = p.visual.SetContent(unsafe.Pointer(p.swap)); err != nil {
			return 0, err
		}
	} else {
		if err = p.swap.ResizeBuffers(2, uint32(width), uint32(height), _DXGI_FORMAT_R8G8B8A8_UNORM, 0); err != nil {
			return 0, err
		}
	}
	if err = p.composition.Commit(); err != nil {
		return 0, err
	}
	p.width, p.height = width, height
	return p.handle, nil
}
func (p *SharedVulkanPresenter) acquire(key uint64) error {
	r, _, _ := syscall.SyscallN(sharedMethod(p.mutex, 8), uintptr(p.mutex), uintptr(key), 10000)
	if r != 0 {
		return fmt.Errorf("Vulkan DXGI keyed AcquireSync(%d) HRESULT %#x", key, uint32(r))
	}
	return nil
}
func (p *SharedVulkanPresenter) release(key uint64) error {
	r, _, _ := syscall.SyscallN(sharedMethod(p.mutex, 9), uintptr(p.mutex), uintptr(key))
	if r != 0 {
		return fmt.Errorf("Vulkan DXGI keyed ReleaseSync(%d) HRESULT %#x", key, uint32(r))
	}
	return nil
}
func (p *SharedVulkanPresenter) Present(vsync bool) (occluded bool, err error) {
	if err := p.acquire(1); err != nil {
		return false, err
	}
	back, err := p.swap.GetBuffer(0, &_IID_ID3D11Texture2D)
	if err != nil {
		_ = p.release(0)
		return false, err
	}
	syscall.SyscallN(p.context.vtbl.CopyResource, uintptr(unsafe.Pointer(p.context)), uintptr(back), uintptr(unsafe.Pointer(p.texture)))
	(*_ID3D11Texture2D)(back).Release()
	syscall.SyscallN(p.context.vtbl.Flush, uintptr(unsafe.Pointer(p.context)))
	if err = p.release(0); err != nil {
		return false, err
	}
	interval := uint32(0)
	if vsync {
		interval = 1
	}
	return p.swap.Present(interval, 0)
}

// ReadSharedRGBA is diagnostic-only: staging/map never occurs on presentation.
func (p *SharedVulkanPresenter) ReadSharedRGBA() ([]byte, error) {
	if err := p.acquire(0); err != nil {
		return nil, err
	}
	defer p.release(0)
	desc := _D3D11_TEXTURE2D_DESC{Width: uint32(p.width), Height: uint32(p.height), MipLevels: 1, ArraySize: 1, Format: _DXGI_FORMAT_R8G8B8A8_UNORM, SampleDesc: _DXGI_SAMPLE_DESC{Count: 1}, Usage: _D3D11_USAGE(3), CPUAccessFlags: 0x20000}
	staging, err := p.device.CreateTexture2D(&desc, nil)
	if err != nil {
		return nil, err
	}
	defer staging.Release()
	syscall.SyscallN(p.context.vtbl.CopyResource, uintptr(unsafe.Pointer(p.context)), uintptr(unsafe.Pointer(staging)), uintptr(unsafe.Pointer(p.texture)))
	var mapped _D3D11_MAPPED_SUBRESOURCE
	if err = p.context.Map(unsafe.Pointer(staging), 0, _D3D11_MAP(1), 0, &mapped); err != nil {
		return nil, err
	}
	defer p.context.Unmap(unsafe.Pointer(staging), 0)
	pixels := make([]byte, p.width*p.height*4)
	data := unsafe.Slice((*byte)(mapped.pData), int(mapped.RowPitch)*p.height)
	for y := 0; y < p.height; y++ {
		copy(pixels[y*p.width*4:(y+1)*p.width*4], data[y*int(mapped.RowPitch):y*int(mapped.RowPitch)+p.width*4])
	}
	return pixels, nil
}
func (p *SharedVulkanPresenter) releaseTexture() {
	if p.handle != 0 {
		windows.CloseHandle(p.handle)
		p.handle = 0
	}
	sharedRelease(p.mutex)
	p.mutex = nil
	if p.texture != nil {
		p.texture.Release()
		p.texture = nil
	}
	p.width, p.height = 0, 0
}
func (p *SharedVulkanPresenter) Close() {
	if p == nil {
		return
	}
	p.releaseTexture()
	if p.visual != nil {
		_ = p.visual.SetContent(nil)
		p.visual.Release()
		p.visual = nil
	}
	if p.target != nil {
		p.target.Release()
		p.target = nil
	}
	if p.composition != nil {
		_ = p.composition.Commit()
		p.composition.Release()
		p.composition = nil
	}
	if p.swap != nil {
		p.swap.Release()
		p.swap = nil
	}
	if p.context != nil {
		p.context.Release()
		p.context = nil
	}
	if p.device != nil {
		p.device.Release()
		p.device = nil
	}
	if p.factory != nil {
		p.factory.Release()
		p.factory = nil
	}
}

// WaitForIdle waits only for the shared transport texture before a resize.
func (p *SharedVulkanPresenter) WaitForIdle() error {
	if p.mutex == nil {
		return nil
	}
	if err := p.acquire(0); err != nil {
		return err
	}
	return p.release(0)
}
