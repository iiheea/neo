//go:build windows && amd64

package vulkan

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"image"
	"io/fs"
	"path"
	"sync"
	"unsafe"

	"github.com/hajimehoshi/ebiten/v2/internal/graphics"
	"github.com/hajimehoshi/ebiten/v2/internal/graphicsdriver"
	"github.com/hajimehoshi/ebiten/v2/internal/shaderir"
	"github.com/hajimehoshi/ebiten/v2/internal/shaderir/spirv"
)

var shaderAssets struct {
	sync.RWMutex
	files fs.FS
	rows  map[string]shaderAsset
}

type shaderAsset struct {
	Shader       string `json:"shader"`
	KageHash     string `json:"kage_sha256"`
	SourceID     string `json:"source_id"`
	VertexHash   string `json:"vert_spirv_sha256"`
	FragmentHash string `json:"frag_spirv_sha256"`
}

// ValidateShaderSource checks the exact source identity before a Rain game is
// constructed. It requires no device or window, and never selects a fallback.
func ValidateShaderSource(source []byte) error {
	digest := fmt.Sprintf("%x", sha256.Sum256(source))
	shaderAssets.RLock()
	defer shaderAssets.RUnlock()
	for _, row := range shaderAssets.rows {
		if row.KageHash == digest {
			return nil
		}
	}
	return fmt.Errorf("Vulkan SPIR-V pack missing Kage SHA256 %s", digest)
}

// RegisterShaderPack installs an ahead-of-time SPIR-V pack. Missing shaders are
// errors; Vulkan never falls back to OpenGL or invokes a runtime compiler.
func RegisterShaderPack(files fs.FS) error {
	data, err := fs.ReadFile(files, "kage-spirv.json")
	if err != nil {
		return err
	}
	var manifest struct {
		Shaders []shaderAsset `json:"shaders"`
	}
	if err = json.Unmarshal(data, &manifest); err != nil {
		return err
	}
	rows := map[string]shaderAsset{}
	for _, row := range manifest.Shaders {
		if row.SourceID == "" {
			return fmt.Errorf("Vulkan shader asset lacks source identity: %s", row.Shader)
		}
		rows[row.SourceID] = row
	}
	shaderAssets.Lock()
	defer shaderAssets.Unlock()
	shaderAssets.files = files
	shaderAssets.rows = rows
	return nil
}

type Shader struct {
	g                                          *Graphics
	id                                         graphicsdriver.ShaderID
	types                                      []shaderir.Type
	vertex, fragment, descriptorLayout, layout uint64
	pipelines                                  map[graphicsdriver.Blend]uint64
	uniformScratch                             []byte
}

func (s *Shader) ID() graphicsdriver.ShaderID { return s.id }
func (s *Shader) Dispose() {
	delete(s.g.shaders, s.id)
	if s.g.recording {
		s.g.releases = append(s.g.releases, s.destroy)
	} else {
		s.destroy()
	}
}
func (s *Shader) destroy() {
	d := s.g.d
	for _, pipeline := range s.pipelines {
		d.invoke("vkDestroyPipeline", d.device, uintptr(pipeline), 0)
	}
	s.pipelines = nil
	for _, r := range []struct {
		name   string
		handle *uint64
	}{{"vkDestroyPipelineLayout", &s.layout}, {"vkDestroyDescriptorSetLayout", &s.descriptorLayout}, {"vkDestroyShaderModule", &s.vertex}, {"vkDestroyShaderModule", &s.fragment}} {
		if *r.handle != 0 {
			d.invoke(r.name, d.device, uintptr(*r.handle), 0)
			*r.handle = 0
		}
	}
}

// No compiler graph is needed: the pack owns exact SPIR-V, and uniforms retain
// their original type/order metadata across device resource recreation.
func (g *Graphics) SupportsShaderUniformReflection() bool { return true }

func (g *Graphics) NewShader(p *shaderir.Program) (_ graphicsdriver.Shader, err error) {
	id := shaderir.CalcSourceID(p.FragmentSource).String()
	shaderAssets.RLock()
	files, row := shaderAssets.files, shaderAssets.rows[id]
	shaderAssets.RUnlock()
	if row.SourceID == "" {
		return nil, fmt.Errorf("Vulkan SPIR-V pack missing Kage %s (source %q)", id, string(p.FragmentSource)[:min(100, len(p.FragmentSource))])
	}
	s := &Shader{g: g, types: p.Uniforms, pipelines: map[graphicsdriver.Blend]uint64{}}
	defer func() {
		if err != nil {
			s.destroy()
		}
	}()
	for _, stage := range []struct {
		suffix, hash string
		handle       *uint64
	}{{"vert", row.VertexHash, &s.vertex}, {"frag", row.FragmentHash, &s.fragment}} {
		stem := row.Shader[:len(row.Shader)-len(path.Ext(row.Shader))]
		data, readErr := fs.ReadFile(files, stem+"."+stage.suffix+".spv")
		if readErr != nil {
			return nil, readErr
		}
		if fmt.Sprintf("%x", sha256.Sum256(data)) != stage.hash {
			return nil, fmt.Errorf("Vulkan shader binary hash mismatch: %s", row.Shader)
		}
		info := shaderModuleInfo{header: header{SType: 16}, CodeSize: uintptr(len(data)), Code: pointer(&data[0])}
		if err = g.d.result("vkCreateShaderModule", g.d.device, pointer(&info), 0, pointer(stage.handle)); err != nil {
			return nil, err
		}
	}
	bindings := [5]descriptorBinding{{Binding: 0, Type: 8, Count: 1, Stages: 17}, {Binding: 1, Type: 1, Count: 1, Stages: 16}, {Binding: 2, Type: 1, Count: 1, Stages: 16}, {Binding: 3, Type: 1, Count: 1, Stages: 16}, {Binding: 4, Type: 1, Count: 1, Stages: 16}}
	descriptor := descriptorLayoutInfo{header: header{SType: 32}, Count: 5, Bindings: pointer(&bindings[0])}
	if err = g.d.result("vkCreateDescriptorSetLayout", g.d.device, pointer(&descriptor), 0, pointer(&s.descriptorLayout)); err != nil {
		return nil, err
	}
	layout := pipelineLayoutInfo{header: header{SType: 30}, SetCount: 1, Sets: pointer(&s.descriptorLayout)}
	if err = g.d.result("vkCreatePipelineLayout", g.d.device, pointer(&layout), 0, pointer(&s.layout)); err != nil {
		return nil, err
	}
	g.nextShader++
	s.id = g.nextShader
	g.shaders[s.id] = s
	return s, nil
}
func vkBlendFactor(f graphicsdriver.BlendFactor) uint32 {
	return [...]uint32{0, 1, 2, 3, 6, 7, 4, 5, 8, 9, 14}[f]
}
func (s *Shader) pipeline(blend graphicsdriver.Blend) (uint64, error) {
	if p := s.pipelines[blend]; p != 0 {
		return p, nil
	}
	name := []byte("main\x00")
	stages := [2]shaderStageInfo{{header: header{SType: 18}, Stage: 1, Module: s.vertex, Name: pointer(&name[0])}, {header: header{SType: 18}, Stage: 16, Module: s.fragment, Name: pointer(&name[0])}}
	binding := vertexBinding{Stride: 48}
	attributes := [4]vertexAttribute{{Location: 0, Format: 103, Offset: 0}, {Location: 1, Format: 103, Offset: 8}, {Location: 2, Format: 109, Offset: 16}, {Location: 3, Format: 109, Offset: 32}}
	vi := vertexInputInfo{header: header{SType: 19}, BindingCount: 1, Bindings: pointer(&binding), AttributeCount: 4, Attributes: pointer(&attributes[0])}
	ia := assemblyInfo{header: header{SType: 20}, Topology: 3}
	vs := viewportInfo{header: header{SType: 22}, Count: 1, ScissorCount: 1}
	rs := rasterInfo{header: header{SType: 23}, LineWidth: 1}
	ms := multisampleInfo{header: header{SType: 24}, Samples: 1}
	ba := blendAttachment{Enabled: 1, SourceColor: vkBlendFactor(blend.BlendFactorSourceRGB), DestinationColor: vkBlendFactor(blend.BlendFactorDestinationRGB), ColorOp: uint32(blend.BlendOperationRGB), SourceAlpha: vkBlendFactor(blend.BlendFactorSourceAlpha), DestinationAlpha: vkBlendFactor(blend.BlendFactorDestinationAlpha), AlphaOp: uint32(blend.BlendOperationAlpha), WriteMask: 15}
	bs := blendInfo{header: header{SType: 26}, Count: 1, Attachments: pointer(&ba)}
	states := [2]uint32{0, 1}
	dynamic := dynamicInfo{header: header{SType: 27}, Count: 2, States: pointer(&states[0])}
	info := graphicsPipelineInfo{header: header{SType: 28}, StageCount: 2, Stages: pointer(&stages[0]), VertexInput: pointer(&vi), Assembly: pointer(&ia), Viewport: pointer(&vs), Raster: pointer(&rs), Multisample: pointer(&ms), Blend: pointer(&bs), Dynamic: pointer(&dynamic), Layout: s.layout, RenderPass: s.g.renderPass, BaseIndex: -1}
	var pipeline uint64
	if err := s.g.d.result("vkCreateGraphicsPipelines", s.g.d.device, 0, 1, pointer(&info), 0, pointer(&pipeline)); err != nil {
		return 0, err
	}
	s.pipelines[blend] = pipeline
	return pipeline, nil
}

type dynamicInfo struct {
	header
	Flags, Count uint32
	States       unsafe.Pointer
}
type descriptorImageInfo struct {
	Sampler, View uint64
	Layout        uint32
}

// Native calls consume these descriptors synchronously. The render thread can
// reuse their Go storage after each call; GPU buffer/image owners outlive the
// recorded command batch independently of these temporary descriptors.
type drawScratch struct {
	buffer        descriptorBufferInfo
	set           uint64
	alloc         descriptorAllocateInfo
	images        [4]descriptorImageInfo
	writes        [5]descriptorWrite
	begin         renderPassBegin
	vertexOffset  uint64
	dynamicOffset uint32
	viewport      viewport
	scissor       rect2D
}

// This contains values, never owners or pointers. Nothing else records graphics
// bindings on Graphics.command, and every pipeline uses dynamic viewport and
// scissor. Render-pass boundaries do not reset these command-buffer states.
type drawState struct {
	pipeline, vertex, vertexOffset, index, indexOffset uint64
	viewport                                           viewport
	scissor                                            rect2D
	viewportValid, scissorValid                        bool
}

// Descriptors are immutable after recording any consumer. This direct-mapped
// table only retains numeric handles for the current command recording. A
// collision allocates a new set rather than changing a set already in use.
type descriptorKey struct {
	layout, buffer, offset, size uint64
	views                        [4]uint64
}

type descriptorEntry struct {
	key descriptorKey
	set uint64
}

func (k descriptorKey) slot() uint64 {
	h := k.layout
	for _, v := range [...]uint64{k.buffer, k.offset, k.size, k.views[0], k.views[1], k.views[2], k.views[3]} {
		h ^= v + 0x9e3779b97f4a7c15 + (h << 6) + (h >> 2)
	}
	return (h ^ (h >> 32)) & 63
}

type descriptorArena struct {
	handle         uint64
	capacity, used uint32
}

func (g *Graphics) allocateDescriptor(layout *uint64, out *uint64) error {
	for g.descriptorCursor < len(g.descriptorPools) && g.descriptorPools[g.descriptorCursor].used == g.descriptorPools[g.descriptorCursor].capacity {
		g.descriptorCursor++
	}
	if g.descriptorCursor == len(g.descriptorPools) {
		capacity := uint32(256)
		if g.descriptorCursor > 0 {
			capacity = min(4096, g.descriptorPools[g.descriptorCursor-1].capacity*2)
		}
		sizes := [2]descriptorPoolSize{{Type: 8, Count: capacity}, {Type: 1, Count: capacity * 4}}
		info := descriptorPoolInfo{header: header{SType: 33}, MaxSets: capacity, Count: 2, Sizes: pointer(&sizes[0])}
		var pool descriptorArena
		if err := g.d.result("vkCreateDescriptorPool", g.d.device, pointer(&info), 0, pointer(&pool.handle)); err != nil {
			return err
		}
		pool.capacity = capacity
		g.descriptorPools = append(g.descriptorPools, pool)
		g.descriptorSetCapacity.Add(uint64(capacity))
		g.descriptorPoolBuilds.Add(1)
	}
	pool := &g.descriptorPools[g.descriptorCursor]
	tmp := &g.drawScratch
	tmp.alloc = descriptorAllocateInfo{header: header{SType: 34}, Pool: pool.handle, Count: 1, Layouts: pointer(layout)}
	if err := g.d.result("vkAllocateDescriptorSets", g.d.device, pointer(&tmp.alloc), pointer(out)); err != nil {
		return err
	}
	pool.used++
	g.descriptorSetsAllocated.Add(1)
	return nil
}

func (g *Graphics) uniformBuffer(data []byte) (descriptorBufferInfo, error) {
	// Fixed 256-byte alignment is conservative on Windows desktop Vulkan; check
	// the actual device requirement before using this arena on other devices.
	const alignment = 256
	offset, err := g.uniformArena.write(g, data, 0x10, alignment)
	if err != nil {
		return descriptorBufferInfo{}, err
	}
	g.uniformBufferBytes.Store(uint64(g.uniformArena.capacity))
	return descriptorBufferInfo{Buffer: g.uniformArena.buffer.Handle, Offset: offset, Range: uint64(len(data))}, nil
}
func (g *Graphics) DrawTriangles(dstID graphicsdriver.ImageID, srcIDs [graphics.ShaderSrcImageCount]graphicsdriver.ImageID, shaderID graphicsdriver.ShaderID, regions []graphicsdriver.DstRegion, indexOffset int, blend graphicsdriver.Blend, uniforms []uint32) error {
	dst, s := g.images[dstID], g.shaders[shaderID]
	if dst == nil || s == nil {
		return fmt.Errorf("Vulkan draw references missing image/shader")
	}
	if err := g.Begin(); err != nil {
		return err
	}
	pipeline, err := s.pipeline(blend)
	if err != nil {
		return err
	}
	var srcs [4]*Image
	for n, id := range srcIDs {
		src := g.images[id]
		if src == nil {
			src = g.dummy
		}
		if src == dst {
			return fmt.Errorf("Vulkan draw cannot sample its own attachment")
		}
		srcs[n] = src
		g.transition(src, 5)
	}
	g.transition(dst, 2)
	s.uniformScratch, err = spirv.PackUniforms(s.uniformScratch, s.types, uniforms)
	if err != nil {
		return err
	}
	tmp := &g.drawScratch
	tmp.buffer, err = g.uniformBuffer(s.uniformScratch)
	if err != nil {
		return err
	}
	// Preserve every upload and use its original offset at bind time. Vulkan
	// takes uint32 dynamic offsets. Very large arenas retain their full uint64
	// base offset in the immutable descriptor and bind a zero dynamic offset.
	offset := tmp.buffer.Offset
	tmp.dynamicOffset = uint32(offset)
	tmp.buffer.Offset = 0
	if offset > uint64(^uint32(0)) {
		tmp.buffer.Offset, tmp.dynamicOffset = offset, 0
	}
	key := descriptorKey{layout: s.descriptorLayout, buffer: tmp.buffer.Buffer, offset: tmp.buffer.Offset, size: tmp.buffer.Range}
	for n, src := range srcs {
		key.views[n] = src.view
	}
	entry := &g.descriptorCache[key.slot()]
	if entry.set != 0 && entry.key == key {
		tmp.set = entry.set
		g.descriptorSetsReused.Add(1)
	} else {
		if err = g.allocateDescriptor(&s.descriptorLayout, &tmp.set); err != nil {
			return err
		}
		tmp.writes[0] = descriptorWrite{header: header{SType: 35}, Set: tmp.set, Count: 1, Type: 8, Buffers: pointer(&tmp.buffer)}
		for n, src := range srcs {
			tmp.images[n] = descriptorImageInfo{Sampler: g.sampler, View: src.view, Layout: 5}
			tmp.writes[n+1] = descriptorWrite{header: header{SType: 35}, Set: tmp.set, Binding: uint32(n + 1), Count: 1, Type: 1, Images: pointer(&tmp.images[n])}
		}
		g.d.invokePointer("vkUpdateDescriptorSets", 2, pointer(&tmp.writes[0]), g.d.device, 5, 0, 0, 0)
		*entry = descriptorEntry{key: key, set: tmp.set}
	}
	d := g.d
	state := &g.drawState
	issued, skipped := uint64(0), uint64(0)
	g.commandsRecorded = true
	if g.renderTarget != dst {
		tmp.begin = renderPassBegin{header: header{SType: 43}, RenderPass: g.renderPass, Framebuffer: dst.framebuffer, Area: rect2D{Extent: [2]uint32{uint32(dst.width), uint32(dst.height)}}}
		d.invokePointer("vkCmdBeginRenderPass", 1, pointer(&tmp.begin), g.command, 0, 0)
		g.renderTarget = dst
		g.renderPasses.Add(1)
	} else {
		g.renderPassReuses.Add(1)
	}
	if state.pipeline != pipeline {
		d.invokeValues("vkCmdBindPipeline", g.command, 0, uintptr(pipeline))
		state.pipeline = pipeline
		issued++
	} else {
		skipped++
	}
	// ReadPixels may have completed a fence without a new SetVertices. If this
	// batch reuses those existing vertices, reserve their live ranges again so
	// a later SetVertices cannot overwrite a draw recorded in this batch.
	g.vertex.offset = max(g.vertex.offset, int(g.vertexOffset)+g.vertexSize)
	g.index.offset = max(g.index.offset, int(g.indexByteOffset)+g.indexSize)
	if state.vertex != g.vertex.buffer.Handle || state.vertexOffset != g.vertexOffset {
		tmp.vertexOffset = g.vertexOffset
		d.invoke("vkCmdBindVertexBuffers", g.command, 0, 1, pointer(&g.vertex.buffer.Handle), pointer(&tmp.vertexOffset))
		state.vertex, state.vertexOffset = g.vertex.buffer.Handle, g.vertexOffset
		issued++
	} else {
		skipped++
	}
	if state.index != g.index.buffer.Handle || state.indexOffset != g.indexByteOffset {
		d.invokeValues("vkCmdBindIndexBuffer", g.command, uintptr(g.index.buffer.Handle), uintptr(g.indexByteOffset), 1)
		state.index, state.indexOffset = g.index.buffer.Handle, g.indexByteOffset
		issued++
	} else {
		skipped++
	}
	d.invoke("vkCmdBindDescriptorSets", g.command, 0, uintptr(s.layout), 0, 1, pointer(&tmp.set), 1, pointer(&tmp.dynamicOffset))
	vw, vh := dst.width, dst.height
	if !dst.screen {
		vw, vh = graphics.InternalImageSize(vw), graphics.InternalImageSize(vh)
	}
	tmp.viewport = viewport{Width: float32(vw), Height: float32(vh), MaxDepth: 1}
	if !state.viewportValid || state.viewport != tmp.viewport {
		d.invokePointer("vkCmdSetViewport", 3, pointer(&tmp.viewport), g.command, 0, 1, 0)
		state.viewport, state.viewportValid = tmp.viewport, true
		issued++
	} else {
		skipped++
	}
	bounds := image.Rect(0, 0, dst.width, dst.height)
	for _, region := range regions {
		if indexOffset < 0 || region.IndexCount < 0 || indexOffset+region.IndexCount > g.indexCount {
			g.endRenderPass()
			return fmt.Errorf("Vulkan draw index range out of bounds")
		}
		rect := region.Region.Intersect(bounds)
		if !rect.Empty() {
			tmp.scissor = rect2D{Offset: [2]int32{int32(rect.Min.X), int32(rect.Min.Y)}, Extent: [2]uint32{uint32(rect.Dx()), uint32(rect.Dy())}}
			if !state.scissorValid || state.scissor != tmp.scissor {
				d.invokePointer("vkCmdSetScissor", 3, pointer(&tmp.scissor), g.command, 0, 1, 0)
				state.scissor, state.scissorValid = tmp.scissor, true
				issued++
			} else {
				skipped++
			}
			d.invokeValues("vkCmdDrawIndexed", g.command, uintptr(region.IndexCount), 1, uintptr(indexOffset), 0, 0)
		}
		indexOffset += region.IndexCount
	}
	g.drawCalls.Add(1)
	g.stateCommands.Add(issued)
	g.stateCommandsSkipped.Add(skipped)
	return nil
}
