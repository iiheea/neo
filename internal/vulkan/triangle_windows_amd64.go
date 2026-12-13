//go:build windows && amd64

package vulkan

import (
	"fmt"
	"unsafe"
)

type shaderModuleInfo struct {
	header
	Flags    uint32
	CodeSize uintptr
	Code     unsafe.Pointer
}
type shaderStageInfo struct {
	header
	Flags, Stage         uint32
	Module               uint64
	Name, Specialization unsafe.Pointer
}
type vertexInputInfo struct {
	header
	Flags, BindingCount uint32
	Bindings            unsafe.Pointer
	AttributeCount      uint32
	Attributes          unsafe.Pointer
}
type assemblyInfo struct {
	header
	Flags, Topology, Restart uint32
}
type viewport struct{ X, Y, Width, Height, MinDepth, MaxDepth float32 }
type rect2D struct {
	Offset [2]int32
	Extent [2]uint32
}
type viewportInfo struct {
	header
	Flags, Count uint32
	Viewports    unsafe.Pointer
	ScissorCount uint32
	Scissors     unsafe.Pointer
}
type rasterInfo struct {
	header
	Flags, DepthClamp, Discard, PolygonMode, CullMode, FrontFace, DepthBias uint32
	DepthBiasConstant, DepthBiasClamp, DepthBiasSlope, LineWidth            float32
}
type multisampleInfo struct {
	header
	Flags, Samples, SampleShading uint32
	MinSampleShading              float32
	SampleMask                    unsafe.Pointer
	AlphaCoverage, AlphaOne       uint32
}
type blendAttachment struct{ Enabled, SourceColor, DestinationColor, ColorOp, SourceAlpha, DestinationAlpha, AlphaOp, WriteMask uint32 }
type blendInfo struct {
	header
	Flags, LogicEnabled, LogicOp, Count uint32
	Attachments                         unsafe.Pointer
	Constants                           [4]float32
}
type pipelineLayoutInfo struct {
	header
	Flags, SetCount   uint32
	Sets              unsafe.Pointer
	PushConstantCount uint32
	PushConstants     unsafe.Pointer
}
type graphicsPipelineInfo struct {
	header
	Flags, StageCount                                                                                 uint32
	Stages, VertexInput, Assembly, Tessellation, Viewport, Raster, Multisample, Depth, Blend, Dynamic unsafe.Pointer
	Layout, RenderPass                                                                                uint64
	Subpass                                                                                           uint32
	BasePipeline                                                                                      uint64
	BaseIndex                                                                                         int32
}
type attachmentDescription struct{ Flags, Format, Samples, Load, Store, StencilLoad, StencilStore, InitialLayout, FinalLayout uint32 }
type attachmentReference struct{ Attachment, Layout uint32 }
type subpassDescription struct {
	Flags, BindPoint, InputCount uint32
	Inputs                       unsafe.Pointer
	ColorCount                   uint32
	Colors, Resolve, Depth       unsafe.Pointer
	PreserveCount                uint32
	Preserve                     unsafe.Pointer
}
type renderPassInfo struct {
	header
	Flags, AttachmentCount uint32
	Attachments            unsafe.Pointer
	SubpassCount           uint32
	Subpasses              unsafe.Pointer
	DependencyCount        uint32
	Dependencies           unsafe.Pointer
}
type imageViewInfo struct {
	header
	Flags        uint32
	Image        uint64
	Type, Format uint32
	Components   [4]uint32
	Range        imageRange
}
type framebufferInfo struct {
	header
	Flags                 uint32
	RenderPass            uint64
	AttachmentCount       uint32
	Attachments           unsafe.Pointer
	Width, Height, Layers uint32
}
type renderPassBegin struct {
	header
	RenderPass, Framebuffer uint64
	Area                    rect2D
	ClearCount              uint32
	ClearValues             unsafe.Pointer
}

type trianglePass struct {
	device                                                      *Device
	view, pass, framebuffer, layout, pipeline, vertex, fragment uint64
	descriptorLayout, descriptorPool, descriptorSet             uint64
	vertexBuffer, uniformBuffer                                 hostBuffer
	vertexCount                                                 uint32
}

func (d *Device) newTrianglePass(image uint64, width, height int, vertex, fragment []byte, draw *DrawData) (_ *trianglePass, err error) {
	if len(vertex) < 20 || len(vertex)%4 != 0 || len(fragment) < 20 || len(fragment)%4 != 0 {
		return nil, fmt.Errorf("invalid SPIR-V program size")
	}
	t := &trianglePass{device: d}
	defer func() {
		if err != nil {
			t.close()
		}
	}()
	for _, stage := range []struct {
		Code   []byte
		Handle *uint64
	}{{vertex, &t.vertex}, {fragment, &t.fragment}} {
		create := shaderModuleInfo{header: header{SType: 16}, CodeSize: uintptr(len(stage.Code)), Code: pointer(&stage.Code[0])}
		if err = d.result("vkCreateShaderModule", d.device, pointer(&create), 0, pointer(stage.Handle)); err != nil {
			return nil, err
		}
	}
	if draw != nil {
		if err = t.prepareDraw(draw); err != nil {
			return nil, err
		}
	}
	view := imageViewInfo{header: header{SType: 15}, Image: image, Type: 1, Format: 37, Range: imageRange{Aspect: 1, Levels: 1, Layers: 1}}
	if err = d.result("vkCreateImageView", d.device, pointer(&view), 0, pointer(&t.view)); err != nil {
		return nil, err
	}
	attachment := attachmentDescription{Format: 37, Samples: 1, Load: 1, Store: 0, StencilLoad: 2, StencilStore: 1, InitialLayout: 2, FinalLayout: 2}
	ref := attachmentReference{Layout: 2}
	subpass := subpassDescription{ColorCount: 1, Colors: pointer(&ref)}
	pass := renderPassInfo{header: header{SType: 38}, AttachmentCount: 1, Attachments: pointer(&attachment), SubpassCount: 1, Subpasses: pointer(&subpass)}
	if err = d.result("vkCreateRenderPass", d.device, pointer(&pass), 0, pointer(&t.pass)); err != nil {
		return nil, err
	}
	fb := framebufferInfo{header: header{SType: 37}, RenderPass: t.pass, AttachmentCount: 1, Attachments: pointer(&t.view), Width: uint32(width), Height: uint32(height), Layers: 1}
	if err = d.result("vkCreateFramebuffer", d.device, pointer(&fb), 0, pointer(&t.framebuffer)); err != nil {
		return nil, err
	}
	layout := pipelineLayoutInfo{header: header{SType: 30}}
	if draw != nil {
		layout.SetCount = 1
		layout.Sets = pointer(&t.descriptorLayout)
	}
	if err = d.result("vkCreatePipelineLayout", d.device, pointer(&layout), 0, pointer(&t.layout)); err != nil {
		return nil, err
	}
	name := []byte("main\x00")
	stages := [2]shaderStageInfo{{header: header{SType: 18}, Stage: 1, Module: t.vertex, Name: pointer(&name[0])}, {header: header{SType: 18}, Stage: 16, Module: t.fragment, Name: pointer(&name[0])}}
	vi := vertexInputInfo{header: header{SType: 19}}
	binding := vertexBinding{Stride: 48}
	attributes := [4]vertexAttribute{{Location: 0, Format: 103, Offset: 0}, {Location: 1, Format: 103, Offset: 8}, {Location: 2, Format: 109, Offset: 16}, {Location: 3, Format: 109, Offset: 32}}
	if draw != nil {
		vi.BindingCount = 1
		vi.Bindings = pointer(&binding)
		vi.AttributeCount = 4
		vi.Attributes = pointer(&attributes[0])
	}
	ia := assemblyInfo{header: header{SType: 20}, Topology: 3}
	vp := viewport{Width: float32(width), Height: float32(height), MaxDepth: 1}
	scissor := rect2D{Extent: [2]uint32{uint32(width), uint32(height)}}
	vs := viewportInfo{header: header{SType: 22}, Count: 1, Viewports: pointer(&vp), ScissorCount: 1, Scissors: pointer(&scissor)}
	rs := rasterInfo{header: header{SType: 23}, LineWidth: 1}
	ms := multisampleInfo{header: header{SType: 24}, Samples: 1}
	ba := blendAttachment{WriteMask: 15}
	bs := blendInfo{header: header{SType: 26}, Count: 1, Attachments: pointer(&ba)}
	pipeline := graphicsPipelineInfo{header: header{SType: 28}, StageCount: 2, Stages: pointer(&stages[0]), VertexInput: pointer(&vi), Assembly: pointer(&ia), Viewport: pointer(&vs), Raster: pointer(&rs), Multisample: pointer(&ms), Blend: pointer(&bs), Layout: t.layout, RenderPass: t.pass, BaseIndex: -1}
	if err = d.result("vkCreateGraphicsPipelines", d.device, 0, 1, pointer(&pipeline), 0, pointer(&t.pipeline)); err != nil {
		return nil, err
	}
	return t, nil
}
func (t *trianglePass) close() {
	if t == nil {
		return
	}
	d := t.device
	for _, resource := range []struct {
		Destroy string
		Handle  *uint64
	}{{"vkDestroyPipeline", &t.pipeline}, {"vkDestroyPipelineLayout", &t.layout}, {"vkDestroyFramebuffer", &t.framebuffer}, {"vkDestroyRenderPass", &t.pass}, {"vkDestroyImageView", &t.view}, {"vkDestroyShaderModule", &t.vertex}, {"vkDestroyShaderModule", &t.fragment}} {
		if *resource.Handle != 0 {
			d.invoke(resource.Destroy, d.device, uintptr(*resource.Handle), 0)
			*resource.Handle = 0
		}
	}
	t.closeDraw()
}
func (t *trianglePass) draw(command uintptr, width, height int, clear [4]float32) {
	begin := renderPassBegin{header: header{SType: 43}, RenderPass: t.pass, Framebuffer: t.framebuffer, Area: rect2D{Extent: [2]uint32{uint32(width), uint32(height)}}, ClearCount: 1, ClearValues: pointer(&clear[0])}
	d := t.device
	d.invoke("vkCmdBeginRenderPass", command, pointer(&begin), 0)
	d.invoke("vkCmdBindPipeline", command, 0, uintptr(t.pipeline))
	if t.vertexBuffer.Handle != 0 {
		offset := uint64(0)
		d.invoke("vkCmdBindVertexBuffers", command, 0, 1, pointer(&t.vertexBuffer.Handle), pointer(&offset))
		d.invoke("vkCmdBindDescriptorSets", command, 0, uintptr(t.layout), 0, 1, pointer(&t.descriptorSet), 0, 0)
		d.invoke("vkCmdDraw", command, t.vertexCount, 1, 0, 0)
	} else {
		d.invoke("vkCmdDraw", command, 3, 1, 0, 0)
	}
	d.invoke("vkCmdEndRenderPass", command)
}

// TriangleRGBA executes real Vulkan vertex/fragment SPIR-V and reads back the
// offscreen color attachment. The supplied shader code is not CPU-emulated.
func (d *Device) TriangleRGBA(width, height int, clear [4]float32, vertex, fragment []byte) ([]byte, error) {
	return d.renderRGBA(width, height, clear, vertex, fragment, nil)
}
