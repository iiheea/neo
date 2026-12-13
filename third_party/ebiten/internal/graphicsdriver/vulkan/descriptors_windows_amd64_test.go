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

// Compare actual GPU pixels with an independent reference while per-draw
// uniforms, textures, layouts and resource lifetimes change across recordings.
func TestDynamicDescriptorsKeepPerDrawUniformsAndLifetimes(t *testing.T) {
	assets := os.Getenv("RAIN_VULKAN_SHADER_PACK")
	if assets == "" {
		t.Skip("explicit native Vulkan shader pack required")
	}
	if err := RegisterShaderPack(os.DirFS(assets)); err != nil {
		t.Fatal(err)
	}
	program, _, err := legacyshader.CompileShader(builtinshader.ShaderSource(builtinshader.FilterNearest, builtinshader.AddressUnsafe))
	if err != nil {
		t.Fatal(err)
	}
	type result struct {
		pixels            []byte
		allocated, reused uint64
	}
	run := func(forceMiss bool) result {
		g, err := NewGraphics()
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			g.Close()
			if !g.resourcesReleased.Load() {
				t.Fatal("GPU resources retained after close")
			}
			for _, e := range g.descriptorCache {
				if e.set != 0 {
					t.Fatal("descriptor cache retained after close")
				}
			}
		}()
		if err = g.Initialize(); err != nil {
			t.Fatal(err)
		}
		const width, height = 16, 16
		target, err := g.NewImage(width, height)
		if err != nil {
			t.Fatal(err)
		}
		var sources [96]graphicsdriver.Image
		var colors [96][4]byte
		upload := func(n int) {
			if err := sources[n].WritePixels([]graphicsdriver.PixelsArgs{{Pixels: colors[n][:], Region: image.Rect(0, 0, 1, 1)}}); err != nil {
				t.Fatal(err)
			}
		}
		for n := range sources {
			sources[n], err = g.NewImage(1, 1)
			if err != nil {
				t.Fatal(err)
			}
			colors[n] = [4]byte{byte(17 + n), byte(211 - n), byte(31 + n*2), 255}
			upload(n)
		}
		var shaders [2]graphicsdriver.Shader
		for n := range shaders {
			shaders[n], err = g.NewShader(program)
			if err != nil {
				t.Fatal(err)
			}
		}
		vertices := make([]float32, graphics.VertexFloatCount*4)
		for v, xy := range [][2]float32{{0, 0}, {1, 0}, {0, 1}, {1, 1}} {
			row := vertices[v*graphics.VertexFloatCount:]
			row[0], row[1] = xy[0], xy[1]
			for c := 0; c < 4; c++ {
				row[4+c] = 1
			}
		}
		if err = g.SetVertices(vertices, []uint32{0, 1, 2, 1, 3, 2}); err != nil {
			t.Fatal(err)
		}
		uniforms := make([]uint32, graphics.PreservedUniformDwordCount)
		set := func(i int, v float32) { uniforms[i] = math.Float32bits(v) }
		for _, i := range []int{0, 1, 2, 3, 22, 23, 40, 45} {
			set(i, 1)
		}
		set(12, width)
		set(13, height)
		set(30, 2.0/width)
		set(35, 2.0/height)
		want := make([]byte, width*height*4)
		var all []byte
		for call := 0; call < 1536; call++ {
			n := (call / 5) % len(sources)
			if call%113 == 112 {
				sources[n].Dispose()
				sources[n], err = g.NewImage(1, 1)
				if err != nil {
					t.Fatal(err)
				}
				upload(n)
			}
			sn := (call / 13) % len(shaders)
			if call%199 == 198 {
				shaders[sn].Dispose()
				shaders[sn], err = g.NewShader(program)
				if err != nil {
					t.Fatal(err)
				}
			}
			x, y := (call*7)%width, (call/width*5)%height
			set(42, -1+2*float32(x)/width)
			set(43, -1+2*float32(y)/height)
			if forceMiss {
				clear(g.descriptorCache[:])
			}
			ids := [4]graphicsdriver.ImageID{sources[n].ID(), sources[(n+1)%96].ID(), sources[(n+2)%96].ID(), sources[(n+3)%96].ID()}
			if err = g.DrawTriangles(target.ID(), ids, shaders[sn].ID(), []graphicsdriver.DstRegion{{Region: image.Rect(0, 0, width, height), IndexCount: 6}}, 0, graphicsdriver.BlendCopy, uniforms); err != nil {
				t.Fatal(err)
			}
			copy(want[(y*width+x)*4:], colors[n][:])
			if call%257 == 256 || call == 1535 {
				got := make([]byte, len(want))
				if err = target.ReadPixels([]graphicsdriver.PixelsArgs{{Pixels: got, Region: image.Rect(0, 0, width, height)}}); err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(got, want) {
					for i := range got {
						if got[i] != want[i] {
							t.Fatalf("forceMiss=%v draw=%d byte=%d got=%d want=%d", forceMiss, call, i, got[i], want[i])
						}
					}
				}
				all = append(all, got...)
			}
		}
		if g.uniformArena.capacity < 32768 {
			t.Fatal("uniform arena growth was not exercised")
		}
		return result{all, g.descriptorSetsAllocated.Load(), g.descriptorSetsReused.Load()}
	}
	fresh, cached := run(true), run(false)
	if !bytes.Equal(fresh.pixels, cached.pixels) {
		t.Fatal("descriptor reuse changed real GPU pixels")
	}
	if fresh.reused != 0 || cached.reused < 500 || cached.allocated >= fresh.allocated {
		t.Fatalf("expected reuse: fresh sets=%d reused=%d; cached sets=%d reused=%d", fresh.allocated, fresh.reused, cached.allocated, cached.reused)
	}
	t.Logf("1536 draws, changing per-draw projection, 96 textures, layouts, arena growth, readback/recordings and disposal: exact independent RGBA; sets %d -> %d, reused %d", fresh.allocated, cached.allocated, cached.reused)
}
