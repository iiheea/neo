//go:build windows && amd64 && !microsoftgdk

package directx

import (
	"golang.org/x/sys/windows"
	"os"
	"runtime"
	"syscall"
	"testing"
	"unsafe"
)

func TestVulkanSharedTextureCreation(t *testing.T) {
	if os.Getenv("RAIN_VULKAN_SHADER_PACK") == "" {
		t.Skip("GPU opt-in required")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	f4, err := newVulkanDXGIFactory()
	if err != nil {
		t.Fatal(err)
	}
	defer f4.Release()
	var adapter *_IDXGIAdapter1
	for i := uint32(0); i < 32; i++ {
		a, e := f4.EnumAdapters1(i)
		if e != nil {
			break
		}
		desc, e := a.GetDesc1()
		if e == nil && desc.VendorId == 4318 {
			adapter = a
			t.Logf("adapter %s", windows.UTF16ToString(desc.Description[:]))
			break
		}
		a.Release()
	}
	if adapter == nil {
		t.Fatal("no NVIDIA adapter")
	}
	defer adapter.Release()
	dev, level, ctx, err := _D3D11CreateDevice(unsafe.Pointer(adapter), _D3D_DRIVER_TYPE_UNKNOWN, 0, 0x20, []_D3D_FEATURE_LEVEL{_D3D_FEATURE_LEVEL_11_0}, true, true)
	if err != nil {
		t.Fatal(err)
	}
	d := (*_ID3D11Device)(dev)
	defer d.Release()
	defer (*_ID3D11DeviceContext)(ctx).Release()
	flags, _, _ := syscall.SyscallN(d.vtbl.GetCreationFlags, uintptr(dev))
	t.Logf("feature level %#x flags %#x descriptor size%d", level, flags, unsafe.Sizeof(_D3D11_TEXTURE2D_DESC{}))
	for _, format := range []_DXGI_FORMAT{28, 87} {
		for _, misc := range []uint32{0, 2, 0x100, 0x800, 0x900} {
			desc := _D3D11_TEXTURE2D_DESC{Width: 64, Height: 64, MipLevels: 1, ArraySize: 1, Format: format, SampleDesc: _DXGI_SAMPLE_DESC{Count: 1}, BindFlags: 0x28, MiscFlags: misc}
			tex, err := d.CreateTexture2D(&desc, nil)
			wantSuccess := misc != 0x800
			if (err == nil) != wantSuccess {
				t.Fatalf("format%d misc%#x create err=%v, want success=%v", format, misc, err, wantSuccess)
			}
			if err != nil {
				t.Logf("expected unsupported NT-handle-only flag: format%d misc%#x: %v", format, misc, err)
				continue
			}
			var actual _D3D11_TEXTURE2D_DESC
			syscall.SyscallN(sharedMethod(unsafe.Pointer(tex), 10), uintptr(unsafe.Pointer(tex)), uintptr(unsafe.Pointer(&actual)))
			if actual.Width != desc.Width || actual.Height != desc.Height || actual.Format != format || actual.MiscFlags != misc {
				tex.Release()
				t.Fatalf("driver changed texture descriptor: got %+v want %+v", actual, desc)
			}
			if misc == 0x900 {
				resource, queryErr := sharedQuery(unsafe.Pointer(tex), &iidResource1)
				if queryErr != nil {
					tex.Release()
					t.Fatal(queryErr)
				}
				var handle windows.Handle
				r, _, _ := syscall.SyscallN(sharedMethod(resource, 13), uintptr(resource), 0, 0x80000001, 0, uintptr(unsafe.Pointer(&handle)))
				sharedRelease(resource)
				if int32(r) < 0 || handle == 0 {
					tex.Release()
					t.Fatalf("CreateSharedHandle failed: HRESULT %#x handle=%v", uint32(r), handle)
				}
				_ = windows.CloseHandle(handle)
				keyed, queryErr := sharedQuery(unsafe.Pointer(tex), &iidKeyedMutex)
				if queryErr != nil {
					tex.Release()
					t.Fatal(queryErr)
				}
				sharedRelease(keyed)
			}
			t.Logf("format%d misc%#x shared texture OK", format, misc)
			tex.Release()
		}
	}
}
