//go:build windows && amd64

package vulkan

import (
	"bytes"
	"image"
	"math"
	"math/rand/v2"
	"os"
	"testing"

	"github.com/hajimehoshi/ebiten/v2/internal/builtinshader"
	"github.com/hajimehoshi/ebiten/v2/internal/graphics"
	"github.com/hajimehoshi/ebiten/v2/internal/graphicsdriver"
	"github.com/hajimehoshi/ebiten/v2/internal/legacyshader"
)

// Compare real GPU output with the original unconditional binding sequence,
// plus an independent opaque-pixel reference. Mixed targets, barriers, source
// uploads, pipelines, scissors, buffer growth and readback fences must all work.
func TestDrawStateAcrossPassesTransfersAndRecordings(t *testing.T) {
	assets := os.Getenv("RAIN_VULKAN_SHADER_PACK")
	if assets == "" {
		t.Skip("explicit native Vulkan shader pack required for GPU test")
	}
	if err := RegisterShaderPack(os.DirFS(assets)); err != nil {
		t.Fatal(err)
	}
	p, _, err := legacyshader.CompileShader(builtinshader.ShaderSource(builtinshader.FilterNearest, builtinshader.AddressUnsafe))
	if err != nil {
		t.Fatal(err)
	}
	type result struct {
		pixels          []byte
		issued, skipped uint64
		passes, reused  uint64
	}
	run := func(forceOriginal bool) result {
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
		white := []graphicsdriver.PixelsArgs{{Pixels: []byte{255, 255, 255, 255}, Region: image.Rect(0, 0, 1, 1)}}
		if err = src.WritePixels(white); err != nil {
			t.Fatal(err)
		}
		shader, err := g.NewShader(p)
		if err != nil {
			t.Fatal(err)
		}
		bounds := []image.Rectangle{image.Rect(0, 0, 13, 9), image.Rect(0, 0, 35, 17)}
		targets := make([]graphicsdriver.Image, len(bounds))
		want := make([][]byte, len(bounds))
		for n, b := range bounds {
			targets[n], err = g.NewImage(b.Dx(), b.Dy())
			if err != nil {
				t.Fatal(err)
			}
			want[n] = make([]byte, b.Dx()*b.Dy()*4)
		}
		uniforms := make([]uint32, graphics.PreservedUniformDwordCount)
		set := func(i int, v float32) { uniforms[i] = math.Float32bits(v) }
		for _, i := range []int{0, 1, 2, 3, 22, 23, 40, 45} {
			set(i, 1)
		}
		set(42, -1)
		set(43, -1)
		random := rand.New(rand.NewPCG(0x271828, 0x314159))
		var color [4]byte
		var rect image.Rectangle
		var all []byte
		for call := 0; call < 600; call++ {
			n := (call / 3) % len(bounds)
			b := bounds[n]
			if call%5 == 0 {
				color = [4]byte{byte(random.UintN(256)), byte(random.UintN(256)), byte(random.UintN(256)), 255}
				vertices := make([]float32, graphics.VertexFloatCount*4)
				for v, xy := range [][2]float32{{0, 0}, {128, 0}, {0, 128}, {128, 128}} {
					row := vertices[v*graphics.VertexFloatCount:]
					row[0], row[1] = xy[0], xy[1]
					for c := 0; c < 4; c++ {
						row[4+c] = float32(color[c]) / 255
					}
				}
				if err = g.SetVertices(vertices, []uint32{0, 1, 2, 1, 3, 2}); err != nil {
					t.Fatal(err)
				}
			}
			if call%2 == 0 || !rect.In(b) {
				x, y := random.IntN(b.Dx()), random.IntN(b.Dy())
				rect = image.Rect(x, y, x+1+random.IntN(b.Dx()-x), y+1+random.IntN(b.Dy()-y))
			}
			set(12, float32(b.Dx()))
			set(13, float32(b.Dy()))
			set(30, 2/float32(graphics.InternalImageSize(b.Dx())))
			set(35, 2/float32(graphics.InternalImageSize(b.Dy())))
			blend := graphicsdriver.BlendCopy
			if call%7 < 3 {
				blend = graphicsdriver.BlendSourceOver
			}
			if call%17 == 0 {
				if err = src.WritePixels(white); err != nil {
					t.Fatal(err)
				}
			}
			if forceOriginal {
				g.endRenderPass()
				g.drawState = drawState{}
			}
			regions := []graphicsdriver.DstRegion{{Region: rect, IndexCount: 6}}
			if err = g.DrawTriangles(targets[n].ID(), [4]graphicsdriver.ImageID{src.ID()}, shader.ID(), regions, 0, blend, uniforms); err != nil {
				t.Fatal(err)
			}
			for y := rect.Min.Y; y < rect.Max.Y; y++ {
				for x := rect.Min.X; x < rect.Max.X; x++ {
					copy(want[n][(y*b.Dx()+x)*4:], color[:])
				}
			}
			if call%73 == 72 || call == 599 {
				for j, target := range targets {
					got := make([]byte, len(want[j]))
					if err = target.ReadPixels([]graphicsdriver.PixelsArgs{{Pixels: got, Region: bounds[j]}}); err != nil {
						t.Fatal(err)
					}
					if !bytes.Equal(got, want[j]) {
						for i := range got {
							if got[i] != want[j][i] {
								t.Fatalf("original=%v call=%d target=%d byte=%d: got%d want%d", forceOriginal, call, j, i, got[i], want[j][i])
							}
						}
					}
					all = append(all, got...)
				}
			}
		}
		return result{pixels: all, issued: g.stateCommands.Load(), skipped: g.stateCommandsSkipped.Load(), passes: g.renderPasses.Load(), reused: g.renderPassReuses.Load()}
	}
	original, cached := run(true), run(false)
	if !bytes.Equal(original.pixels, cached.pixels) {
		t.Fatal("conditional state changed real GPU pixels")
	}
	if original.skipped != 0 || cached.skipped < 1000 || cached.issued+cached.skipped != original.issued {
		t.Fatalf("unexpected native state calls: original=%d/%d cached=%d/%d", original.issued, original.skipped, cached.issued, cached.skipped)
	}
	if original.reused != 0 || original.passes != 600 || cached.reused < 200 || cached.passes+cached.reused != 600 {
		t.Fatalf("render pass reuse: original=%d/%d retained=%d/%d", original.passes, original.reused, cached.passes, cached.reused)
	}
	t.Logf("600 draws, targets/pipelines/transfers/fences exact RGBA; state calls %d -> %d, skipped %d", original.issued, cached.issued, cached.skipped)
}
