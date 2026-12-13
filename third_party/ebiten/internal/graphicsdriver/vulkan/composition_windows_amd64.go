//go:build windows && amd64 && !microsoftgdk

package vulkan

import (
	"fmt"
	"os"
	"unsafe"

	"github.com/hajimehoshi/ebiten/v2/internal/graphicsdriver/directx"
)

type externalImageInfo struct {
	header
	HandleTypes uint32
}
type importWin32Info struct {
	header
	HandleType uint32
	Handle     uintptr
	Name       unsafe.Pointer
}
type win32MemoryProperties struct {
	header
	MemoryTypeBits uint32
}
type dedicatedMemoryInfo struct {
	header
	Image, Buffer uint64
}
type keyedMutexInfo struct {
	header
	AcquireCount                         uint32
	AcquireMemory, AcquireKeys, Timeouts unsafe.Pointer
	ReleaseCount                         uint32
	ReleaseMemory, ReleaseKeys           unsafe.Pointer
}
type imageToImageCopy struct {
	SourceSubresource      [4]uint32
	SourceOffset           [3]int32
	DestinationSubresource [4]uint32
	DestinationOffset      [3]int32
	Extent                 [3]uint32
}
type sharedPresenter struct {
	g             *Graphics
	dx            *directx.SharedVulkanPresenter
	image         *Image
	width, height int
}

func (g *Graphics) SupportsDirectComposition() bool {
	return os.Getenv("RAIN_VULKAN_PRESENTER") != "layered"
}
func (g *Graphics) SupportsTransparentDirectComposition() bool {
	return g.SupportsDirectComposition()
}
func (g *Graphics) present(img *Image) error {
	if os.Getenv("RAIN_VULKAN_PRESENTER") == "layered" {
		return g.presentLayered(img)
	}
	return g.presentShared(img)
}
func (g *Graphics) ensureSharedPresenter() error {
	if g.shared == nil {
		dx, err := directx.NewSharedVulkanPresenter(g.window, g.d.info.VendorID, g.d.info.DeviceID)
		if err != nil {
			return err
		}
		g.shared = &sharedPresenter{g: g, dx: dx}
	}
	return nil
}

func (g *Graphics) presentShared(source *Image) error {
	if err := g.ensureSharedPresenter(); err != nil {
		return err
	}
	p := g.shared
	d := g.d
	if p.width != source.width || p.height != source.height {
		if p.image != nil {
			if err := p.dx.WaitForIdle(); err != nil {
				return err
			}
			p.image.destroy()
			p.image = nil
		}
		handle, err := p.dx.Prepare(source.width, source.height)
		if err != nil {
			return err
		}
		imported := &Image{g: g, width: source.width, height: source.height}
		external := externalImageInfo{header: header{SType: 1000072001}, HandleTypes: 8}
		create := imageInfo{header: header{SType: 14, Next: pointer(&external)}, Type: 1, Format: 37, Extent: [3]uint32{uint32(source.width), uint32(source.height), 1}, MipLevels: 1, ArrayLayers: 1, Samples: 1, Usage: 2}
		if err = d.result("vkCreateImage", d.device, pointer(&create), 0, pointer(&imported.handle)); err != nil {
			return err
		}
		fail := true
		defer func() {
			if fail {
				imported.destroy()
			}
		}()
		var requirements memoryRequirements
		d.invoke("vkGetImageMemoryRequirements", d.device, uintptr(imported.handle), pointer(&requirements))
		properties := win32MemoryProperties{header: header{SType: 1000073002}}
		if err = d.extensionResult("vkGetMemoryWin32HandlePropertiesKHR", d.device, 8, uintptr(handle), pointer(&properties)); err != nil {
			return err
		}
		memoryType, err := d.memoryType(requirements.TypeBits&properties.MemoryTypeBits, 1)
		if err != nil {
			return err
		}
		dedicated := dedicatedMemoryInfo{header: header{SType: 1000127001}, Image: imported.handle}
		win32 := importWin32Info{header: header{SType: 1000073000, Next: pointer(&dedicated)}, HandleType: 8, Handle: uintptr(handle)}
		allocate := allocateInfo{header: header{SType: 5, Next: pointer(&win32)}, Size: requirements.Size, Type: memoryType}
		if err = d.result("vkAllocateMemory", d.device, pointer(&allocate), 0, pointer(&imported.memory)); err != nil {
			return err
		}
		if err = d.result("vkBindImageMemory", d.device, uintptr(imported.handle), uintptr(imported.memory), 0); err != nil {
			return err
		}
		p.image = imported
		p.width, p.height = source.width, source.height
		g.sharedExtent.Store(uint64(source.width)<<32 | uint64(source.height))
		g.sharedResizes.Add(1)
		fail = false
	}
	if err := g.Begin(); err != nil {
		return err
	}
	g.transition(source, 6)
	acquire := imageBarrier{header: header{SType: 45}, DestinationAccess: 0x1000, OldLayout: p.image.layout, NewLayout: 7, SourceFamily: 0xfffffffe, DestinationFamily: d.info.QueueFamily, Image: p.image.handle, Range: imageRange{Aspect: 1, Levels: 1, Layers: 1}}
	d.invoke("vkCmdPipelineBarrier", g.command, 1, 0x1000, 0, 0, 0, 0, 0, 1, pointer(&acquire))
	region := imageToImageCopy{SourceSubresource: [4]uint32{1, 0, 0, 1}, DestinationSubresource: [4]uint32{1, 0, 0, 1}, Extent: [3]uint32{uint32(source.width), uint32(source.height), 1}}
	d.invoke("vkCmdCopyImage", g.command, uintptr(source.handle), 6, uintptr(p.image.handle), 7, 1, pointer(&region))
	release := imageBarrier{header: header{SType: 45}, SourceAccess: 0x1000, OldLayout: 7, NewLayout: 1, SourceFamily: d.info.QueueFamily, DestinationFamily: 0xfffffffe, Image: p.image.handle, Range: imageRange{Aspect: 1, Levels: 1, Layers: 1}}
	d.invoke("vkCmdPipelineBarrier", g.command, 0x1000, 0x2000, 0, 0, 0, 0, 0, 1, pointer(&release))
	acquireKey, releaseKey := uint64(0), uint64(1)
	timeout := uint32(10000)
	keyed := keyedMutexInfo{header: header{SType: 1000075000}, AcquireCount: 1, AcquireMemory: pointer(&p.image.memory), AcquireKeys: pointer(&acquireKey), Timeouts: pointer(&timeout), ReleaseCount: 1, ReleaseMemory: pointer(&p.image.memory), ReleaseKeys: pointer(&releaseKey)}
	if err := g.flush(&keyed); err != nil {
		return fmt.Errorf("Vulkan shared texture submit: %w", err)
	}
	p.image.layout = 1
	occluded, err := p.dx.Present(g.vsync)
	if err != nil {
		return err
	}
	if occluded {
		g.sharedOccludedPresents.Add(1)
	}
	g.lastPresentOccluded.Store(occluded)
	g.sharedPresents.Add(1)
	return nil
}
func (p *sharedPresenter) close() {
	if p.image != nil {
		_ = p.dx.WaitForIdle()
		p.image.destroy()
		p.image = nil
	}
	p.dx.Close()
}
