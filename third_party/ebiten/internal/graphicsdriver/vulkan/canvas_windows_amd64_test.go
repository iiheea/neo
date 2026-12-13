//go:build windows && amd64

package vulkan

import (
	"image"
	"math"
	"os"
	"testing"

	"github.com/hajimehoshi/ebiten/v2/internal/builtinshader"
	"github.com/hajimehoshi/ebiten/v2/internal/graphics"
	"github.com/hajimehoshi/ebiten/v2/internal/graphicsdriver"
	"github.com/hajimehoshi/ebiten/v2/internal/legacyshader"
)

func TestNativeCanvasTransfersClippedIndexedBlend(t *testing.T) {
	assets := os.Getenv("RAIN_VULKAN_SHADER_PACK")
	if assets == "" {
		t.Skip("explicit native Vulkan shader pack required for GPU test")
	}
	if err := RegisterShaderPack(os.DirFS(assets)); err != nil {
		t.Fatal(err)
	}
	g, err := NewGraphics()
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	if err = g.Initialize(); err != nil {
		t.Fatal(err)
	}
	src, err := g.NewImage(1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err = src.WritePixels([]graphicsdriver.PixelsArgs{{Pixels: []byte{64, 0, 0, 128}, Region: image.Rect(0, 0, 1, 1)}}); err != nil {
		t.Fatal(err)
	}
	dst, err := g.NewImage(13, 9)
	if err != nil {
		t.Fatal(err)
	}
	background := make([]byte, 13*9*4)
	for n := 0; n < len(background); n += 4 {
		background[n+1], background[n+3] = 100, 255
	}
	if err = dst.WritePixels([]graphicsdriver.PixelsArgs{{Pixels: background, Region: image.Rect(0, 0, 13, 9)}}); err != nil {
		t.Fatal(err)
	}
	// An asymmetric subrectangle catches buffer offsets, row packing and reuse.
	patch := []byte{0, 100, 0, 255, 0, 100, 0, 255}
	if err = dst.WritePixels([]graphicsdriver.PixelsArgs{{Pixels: patch, Region: image.Rect(3, 4, 5, 5)}}); err != nil {
		t.Fatal(err)
	}
	p, _, err := legacyshader.CompileShader(builtinshader.ShaderSource(builtinshader.FilterNearest, builtinshader.AddressUnsafe))
	if err != nil {
		t.Fatal(err)
	}
	shader, err := g.NewShader(p)
	if err != nil {
		t.Fatal(err)
	}
	vertices := []float32{0, 0, 0, 0, 1, 1, 1, 1, 0, 0, 0, 0, 13, 0, 1, 0, 1, 1, 1, 1, 0, 0, 0, 0, 0, 9, 0, 1, 1, 1, 1, 1, 0, 0, 0, 0, 13, 9, 1, 1, 1, 1, 1, 1, 0, 0, 0, 0}
	if err = g.SetVertices(vertices, []uint32{0, 0, 0, 0, 1, 2, 1, 3, 2}); err != nil {
		t.Fatal(err)
	}
	uniforms := make([]uint32, graphics.PreservedUniformDwordCount)
	set := func(i int, v float32) { uniforms[i] = math.Float32bits(v) }
	set(0, 16)
	set(1, 16)
	set(2, 1)
	set(3, 1)
	set(12, 13)
	set(13, 9)
	set(22, 1)
	set(23, 1)
	set(30, 2.0/16)
	set(35, 2.0/16)
	set(40, 1)
	set(42, -1)
	set(43, -1)
	set(45, 1)
	rect := image.Rect(2, 3, 10, 8)
	if err = g.DrawTriangles(dst.ID(), [4]graphicsdriver.ImageID{src.ID()}, shader.ID(), []graphicsdriver.DstRegion{{Region: rect, IndexCount: 6}}, 3, graphicsdriver.BlendSourceOver, uniforms); err != nil {
		t.Fatal(err)
	}
	actual := make([]byte, len(background))
	if err = dst.ReadPixels([]graphicsdriver.PixelsArgs{{Pixels: actual, Region: image.Rect(0, 0, 13, 9)}}); err != nil {
		t.Fatal(err)
	}
	for y := 0; y < 9; y++ {
		for x := 0; x < 13; x++ {
			want := [4]byte{0, 100, 0, 255}
			if image.Pt(x, y).In(rect) {
				want = [4]byte{64, 50, 0, 255}
			}
			offset := (y*13 + x) * 4
			for c := 0; c < 4; c++ {
				if actual[offset+c] != want[c] {
					t.Fatalf("pixel(%d,%d) channel%d got%d want%d", x, y, c, actual[offset+c], want[c])
				}
			}
		}
	}
	if g.drawCalls.Load() != 1 || g.uploads.Load() != 3 || g.readbacks.Load() != 1 {
		t.Fatal("native GPU command counters did not match transfers/draw")
	}
	t.Logf("actual GPU: %+v; full 13x9 image exact, clipped indexed source-over passed", g.DeviceInfo())
}
