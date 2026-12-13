package spirv

import (
	"encoding/binary"
	"fmt"

	"github.com/hajimehoshi/ebiten/v2/internal/shaderir"
)

// PackUniforms converts the engine's compact, column-major dwords to std140.
// Arrays and matrix columns have independent 16-byte strides; a flat memcpy
// would silently corrupt preserved image sizes and project user uniforms.
func PackUniforms(dst []byte, types []shaderir.Type, source []uint32) ([]byte, error) {
	offset := 0
	count := 0
	for _, t := range types {
		a, size, err := layout(t)
		if err != nil {
			return nil, err
		}
		offset = align(offset, a) + size
		count += t.DwordCount()
	}
	if count != len(source) {
		return nil, fmt.Errorf("Vulkan uniform dwords: want %d got %d", count, len(source))
	}
	size := align(offset, 16)
	if cap(dst) < size {
		dst = make([]byte, size)
	} else {
		dst = dst[:size]
		clear(dst)
	}
	offset = 0
	cursor := 0
	for _, t := range types {
		a, size, _ := layout(t)
		offset = align(offset, a)
		n := t.DwordCount()
		if err := packType(dst[offset:offset+size], t, source[cursor:cursor+n]); err != nil {
			return nil, err
		}
		offset += size
		cursor += n
	}
	return dst, nil
}
func packType(dst []byte, t shaderir.Type, src []uint32) error {
	if t.Main == shaderir.Array {
		a, size, err := layout(t.Sub[0])
		if err != nil {
			return err
		}
		stride := align(size, align(a, 16))
		count := t.Sub[0].DwordCount()
		for i := 0; i < t.Length; i++ {
			if err := packType(dst[i*stride:i*stride+size], t.Sub[0], src[i*count:(i+1)*count]); err != nil {
				return err
			}
		}
		return nil
	}
	if t.IsMatrix() {
		n := t.MatrixSize()
		for col := 0; col < n; col++ {
			for row := 0; row < n; row++ {
				binary.LittleEndian.PutUint32(dst[col*16+row*4:], src[col*n+row])
			}
		}
		return nil
	}
	if t.Main == shaderir.Struct {
		return fmt.Errorf("compact struct uniform packing is not supported by engine IR")
	}
	for i, v := range src {
		binary.LittleEndian.PutUint32(dst[i*4:], v)
	}
	return nil
}
