//go:build windows && amd64

package vulkan

import (
	"bytes"
	"image"
	"math"
	"os"
	"testing"

	"github.com/hajimehoshi/ebiten/v2/internal/builtinshader"
	"github.com/hajimehoshi/ebiten/v2/internal/graphics"
	"github.com/hajimehoshi/ebiten/v2/internal/graphicsdriver"
	"github.com/hajimehoshi/ebiten/v2/internal/legacyshader"
)

// Exercise actual attachment blending and a rendered attachment becoming a
// source, source writes, readback/re-recording, errors and shutdown. The forced
// path keeps the former one-render-pass-per-draw behavior as its pixel oracle.
func TestRenderPassReuseBlendingTransfersAndCleanup(t *testing.T) {
	assets := os.Getenv("RAIN_VULKAN_SHADER_PACK")
	if assets == "" {
		t.Skip("explicit native Vulkan shader pack required")
	}
	if err := RegisterShaderPack(os.DirFS(assets)); err != nil {
		t.Fatal(err)
	}
	p, _, err := legacyshader.CompileShader(builtinshader.ShaderSource(builtinshader.FilterNearest, builtinshader.AddressUnsafe))
	if err != nil {
		t.Fatal(err)
	}
	run := func(original bool) []byte {
		g, err := NewGraphics()
		if err != nil {
			t.Fatal(err)
		}
		defer g.Close()
		if err = g.Initialize(); err != nil {
			t.Fatal(err)
		}
		shader, err := g.NewShader(p)
		if err != nil {
			t.Fatal(err)
		}
		var imgs [3]graphicsdriver.Image
		for n := range imgs {
			imgs[n], err = g.NewImage(1, 1)
			if err != nil {
				t.Fatal(err)
			}
		}
		write := func(pixel []byte) {
			if err := imgs[0].WritePixels([]graphicsdriver.PixelsArgs{{Pixels: pixel, Region: image.Rect(0, 0, 1, 1)}}); err != nil {
				t.Fatal(err)
			}
			if g.renderTarget != nil {
				t.Fatal("transfer remained inside a render pass")
			}
		}
		write([]byte{80, 20, 0, 128})
		vertices := make([]float32, graphics.VertexFloatCount*4)
		for v, xy := range [][2]float32{{0, 0}, {128, 0}, {0, 128}, {128, 128}} {
			row := vertices[v*graphics.VertexFloatCount:]
			row[0], row[1] = xy[0], xy[1]
			for c := 0; c < 4; c++ {
				row[4+c] = 1
			}
		}
		if err = g.SetVertices(vertices, []uint32{0, 1, 2, 1, 3, 2}); err != nil {
			t.Fatal(err)
		}
		u := make([]uint32, graphics.PreservedUniformDwordCount)
		set := func(i int, v float32) { u[i] = math.Float32bits(v) }
		for _, i := range []int{0, 1, 2, 3, 12, 13, 22, 23, 40, 45} {
			set(i, 1)
		}
		set(30, 2/float32(graphics.InternalImageSize(1)))
		set(35, 2/float32(graphics.InternalImageSize(1)))
		set(42, -1)
		set(43, -1)
		draw := func(dst, src int) {
			if original {
				g.endRenderPass()
			}
			if err = g.DrawTriangles(imgs[dst].ID(), [4]graphicsdriver.ImageID{imgs[src].ID()}, shader.ID(), []graphicsdriver.DstRegion{{Region: image.Rect(0, 0, 1, 1), IndexCount: 6}}, 0, graphicsdriver.BlendSourceOver, u); err != nil {
				t.Fatal(err)
			}
		}
		var out []byte
		read := func(n int) {
			b := make([]byte, 4)
			if err = imgs[n].ReadPixels([]graphicsdriver.PixelsArgs{{Pixels: b, Region: image.Rect(0, 0, 1, 1)}}); err != nil {
				t.Fatal(err)
			}
			if g.renderTarget != nil {
				t.Fatal("readback did not close render pass")
			}
			out = append(out, b...)
		}
		for i := 0; i < 8; i++ {
			draw(1, 0)
		}
		draw(2, 1) // End the active pass before sampling the former attachment.
		write([]byte{0, 20, 100, 128})
		for i := 0; i < 7; i++ {
			draw(2, 0)
		}
		read(1)
		read(2)
		draw(1, 0)
		read(1) // Reuse uploaded vertices across the readback fence.
		draw(2, 0)
		err = g.DrawTriangles(imgs[2].ID(), [4]graphicsdriver.ImageID{imgs[0].ID()}, shader.ID(), []graphicsdriver.DstRegion{{Region: image.Rect(0, 0, 1, 1), IndexCount: 99}}, 0, graphicsdriver.BlendSourceOver, u)
		if err == nil || g.renderTarget != nil {
			t.Fatal("invalid draw did not terminate its pass")
		}
		draw(2, 0)
		read(2)
		if !original && g.renderPassReuses.Load() < 10 {
			t.Fatal("consecutive draws did not reuse the pass")
		}
		draw(1, 0) // Shutdown must finish this final open pass before releasing it.
		if err = g.Shutdown(); err != nil {
			t.Fatal(err)
		}
		if g.renderTarget != nil || !g.resourcesReleased.Load() {
			t.Fatal("render pass survived shutdown")
		}
		return out
	}
	want, got := run(true), run(false)
	if !bytes.Equal(want, got) {
		t.Fatalf("render pass reuse changed RGBA: got %v want %v", got, want)
	}
	if len(got) != 16 || got[0] < 150 || got[3] < 250 {
		t.Fatalf("alpha blending did not accumulate: %v", got)
	}
}
