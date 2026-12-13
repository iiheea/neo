//go:build windows && amd64

package vulkan

import (
	"fmt"
	"unsafe"
)

type descriptorBinding struct {
	Binding, Type, Count, Stages uint32
	ImmutableSamplers            unsafe.Pointer
}
type descriptorLayoutInfo struct {
	header
	Flags, Count uint32
	Bindings     unsafe.Pointer
}
type descriptorPoolSize struct{ Type, Count uint32 }
type descriptorPoolInfo struct {
	header
	Flags, MaxSets, Count uint32
	Sizes                 unsafe.Pointer
}
type descriptorAllocateInfo struct {
	header
	Pool    uint64
	Count   uint32
	Layouts unsafe.Pointer
}
type descriptorBufferInfo struct{ Buffer, Offset, Range uint64 }
type descriptorWrite struct {
	header
	Set                                uint64
	Binding, ArrayElement, Count, Type uint32
	Images, Buffers, TexelViews        unsafe.Pointer
}
type vertexBinding struct{ Binding, Stride, Rate uint32 }
type vertexAttribute struct{ Location, Binding, Format, Offset uint32 }
type hostBuffer struct{ Handle, Memory uint64 }

// DrawData is a uniform-only native Vulkan draw. Vertices retain the engine's
// 12-float layout: destination xy, source xy, premultiplied color rgba, custom
// xyzw. Uniforms are std140-packed bytes from the SPIR-V build metadata.
// Sampled images and swapchain presentation are deliberately separate work.
type DrawData struct {
	Vertices []float32
	Uniforms []byte
}

func (d *Device) newHostBuffer(data []byte, usage uint32) (hostBuffer, error) {
	buffer, mapped, err := d.newMappedHostBuffer(len(data), usage)
	if err != nil {
		return hostBuffer{}, err
	}
	copy(unsafe.Slice((*byte)(mapped), len(data)), data)
	d.invoke("vkUnmapMemory", d.device, uintptr(buffer.Memory))
	return buffer, nil
}

// The caller writes every consumed byte directly into coherent native memory.
// This avoids creating a second full Go pixel slice just to concatenate regions.
func (d *Device) newMappedHostBuffer(size int, usage uint32) (result hostBuffer, mapped unsafe.Pointer, err error) {
	info := bufferInfo{header: header{SType: 12}, Size: uint64(size), Usage: usage}
	if err = d.result("vkCreateBuffer", d.device, pointer(&info), 0, pointer(&result.Handle)); err != nil {
		return result, nil, err
	}
	defer func() {
		if err != nil {
			result.close(d)
		}
	}()
	var requirements memoryRequirements
	d.invoke("vkGetBufferMemoryRequirements", d.device, uintptr(result.Handle), pointer(&requirements))
	if result.Memory, err = d.allocate(requirements, 6); err != nil {
		return result, nil, err
	}
	if err = d.result("vkBindBufferMemory", d.device, uintptr(result.Handle), uintptr(result.Memory), 0); err != nil {
		return result, nil, err
	}
	if err = d.result("vkMapMemory", d.device, uintptr(result.Memory), 0, size, 0, pointer(&mapped)); err != nil {
		return result, nil, err
	}
	return result, mapped, nil
}
func (b *hostBuffer) close(d *Device) {
	if b.Handle != 0 {
		d.invoke("vkDestroyBuffer", d.device, uintptr(b.Handle), 0)
		b.Handle = 0
	}
	if b.Memory != 0 {
		d.invoke("vkFreeMemory", d.device, uintptr(b.Memory), 0)
		b.Memory = 0
	}
}
func (t *trianglePass) prepareDraw(data *DrawData) error {
	if len(data.Vertices) == 0 || len(data.Vertices)%12 != 0 || len(data.Uniforms) == 0 || len(data.Uniforms)%16 != 0 || len(data.Vertices) > 12*1_000_000 || len(data.Uniforms) > 1<<20 {
		return fmt.Errorf("invalid Vulkan vertex/std140 uniform data")
	}
	d := t.device
	var err error
	bytes := unsafe.Slice((*byte)(unsafe.Pointer(&data.Vertices[0])), len(data.Vertices)*4)
	if t.vertexBuffer, err = d.newHostBuffer(bytes, 0x80); err != nil {
		return err
	}
	if t.uniformBuffer, err = d.newHostBuffer(data.Uniforms, 0x10); err != nil {
		return err
	}
	t.vertexCount = uint32(len(data.Vertices) / 12)
	binding := descriptorBinding{Type: 6, Count: 1, Stages: 17}
	layout := descriptorLayoutInfo{header: header{SType: 32}, Count: 1, Bindings: pointer(&binding)}
	if err = d.result("vkCreateDescriptorSetLayout", d.device, pointer(&layout), 0, pointer(&t.descriptorLayout)); err != nil {
		return err
	}
	size := descriptorPoolSize{Type: 6, Count: 1}
	pool := descriptorPoolInfo{header: header{SType: 33}, MaxSets: 1, Count: 1, Sizes: pointer(&size)}
	if err = d.result("vkCreateDescriptorPool", d.device, pointer(&pool), 0, pointer(&t.descriptorPool)); err != nil {
		return err
	}
	alloc := descriptorAllocateInfo{header: header{SType: 34}, Pool: t.descriptorPool, Count: 1, Layouts: pointer(&t.descriptorLayout)}
	if err = d.result("vkAllocateDescriptorSets", d.device, pointer(&alloc), pointer(&t.descriptorSet)); err != nil {
		return err
	}
	buffer := descriptorBufferInfo{Buffer: t.uniformBuffer.Handle, Range: uint64(len(data.Uniforms))}
	write := descriptorWrite{header: header{SType: 35}, Set: t.descriptorSet, Count: 1, Type: 6, Buffers: pointer(&buffer)}
	d.invoke("vkUpdateDescriptorSets", d.device, 1, pointer(&write), 0, 0)
	return nil
}
func (t *trianglePass) closeDraw() {
	d := t.device
	if t.descriptorPool != 0 {
		d.invoke("vkDestroyDescriptorPool", d.device, uintptr(t.descriptorPool), 0)
		t.descriptorPool = 0
	}
	if t.descriptorLayout != 0 {
		d.invoke("vkDestroyDescriptorSetLayout", d.device, uintptr(t.descriptorLayout), 0)
		t.descriptorLayout = 0
	}
	t.vertexBuffer.close(d)
	t.uniformBuffer.close(d)
}
func (d *Device) DrawUniformRGBA(width, height int, clear [4]float32, vertex, fragment []byte, data DrawData) ([]byte, error) {
	return d.renderRGBA(width, height, clear, vertex, fragment, &data)
}
