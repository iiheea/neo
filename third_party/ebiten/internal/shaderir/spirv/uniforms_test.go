package spirv

import (
	"encoding/binary"
	"github.com/hajimehoshi/ebiten/v2/internal/shaderir"
	"testing"
)

func TestPackUniformArraysAndMatrixColumns(t *testing.T) {
	types := []shaderir.Type{{Main: shaderir.Float}, {Main: shaderir.Array, Length: 2, Sub: []shaderir.Type{{Main: shaderir.Vec2}}}, {Main: shaderir.Mat3}, {Main: shaderir.Vec3}, {Main: shaderir.Float}}
	words := make([]uint32, 18)
	for i := range words {
		words[i] = uint32(i + 1)
	}
	got, err := PackUniforms(nil, types, words)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 112 {
		t.Fatalf("packed size %d want112", len(got))
	}
	offsets := []int{0, 16, 20, 32, 36, 48, 52, 56, 64, 68, 72, 80, 84, 88, 96, 100, 104, 108}
	expected := make([]byte, 112)
	for i, offset := range offsets {
		binary.LittleEndian.PutUint32(expected[offset:], uint32(i+1))
	}
	for i := range expected {
		if got[i] != expected[i] {
			t.Fatalf("uniform/padding byte %d got%d want%d", i, got[i], expected[i])
		}
	}
	reused, err := PackUniforms(got, types, make([]uint32, 18))
	if err != nil {
		t.Fatal(err)
	}
	for i, v := range reused {
		if v != 0 {
			t.Fatalf("reused arena contains old uniform byte %d", i)
		}
	}
	if _, err := PackUniforms(nil, types, words[:17]); err == nil {
		t.Fatal("truncated compact uniforms accepted")
	}
}
