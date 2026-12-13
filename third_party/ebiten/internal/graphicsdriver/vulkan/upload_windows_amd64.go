//go:build windows && amd64

package vulkan

import "unsafe"

const pixelBatchBytes = 384 << 10

// Pack small RGBA transfers into disjoint, four-byte-aligned ranges of one
// coherent buffer. Its lifetime ends at this submission's fence, even if the
// next frame is idle. Large transfers keep their exact-sized allocations.
func (g *Graphics) pixelTransfer(size int) (hostBuffer, []byte, int, error) {
	a := &g.pixelBatch
	if size <= 64<<10 && size <= pixelBatchBytes-a.offset {
		if a.mapped == nil {
			b, mapped, err := g.d.newMappedHostBuffer(pixelBatchBytes, 1)
			if err == nil {
				*a = uploadArena{buffer: b, mapped: mapped, capacity: pixelBatchBytes}
			}
		}
		if a.mapped != nil {
			base := a.offset
			a.offset += size
			return a.buffer, unsafe.Slice((*byte)(a.mapped), a.capacity)[base:a.offset:a.offset], base, nil
		}
	}
	b, mapped, err := g.d.newMappedHostBuffer(size, 1)
	if err != nil {
		return hostBuffer{}, nil, 0, err
	}
	return b, unsafe.Slice((*byte)(mapped), size), 0, nil
}

// A persistently mapped, host-coherent upload arena. Each recorded consumer
// receives a distinct range. The cursor resets only after flush has waited for
// its GPU fence; growing retains the old buffer until that same fence completes.
type uploadArena struct {
	buffer           hostBuffer
	mapped           unsafe.Pointer
	capacity, offset int
}

func (a *uploadArena) write(g *Graphics, data []byte, usage uint32, alignment int) (uint64, error) {
	offset := (a.offset + alignment - 1) &^ (alignment - 1)
	if offset+len(data) > a.capacity {
		capacity := max(4096, a.capacity*2)
		for capacity < len(data) {
			capacity *= 2
		}
		// Allocate without a same-sized zero-filled Go slice. Every consumed byte
		// is written below before the queue submission.
		var next uploadArena
		info := bufferInfo{header: header{SType: 12}, Size: uint64(capacity), Usage: usage}
		if err := g.d.result("vkCreateBuffer", g.d.device, pointer(&info), 0, pointer(&next.buffer.Handle)); err != nil {
			return 0, err
		}
		var requirements memoryRequirements
		g.d.invoke("vkGetBufferMemoryRequirements", g.d.device, uintptr(next.buffer.Handle), pointer(&requirements))
		var err error
		if next.buffer.Memory, err = g.d.allocate(requirements, 6); err == nil {
			err = g.d.result("vkBindBufferMemory", g.d.device, uintptr(next.buffer.Handle), uintptr(next.buffer.Memory), 0)
		}
		if err == nil {
			err = g.d.result("vkMapMemory", g.d.device, uintptr(next.buffer.Memory), 0, capacity, 0, pointer(&next.mapped))
		}
		if err != nil {
			next.close(g.d)
			return 0, err
		}
		next.capacity = capacity
		old := *a
		if old.buffer.Handle != 0 {
			g.releases = append(g.releases, func() { old.close(g.d) })
		}
		*a = next
		offset = 0
		g.uploadBufferAllocations.Add(1)
	}
	copy(unsafe.Slice((*byte)(a.mapped), a.capacity)[offset:], data)
	a.offset = offset + len(data)
	return uint64(offset), nil
}

func (a *uploadArena) close(d *Device) {
	if a.mapped != nil {
		d.invoke("vkUnmapMemory", d.device, uintptr(a.buffer.Memory))
	}
	a.buffer.close(d)
	*a = uploadArena{}
}
