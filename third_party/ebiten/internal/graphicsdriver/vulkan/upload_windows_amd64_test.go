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

func TestPixelBatchBoundaryAndFenceRelease(t *testing.T) {
	if os.Getenv("RAIN_VULKAN_SHADER_PACK") == "" {
		t.Skip("native shader pack required")
	}
	g, err := NewGraphics()
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	if err = g.Initialize(); err != nil {
		t.Fatal(err)
	}
	const width = 128
	const height = pixelBatchBytes/(width*4) + 1 + 129
	img, err := g.NewImage(width, height)
	if err != nil {
		t.Fatal(err)
	}
	for batch := 0; batch < 3; batch++ {
		var want []byte
		for row := 0; row < height; {
			rows := 128
			if row == height-130 {
				rows = 1
			} else if row == height-129 {
				rows = 129
			}
			pixels := bytes.Repeat([]byte{byte(row / 128), byte(batch), byte(rows), 255}, width*rows)
			want = append(want, pixels...)
			if err = img.WritePixels([]graphicsdriver.PixelsArgs{{Pixels: pixels, Region: image.Rect(0, row, width, row+rows)}}); err != nil {
				t.Fatal(err)
			}
			clear(pixels)
			row += rows
		}
		if g.pixelBatch.offset != pixelBatchBytes {
			t.Fatal("packed range was reused before fence")
		}
		got := make([]byte, len(want))
		if err = img.ReadPixels([]graphicsdriver.PixelsArgs{{Pixels: got, Region: image.Rect(0, 0, width, height)}}); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) || g.pixelBatch != (uploadArena{}) {
			t.Fatalf("wrong pixels or retained mapping after batch %d", batch)
		}
	}
}

func TestPixelTransferRegionsAndCompletedOwners(t *testing.T) {
	if os.Getenv("RAIN_VULKAN_SHADER_PACK") == "" {
		t.Skip("explicit native Vulkan shader pack required for GPU test")
	}
	g, err := NewGraphics()
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	if err = g.Initialize(); err != nil {
		t.Fatal(err)
	}
	img, err := g.NewImage(7, 5)
	if err != nil {
		t.Fatal(err)
	}
	want := make([]byte, 7*5*4)
	for batch := 0; batch < 4; batch++ {
		for call, rects := range [][]image.Rectangle{
			{image.Rect(0, 0, 3, 2), image.Rect(4, 1, 7, 5)},
			{image.Rect(1, 0, 4, 3), image.Rect(6, 4, 7, 5)},
		} {
			var args []graphicsdriver.PixelsArgs
			for n, rect := range rects {
				pixels := make([]byte, rect.Dx()*rect.Dy()*4)
				for y := rect.Min.Y; y < rect.Max.Y; y++ {
					for x := rect.Min.X; x < rect.Max.X; x++ {
						color := []byte{byte(x + batch*17), byte(y + call*41), byte(n*83 + batch), 255}
						copy(pixels[((y-rect.Min.Y)*rect.Dx()+x-rect.Min.X)*4:], color)
						copy(want[(y*7+x)*4:], color)
					}
				}
				args = append(args, graphicsdriver.PixelsArgs{Pixels: pixels, Region: rect})
			}
			if err = img.WritePixels(args); err != nil {
				t.Fatal(err)
			}
			// Native staging owns a complete copy before WritePixels returns.
			for _, arg := range args {
				clear(arg.Pixels)
			}
		}
		actual := make([]byte, len(want))
		args := []graphicsdriver.PixelsArgs{
			{Pixels: actual[:7*2*4], Region: image.Rect(0, 0, 7, 2)},
			{Pixels: actual[7*2*4:], Region: image.Rect(0, 2, 7, 5)},
		}
		if err = img.ReadPixels(args); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(actual, want) {
			t.Fatalf("batch%d multi-region transfer changed RGBA bytes", batch)
		}
		for _, retained := range g.releases[:cap(g.releases)] {
			if retained != nil {
				t.Fatal("completed batch retains a release closure and its owners")
			}
		}
	}
}

// Different vertex colors within one unsubmitted batch catch unsafe overwrite
// of earlier ranges. Repeating the batch catches incorrect cursor reset, and
// enough segments force both in-buffer offsets and retirement during growth.
func TestUploadArenaBatchRangesGrowthAndFenceReuse(t *testing.T) {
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
	if err = src.WritePixels([]graphicsdriver.PixelsArgs{{Pixels: []byte{255, 255, 255, 255}, Region: image.Rect(0, 0, 1, 1)}}); err != nil {
		t.Fatal(err)
	}
	const width = 512
	dst, err := g.NewImage(width, 4)
	if err != nil {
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
	uniforms := make([]uint32, graphics.PreservedUniformDwordCount)
	set := func(i int, value float32) { uniforms[i] = math.Float32bits(value) }
	for i, v := range map[int]float32{0: width, 1: 4, 2: 1, 3: 1, 12: width, 13: 4, 22: 1, 23: 1, 30: 2.0 / width, 35: 2.0 / 4, 40: 1, 42: -1, 43: -1, 45: 1} {
		set(i, v)
	}
	var allocations uint64
	for batch := 0; batch < 3; batch++ {
		for x := 0; x < width; x++ {
			// Force fresh immutable sets here so this existing test still stresses
			// descriptor-pool growth. Cache hits have an independent GPU test.
			clear(g.descriptorCache[:])
			value := float32((x+batch)%256) / 255
			// Every draw also has a different uniform translation. Reusing an
			// uncompleted uniform range would move earlier columns to the end.
			set(42, -1+2*float32(x)/width)
			vertices := []float32{0, 0, 0, 0, value, 0, 0, 1, 0, 0, 0, 0, 1, 0, 1, 0, value, 0, 0, 1, 0, 0, 0, 0, 0, 4, 0, 1, value, 0, 0, 1, 0, 0, 0, 0, 1, 4, 1, 1, value, 0, 0, 1, 0, 0, 0, 0}
			if err = g.SetVertices(vertices, []uint32{0, 1, 2, 1, 3, 2}); err != nil {
				t.Fatal(err)
			}
			if err = g.DrawTriangles(dst.ID(), [4]graphicsdriver.ImageID{src.ID()}, shader.ID(), []graphicsdriver.DstRegion{{Region: image.Rect(x, 0, x+1, 4), IndexCount: 6}}, 0, graphicsdriver.BlendCopy, uniforms); err != nil {
				t.Fatal(err)
			}
		}
		actual := make([]byte, width*4*4)
		if err = dst.ReadPixels([]graphicsdriver.PixelsArgs{{Pixels: actual, Region: image.Rect(0, 0, width, 4)}}); err != nil {
			t.Fatal(err)
		}
		for y := 0; y < 4; y++ {
			for x := 0; x < width; x++ {
				offset := (y*width + x) * 4
				want := byte(x + batch)
				if actual[offset] != want || actual[offset+1] != 0 || actual[offset+2] != 0 || actual[offset+3] != 255 {
					t.Fatalf("batch%d (%d,%d): %v want [%d 0 0 255]", batch, x, y, actual[offset:offset+4], want)
				}
			}
		}
		// A growth batch starts a fresh buffer mid-recording, so the next full
		// batch establishes the complete high-water size before reuse settles.
		if batch > 1 && g.uploadBufferAllocations.Load() != allocations {
			t.Fatal("same-sized completed batch allocated another vertex/index buffer")
		}
		allocations = g.uploadBufferAllocations.Load()
		if len(g.descriptorPools) < 2 || g.descriptorPoolBuilds.Load() != 2 {
			t.Fatal("descriptor pool growth/reuse not exercised or rebuilt completed pools")
		}
	}
	if allocations <= 2 {
		t.Fatal("fixture did not exercise buffer growth")
	}
	// A synchronous readback can split a command queue that still uses its
	// original SetVertices data. Rebinding after the fence must protect those
	// ranges from another SetVertices in the new, unsubmitted batch.
	vertices := []float32{0, 0, 0, 0, 1.0 / 3, 0, 0, 1, 0, 0, 0, 0, 1, 0, 1, 0, 1.0 / 3, 0, 0, 1, 0, 0, 0, 0, 0, 4, 0, 1, 1.0 / 3, 0, 0, 1, 0, 0, 0, 0, 1, 4, 1, 1, 1.0 / 3, 0, 0, 1, 0, 0, 0, 0}
	drawColumn := func(x int) {
		t.Helper()
		set(42, -1+2*float32(x)/width)
		if err = g.DrawTriangles(dst.ID(), [4]graphicsdriver.ImageID{src.ID()}, shader.ID(), []graphicsdriver.DstRegion{{Region: image.Rect(x, 0, x+1, 4), IndexCount: 6}}, 0, graphicsdriver.BlendCopy, uniforms); err != nil {
			t.Fatal(err)
		}
	}
	if err = g.SetVertices(vertices, []uint32{0, 1, 2, 1, 3, 2}); err != nil {
		t.Fatal(err)
	}
	drawColumn(0)
	if err = g.flush(); err != nil {
		t.Fatal(err)
	}
	drawColumn(1)
	for n := 4; n < len(vertices); n += graphics.VertexFloatCount {
		vertices[n] = 2.0 / 3
	}
	if err = g.SetVertices(vertices, []uint32{0, 1, 2, 1, 3, 2}); err != nil {
		t.Fatal(err)
	}
	drawColumn(2)
	actual := make([]byte, 3*4*4)
	if err = dst.ReadPixels([]graphicsdriver.PixelsArgs{{Pixels: actual, Region: image.Rect(0, 0, 3, 4)}}); err != nil {
		t.Fatal(err)
	}
	for y := 0; y < 4; y++ {
		for x, red := range []byte{85, 85, 170} {
			if got := actual[(y*3+x)*4]; got != red {
				t.Fatalf("vertex reuse across fence at (%d,%d): red=%d want%d", x, y, got, red)
			}
		}
	}
	if err = g.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if g.vertex.mapped != nil || g.index.mapped != nil || g.uniformArena.mapped != nil || g.uploadBufferBytes.Load() != 0 || g.uniformBufferBytes.Load() != 0 || g.descriptorSetCapacity.Load() != 0 || len(g.releases) != 0 {
		t.Fatal("mapped upload resources retained after shutdown")
	}
	t.Logf("1536 distinct vertex/uniform ranges, descriptor growth/reuse, 3 GPU fence completions, exact RGBA; %d upload allocations total", allocations)
}
