//go:build windows && amd64

package vulkan

import (
	"errors"
	"fmt"
	"image"
	"math"
	"sync/atomic"
	"unsafe"

	"github.com/hajimehoshi/ebiten/v2/internal/color"
	"github.com/hajimehoshi/ebiten/v2/internal/graphics"
	"github.com/hajimehoshi/ebiten/v2/internal/graphicsdriver"
)

// Graphics is the actual engine driver. GPU images survive command batches;
// the initial correctness path waits a reusable fence at batch boundaries.
// This synchronization is explicit and is not a low-resource acceptance claim.
type Graphics struct {
	drawCalls, submissions, uploads, readbacks, presents atomic.Uint64
	emptyBatches                                         atomic.Uint64
	sharedPresents                                       atomic.Uint64
	presentationReadbacks, readbackBytes                 atomic.Uint64
	sharedOccludedPresents, sharedResizes                atomic.Uint64
	sharedExtent                                         atomic.Uint64
	closed, resourcesReleased                            atomic.Bool
	lastPresentOccluded                                  atomic.Bool
	vertexUploads, uploadBufferAllocations               atomic.Uint64
	uploadBufferBytes                                    atomic.Uint64
	uniformBufferBytes, descriptorSetCapacity            atomic.Uint64
	descriptorSetsAllocated, descriptorPoolBuilds        atomic.Uint64
	stateCommands, stateCommandsSkipped                  atomic.Uint64
	renderPasses, renderPassReuses                       atomic.Uint64
	descriptorSetsReused                                 atomic.Uint64
	deviceInfo                                           Info
	shared                                               *sharedPresenter
	d                                                    *Device
	images                                               map[graphicsdriver.ImageID]*Image
	shaders                                              map[graphicsdriver.ShaderID]*Shader
	nextImage                                            graphicsdriver.ImageID
	nextShader                                           graphicsdriver.ShaderID
	command                                              uintptr
	fence, renderPass, sampler                           uint64
	descriptorPools                                      []descriptorArena
	descriptorCursor                                     int
	recording, transparent, vsync                        bool
	commandsRecorded                                     bool
	vertex, index                                        uploadArena
	pixelBatch                                           uploadArena
	vertexOffset, indexByteOffset                        uint64
	vertexSize, indexSize                                int
	indexCount                                           int
	releases                                             []func()
	dummy                                                *Image
	window                                               uintptr
	mainThread                                           func(func())
	presenter                                            *layeredPresenter
	uniformArena                                         uploadArena
	drawScratch                                          drawScratch
	drawState                                            drawState
	renderTarget                                         *Image
	descriptorCache                                      [64]descriptorEntry
	imageBarrierScratch                                  imageBarrier
	imageCopyScratch                                     []imageCopy
	callTiming                                           *nativeCallTiming
}

var _ graphicsdriver.Graphics = (*Graphics)(nil)

var hiddenPresentationForTesting atomic.Bool

func SetHiddenPresentationForTesting(enabled bool)       { hiddenPresentationForTesting.Store(enabled) }
func (g *Graphics) PresentsHiddenWindowForTesting() bool { return hiddenPresentationForTesting.Load() }

// Hidden diagnostic presents cannot be display-paced. Use the engine's existing
// occluded-window pacing instead of spinning extra duplicate presents.
func (g *Graphics) IsOccluded() bool {
	return g.PresentsHiddenWindowForTesting() || g.lastPresentOccluded.Load()
}

func NewGraphics() (*Graphics, error) {
	return &Graphics{images: map[graphicsdriver.ImageID]*Image{}, shaders: map[graphicsdriver.ShaderID]*Shader{}, vsync: true, callTiming: newNativeCallTiming()}, nil
}
func (g *Graphics) Initialize() (err error) {
	if g.d != nil {
		return nil
	}
	g.d, err = open(false, true)
	if err != nil {
		return err
	}
	d := g.d
	d.callTiming = g.callTiming
	g.deviceInfo = d.Info()
	alloc := commandAllocateInfo{header: header{SType: 40}, Pool: d.pool, Count: 1}
	if err = d.result("vkAllocateCommandBuffers", d.device, pointer(&alloc), pointer(&g.command)); err != nil {
		return err
	}
	fence := fenceInfo{header: header{SType: 8}}
	if err = d.result("vkCreateFence", d.device, pointer(&fence), 0, pointer(&g.fence)); err != nil {
		return err
	}
	attachment := attachmentDescription{Format: 37, Samples: 1, Load: 0, Store: 0, StencilLoad: 2, StencilStore: 1, InitialLayout: 2, FinalLayout: 2}
	ref := attachmentReference{Layout: 2}
	subpass := subpassDescription{ColorCount: 1, Colors: pointer(&ref)}
	pass := renderPassInfo{header: header{SType: 38}, AttachmentCount: 1, Attachments: pointer(&attachment), SubpassCount: 1, Subpasses: pointer(&subpass)}
	if err = d.result("vkCreateRenderPass", d.device, pointer(&pass), 0, pointer(&g.renderPass)); err != nil {
		return err
	}
	sampler := samplerInfo{header: header{SType: 31}, AddressU: 2, AddressV: 2, AddressW: 2, MaxLod: 0}
	if err = d.result("vkCreateSampler", d.device, pointer(&sampler), 0, pointer(&g.sampler)); err != nil {
		return err
	}
	if err = g.Begin(); err != nil {
		return err
	}
	var dummy graphicsdriver.Image
	dummy, err = g.NewImage(1, 1)
	if err != nil {
		return err
	}
	g.dummy = dummy.(*Image)
	if err = g.flush(); err != nil {
		return err
	}
	// Create the D3D device and composition target before animating. Only
	// the first real presentation knows the size of the shared texture.
	if g.window != 0 && g.SupportsDirectComposition() {
		return g.ensureSharedPresenter()
	}
	return nil
}
func (g *Graphics) ColorSpace() color.ColorSpace { return color.ColorSpaceSRGB }
func (g *Graphics) Begin() error {
	if g.recording {
		return nil
	}
	if g.d == nil {
		return fmt.Errorf("Vulkan driver not initialized")
	}
	begin := commandBeginInfo{header: header{SType: 42}, Flags: 1}
	if err := g.d.result("vkBeginCommandBuffer", g.command, pointer(&begin)); err != nil {
		return err
	}
	g.recording = true
	g.commandsRecorded = false
	// Bindings and dynamic state persist across render passes, transfers and
	// barriers in this primary command buffer. A new recording has no state.
	g.drawState = drawState{}
	clear(g.descriptorCache[:])
	return nil
}
func (g *Graphics) flush(keyed ...*keyedMutexInfo) error {
	if !g.recording {
		return nil
	}
	d := g.d
	g.endRenderPass()
	if err := d.result("vkEndCommandBuffer", g.command); err != nil {
		return err
	}
	if g.commandsRecorded {
		submit := submitInfo{header: header{SType: 4}, CommandCount: 1, Commands: pointer(&g.command)}
		if len(keyed) > 0 {
			submit.Next = pointer(keyed[0])
		}
		if err := d.result("vkQueueSubmit", d.queue, 1, pointer(&submit), uintptr(g.fence)); err != nil {
			return err
		}
		if err := d.result("vkWaitForFences", d.device, 1, pointer(&g.fence), 1, ^uintptr(0)); err != nil {
			d.invoke("vkDeviceWaitIdle", d.device)
			return err
		}
		if err := d.result("vkResetFences", d.device, 1, pointer(&g.fence)); err != nil {
			return err
		}
		g.submissions.Add(1)
	} else {
		// Begin/End still bracket idle UI updates, but an empty command buffer
		// has no GPU work or outstanding owner. Finish its CPU bookkeeping
		// without a queue submission or a fence wait. Existing frame pacing and
		// release callbacks remain in place.
		g.emptyBatches.Add(1)
	}
	if err := d.result("vkResetCommandBuffer", g.command, 0); err != nil {
		return err
	}
	for i := range g.descriptorPools {
		pool := &g.descriptorPools[i]
		if pool.used != 0 {
			if err := d.result("vkResetDescriptorPool", d.device, uintptr(pool.handle), 0); err != nil {
				return err
			}
			pool.used = 0
		}
	}
	g.descriptorCursor = 0
	g.recording = false
	g.commandsRecorded = false
	for n, release := range g.releases {
		release()
		// A shortened slice still keeps closures (and their image/shader owners)
		// alive through its backing array unless the completed entries are cleared.
		g.releases[n] = nil
	}
	g.releases = g.releases[:0]
	g.pixelBatch.close(d)
	g.uniformArena.offset = 0
	g.vertex.offset, g.index.offset = 0, 0
	return nil
}
func (g *Graphics) End(mode graphicsdriver.FlushMode) error {
	if mode == graphicsdriver.FlushModePresent && g.SupportsDirectComposition() {
		if g.window == 0 {
			return fmt.Errorf("Vulkan window handle not initialized")
		}
		for _, img := range g.images {
			if img.screen {
				// The shared presenter appends its copy to this recording and
				// submits with the keyed-mutex acquire/release. Waiting here
				// first would split every frame into two completed submissions.
				// Keep intermediate/readback flushes and the CPU presenter intact.
				return g.present(img)
			}
		}
	}
	if err := g.flush(); err != nil {
		return err
	}
	if mode == graphicsdriver.FlushModePresent {
		if g.window == 0 {
			return fmt.Errorf("Vulkan window handle not initialized")
		}
		for _, img := range g.images {
			if img.screen {
				return g.present(img)
			}
		}
	}
	return nil
}
func (g *Graphics) SetTransparent(v bool)     { g.transparent = v }
func (g *Graphics) SetVsyncEnabled(v bool)    { g.vsync = v }
func (g *Graphics) NeedsClearingScreen() bool { return false }
func (g *Graphics) MaxImageSize() int {
	if g.d == nil {
		return 16384
	}
	return int(g.d.info.MaxImageDimension2D)
}
func (g *Graphics) SetWindow(window uintptr)             { g.window = window }
func (g *Graphics) SetMainThreadRunner(run func(func())) { g.mainThread = run }
func (g *Graphics) SetVertices(vertices []float32, indices []uint32) error {
	if len(vertices) == 0 || len(vertices)%graphics.VertexFloatCount != 0 || len(indices) == 0 {
		return fmt.Errorf("invalid Vulkan engine vertex/index data")
	}
	for _, index := range indices {
		if int(index) >= len(vertices)/graphics.VertexFloatCount {
			return fmt.Errorf("Vulkan index out of vertex range")
		}
	}
	var err error
	g.vertexOffset, err = g.vertex.write(g, unsafe.Slice((*byte)(unsafe.Pointer(&vertices[0])), len(vertices)*4), 0x80, 16)
	if err != nil {
		return err
	}
	g.indexByteOffset, err = g.index.write(g, unsafe.Slice((*byte)(unsafe.Pointer(&indices[0])), len(indices)*4), 0x40, 16)
	if err != nil {
		return err
	}
	g.indexCount = len(indices)
	g.vertexSize, g.indexSize = len(vertices)*4, len(indices)*4
	g.vertexUploads.Add(1)
	g.uploadBufferBytes.Store(uint64(g.vertex.capacity + g.index.capacity))
	return nil
}
func (g *Graphics) NewImage(width, height int) (graphicsdriver.Image, error) {
	if width <= 0 || height <= 0 || width > g.MaxImageSize() || height > g.MaxImageSize() || uint64(width)*uint64(height) > uint64(math.MaxInt32)/4 {
		return nil, fmt.Errorf("invalid Vulkan image size %dx%d", width, height)
	}
	if err := g.Begin(); err != nil {
		return nil, err
	}
	img := &Image{g: g, width: width, height: height}
	if err := img.create(); err != nil {
		img.destroy()
		return nil, err
	}
	g.nextImage++
	img.id = g.nextImage
	g.images[img.id] = img
	return img, nil
}
func (g *Graphics) NewScreenFramebufferImage(w, h int) (graphicsdriver.Image, error) {
	img, err := g.NewImage(w, h)
	if err != nil {
		return nil, err
	}
	img.(*Image).screen = true
	return img, nil
}
func (g *Graphics) transition(img *Image, layout uint32) {
	// Read-only reuse has no new dependency. Consecutive writes to the same
	// active color attachment stay in primitive order inside its render pass.
	// Every real layout/transfer dependency ends that pass before the barrier.
	if img.layout == layout && layout == 5 {
		return
	}
	if g.renderTarget == img && img.layout == layout && layout == 2 {
		return
	}
	g.endRenderPass()
	sourceStage, sourceAccess := uint32(0x10000), uint32(0x18000)
	if img.layout == 0 {
		sourceStage, sourceAccess = 1, 0
	}
	g.imageBarrierScratch = imageBarrier{header: header{SType: 45}, SourceAccess: sourceAccess, DestinationAccess: 0x18000, OldLayout: img.layout, NewLayout: layout, SourceFamily: ^uint32(0), DestinationFamily: ^uint32(0), Image: img.handle, Range: imageRange{Aspect: 1, Levels: 1, Layers: 1}}
	g.d.invokePointer("vkCmdPipelineBarrier", 9, pointer(&g.imageBarrierScratch), g.command, uintptr(sourceStage), 0x10000, 0, 0, 0, 0, 0, 1, 0)
	// Every transfer and first attachment draw goes through a real image
	// barrier. Read-only source reuse can return above without recording.
	g.commandsRecorded = true
	img.layout = layout
}

func (g *Graphics) endRenderPass() {
	if g.renderTarget == nil {
		return
	}
	g.d.invokeValues("vkCmdEndRenderPass", g.command)
	g.renderTarget = nil
}

// Close is exposed for isolated diagnostics and orderly device teardown.
func (g *Graphics) Close() {
	_ = g.Shutdown()
}

// Shutdown is called by the engine on its render thread before HWND teardown.
func (g *Graphics) Shutdown() error {
	if g.d == nil {
		return nil
	}
	err := g.flush()
	err = errors.Join(err, g.d.result("vkDeviceWaitIdle", g.d.device))
	for _, s := range g.shaders {
		s.destroy()
	}
	for _, img := range g.images {
		img.destroy()
	}
	g.vertex.close(g.d)
	g.index.close(g.d)
	g.uniformArena.close(g.d)
	g.pixelBatch.close(g.d)
	for _, pool := range g.descriptorPools {
		g.d.invoke("vkDestroyDescriptorPool", g.d.device, uintptr(pool.handle), 0)
	}
	g.descriptorPools = nil
	for _, resource := range []struct {
		name   string
		handle uint64
	}{{"vkDestroySampler", g.sampler}, {"vkDestroyRenderPass", g.renderPass}, {"vkDestroyFence", g.fence}} {
		if resource.handle != 0 {
			g.d.invoke(resource.name, g.d.device, uintptr(resource.handle), 0)
		}
	}
	if g.shared != nil {
		g.shared.close()
		g.shared = nil
	}
	if g.presenter != nil {
		g.presenter.close()
	}
	g.d.Close()
	g.d = nil
	g.images, g.shaders, g.releases = nil, nil, nil
	g.dummy, g.presenter = nil, nil
	g.command, g.fence, g.renderPass, g.sampler = 0, 0, 0, 0
	g.vertexOffset, g.indexByteOffset, g.vertexSize, g.indexSize, g.indexCount = 0, 0, 0, 0, 0
	g.drawScratch = drawScratch{}
	g.drawState = drawState{}
	clear(g.descriptorCache[:])
	g.imageCopyScratch = nil
	g.uploadBufferBytes.Store(0)
	g.uniformBufferBytes.Store(0)
	g.descriptorSetCapacity.Store(0)
	g.resourcesReleased.Store(true)
	g.closed.Store(true)
	return err
}
func (g *Graphics) DeviceInfo() Info { return g.d.Info() }
func (g *Graphics) DebugInfo() map[string]any {
	extent := g.sharedExtent.Load()
	return map[string]any{"render_passes": g.renderPasses.Load(), "render_pass_reuses": g.renderPassReuses.Load(), "native_call_timing": g.callTiming.snapshot(), "descriptor_sets_reused": g.descriptorSetsReused.Load(), "state_commands": g.stateCommands.Load(), "state_commands_skipped": g.stateCommandsSkipped.Load(), "active": !g.closed.Load(), "closed": g.closed.Load(), "resources_released": g.resourcesReleased.Load(), "device": g.deviceInfo, "draw_calls": g.drawCalls.Load(), "empty_batches_skipped": g.emptyBatches.Load(), "submitted_batches": g.submissions.Load(), "image_uploads": g.uploads.Load(), "image_readbacks": g.readbacks.Load(), "image_readback_bytes": g.readbackBytes.Load(), "presentation_readbacks": g.presentationReadbacks.Load(), "layered_presents": g.presents.Load(), "gpu_shared_presents": g.sharedPresents.Load(), "shared_occluded_presents": g.sharedOccludedPresents.Load(), "shared_texture_rebuilds": g.sharedResizes.Load(), "shared_width": extent >> 32, "shared_height": extent & 0xffffffff, "hidden_present_test_enabled": g.PresentsHiddenWindowForTesting(), "vertex_uploads": g.vertexUploads.Load(), "upload_buffer_allocations": g.uploadBufferAllocations.Load(), "upload_buffer_bytes": g.uploadBufferBytes.Load(), "uniform_buffer_bytes": g.uniformBufferBytes.Load(), "descriptor_set_capacity": g.descriptorSetCapacity.Load(), "descriptor_sets_allocated": g.descriptorSetsAllocated.Load(), "descriptor_pool_builds": g.descriptorPoolBuilds.Load(), "renderer": "native Vulkan/SPIR-V", "presenter": "Vulkan shared GPU texture + keyed mutex + premultiplied DirectComposition; resource acceptance pending", "opengl_fallback": false}
}

type samplerInfo struct {
	header
	Flags, Mag, Min, Mipmap, AddressU, AddressV, AddressW uint32
	LodBias                                               float32
	Anisotropy                                            uint32
	MaxAnisotropy                                         float32
	CompareEnable, CompareOp                              uint32
	MinLod, MaxLod                                        float32
	Border, Unnormalized                                  uint32
}
type Image struct {
	g                                 *Graphics
	id                                graphicsdriver.ImageID
	width, height                     int
	handle, memory, view, framebuffer uint64
	layout                            uint32
	screen                            bool
}

func (i *Image) ID() graphicsdriver.ImageID { return i.id }
func (i *Image) create() error {
	d := i.g.d
	info := imageInfo{header: header{SType: 14}, Type: 1, Format: 37, Extent: [3]uint32{uint32(i.width), uint32(i.height), 1}, MipLevels: 1, ArrayLayers: 1, Samples: 1, Usage: 0x17}
	if err := d.result("vkCreateImage", d.device, pointer(&info), 0, pointer(&i.handle)); err != nil {
		return err
	}
	var requirements memoryRequirements
	d.invoke("vkGetImageMemoryRequirements", d.device, uintptr(i.handle), pointer(&requirements))
	var err error
	i.memory, err = d.allocate(requirements, 1)
	if err != nil {
		return err
	}
	if err = d.result("vkBindImageMemory", d.device, uintptr(i.handle), uintptr(i.memory), 0); err != nil {
		return err
	}
	view := imageViewInfo{header: header{SType: 15}, Image: i.handle, Type: 1, Format: 37, Range: imageRange{Aspect: 1, Levels: 1, Layers: 1}}
	if err = d.result("vkCreateImageView", d.device, pointer(&view), 0, pointer(&i.view)); err != nil {
		return err
	}
	framebuffer := framebufferInfo{header: header{SType: 37}, RenderPass: i.g.renderPass, AttachmentCount: 1, Attachments: pointer(&i.view), Width: uint32(i.width), Height: uint32(i.height), Layers: 1}
	if err = d.result("vkCreateFramebuffer", d.device, pointer(&framebuffer), 0, pointer(&i.framebuffer)); err != nil {
		return err
	}
	i.g.transition(i, 7)
	zero := [4]float32{}
	r := imageRange{Aspect: 1, Levels: 1, Layers: 1}
	d.invoke("vkCmdClearColorImage", i.g.command, uintptr(i.handle), 7, pointer(&zero[0]), 1, pointer(&r))
	return nil
}
func (i *Image) destroy() {
	d := i.g.d
	for _, r := range []struct {
		name   string
		handle *uint64
	}{{"vkDestroyFramebuffer", &i.framebuffer}, {"vkDestroyImageView", &i.view}, {"vkDestroyImage", &i.handle}, {"vkFreeMemory", &i.memory}} {
		if *r.handle != 0 {
			d.invoke(r.name, d.device, uintptr(*r.handle), 0)
			*r.handle = 0
		}
	}
}
func (i *Image) Dispose() {
	delete(i.g.images, i.id)
	if i.g.recording {
		i.g.releases = append(i.g.releases, i.destroy)
	} else {
		i.destroy()
	}
}
func (i *Image) validatePixels(args []graphicsdriver.PixelsArgs) error {
	for _, arg := range args {
		if arg.Region.Empty() || !arg.Region.In(image.Rect(0, 0, i.width, i.height)) || len(arg.Pixels) != arg.Region.Dx()*arg.Region.Dy()*4 {
			return fmt.Errorf("invalid Vulkan pixel transfer rectangle/byte length")
		}
	}
	return nil
}
func (i *Image) WritePixels(args []graphicsdriver.PixelsArgs) error {
	if err := i.validatePixels(args); err != nil {
		return err
	}
	if len(args) == 0 {
		return nil
	}
	g := i.g
	if err := g.Begin(); err != nil {
		return err
	}
	g.transition(i, 7)
	total := 0
	for _, arg := range args {
		total += len(arg.Pixels)
	}
	buffer, data, base, err := g.pixelTransfer(total)
	if err != nil {
		return err
	}
	regions := g.imageCopyScratch[:0]
	offset := 0
	for _, arg := range args {
		regions = append(regions, imageCopy{Offset: uint64(base + offset), Subresource: [4]uint32{1, 0, 0, 1}, ImageOffset: [3]int32{int32(arg.Region.Min.X), int32(arg.Region.Min.Y), 0}, Extent: [3]uint32{uint32(arg.Region.Dx()), uint32(arg.Region.Dy()), 1}})
		offset += copy(data[offset:], arg.Pixels)
	}
	if buffer.Handle != g.pixelBatch.buffer.Handle {
		g.d.invoke("vkUnmapMemory", g.d.device, uintptr(buffer.Memory))
		g.releases = append(g.releases, func() { buffer.close(g.d) })
	}
	g.imageCopyScratch = regions
	g.uploads.Add(1)
	g.d.invoke("vkCmdCopyBufferToImage", g.command, uintptr(buffer.Handle), uintptr(i.handle), 7, len(regions), pointer(&regions[0]))
	return nil
}
func (i *Image) ReadPixels(args []graphicsdriver.PixelsArgs) error {
	if err := i.validatePixels(args); err != nil {
		return err
	}
	if len(args) == 0 {
		return nil
	}
	g := i.g
	if err := g.Begin(); err != nil {
		return err
	}
	g.transition(i, 6)
	total := 0
	regions := g.imageCopyScratch[:0]
	for _, arg := range args {
		regions = append(regions, imageCopy{Offset: uint64(total), Subresource: [4]uint32{1, 0, 0, 1}, ImageOffset: [3]int32{int32(arg.Region.Min.X), int32(arg.Region.Min.Y), 0}, Extent: [3]uint32{uint32(arg.Region.Dx()), uint32(arg.Region.Dy()), 1}})
		total += len(arg.Pixels)
	}
	g.imageCopyScratch = regions
	buffer, mapped, err := g.d.newMappedHostBuffer(total, 2)
	if err != nil {
		return err
	}
	defer buffer.close(g.d)
	defer g.d.invoke("vkUnmapMemory", g.d.device, uintptr(buffer.Memory))
	g.readbacks.Add(1)
	g.readbackBytes.Add(uint64(total))
	g.d.invoke("vkCmdCopyImageToBuffer", g.command, uintptr(i.handle), 6, uintptr(buffer.Handle), len(regions), pointer(&regions[0]))
	host := bufferBarrier{header: header{SType: 44}, SourceAccess: 0x1000, DestinationAccess: 0x2000, SourceFamily: ^uint32(0), DestinationFamily: ^uint32(0), Buffer: buffer.Handle, Size: uint64(total)}
	g.d.invoke("vkCmdPipelineBarrier", g.command, 0x1000, 0x4000, 0, 0, 0, 1, pointer(&host), 0, 0)
	if err = g.flush(); err != nil {
		return err
	}
	data := unsafe.Slice((*byte)(mapped), total)
	offset := 0
	for _, arg := range args {
		copy(arg.Pixels, data[offset:offset+len(arg.Pixels)])
		offset += len(arg.Pixels)
	}
	return g.Begin()
}
