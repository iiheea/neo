package rainui

import (
	"bytes"
	"image"
	"image/draw"
	"testing"
)

// Independent pre-optimization scan and standard Alpha-to-RGBA conversion.
// Compare every channel and transparent exterior, not only the visible path.
func legacyWaveUpload(edges []waveEdge, bounds image.Rectangle, width, height int) *image.RGBA {
	alpha := legacyWaveAtlasScan(edges, bounds, width, height)
	rgba := image.NewRGBA(alpha.Bounds())
	draw.Draw(rgba, rgba.Bounds(), alpha, alpha.Bounds().Min, draw.Src)
	return rgba
}

func TestWaveUploadExactRGBA(t *testing.T) {
	for _, width := range []float64{404.78125, 523.953125, 658.75, 732.5625} {
		for _, dpr := range []float64{1, 1.25, 1.5, 2} {
			for _, front := range []bool{false, true} {
				for _, stroke := range []bool{false, true} {
					sx, sy := float32(width/420)*float32(dpr), float32(213.4375/220)*float32(dpr)
					edges, bounds := waveFillEdges(front, sx, sy)
					if stroke {
						edges, bounds = waveStrokeEdges(front, sx, sy)
					}
					for _, extent := range []image.Point{image.Pt(1, 1), image.Pt(659, 213), image.Pt(1470, 450), image.Pt(37, 128)} {
						want := legacyWaveUpload(edges, bounds, extent.X, extent.Y)
						got := waveAtlasScan(edges, bounds, extent.X, extent.Y)
						if got.Rect != want.Rect || got.Stride != want.Stride || !bytes.Equal(got.Pix, want.Pix) {
							t.Fatalf("scan upload differs: width=%g dpr=%g front=%v stroke=%v extent=%v", width, dpr, front, stroke, extent)
						}
					}
				}
			}
		}
	}
}

var waveUploadBenchmarkSink *image.RGBA

func BenchmarkWaveUpload(b *testing.B) {
	edges, bounds := waveStrokeEdges(false, float32(658.75/420), float32(213.4375/220))
	b.Run("alpha-conversion", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			waveUploadBenchmarkSink = legacyWaveUpload(edges, bounds, 659, 213)
		}
	})
	b.Run("direct-rgba", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			waveUploadBenchmarkSink = waveAtlasScan(edges, bounds, 659, 213)
		}
	})
}

func legacyWaveAtlasScan(edges []waveEdge, bounds image.Rectangle, width, height int) *image.Alpha {
	result := image.NewAlpha(image.Rect(0, 0, width, height))
	wp2, hp2 := 1, 1
	for wp2 < bounds.Dx() {
		wp2 *= 2
	}
	for hp2 < bounds.Dy() {
		hp2 *= 2
	}
	transpose := bounds.Dy() > bounds.Dx()
	if wp2 == hp2 {
		transpose = bounds.Dx() > bounds.Dy()
	}
	// The original atlas actually transposes the path, not only the sample
	// pattern. Its top-left edge ownership must therefore use atlas axes too.
	scanBounds := bounds
	scanWidth, scanHeight := width, height
	if transpose {
		scanBounds = image.Rect(bounds.Min.Y, bounds.Min.X, bounds.Max.Y, bounds.Max.X)
		scanWidth, scanHeight = height, width
	}
	start, end := max(0, scanBounds.Min.X), min(scanWidth, scanBounds.Max.X)
	if start >= end {
		return result
	}
	delta := make([]int, end-start+1)
	counts := make([]uint8, end-start)
	floorDiv := func(a, b int64) int64 {
		q := a / b
		if a%b < 0 {
			q--
		}
		return q
	}
	for y := max(0, scanBounds.Min.Y); y < min(scanHeight, scanBounds.Max.Y); y++ {
		clear(counts)
		for _, sample := range waveMSAASamples {
			clear(delta)
			sx, sy := sample[0], sample[1]
			py := int64((y-scanBounds.Min.Y)*256 + sy*16)
			for _, e := range edges {
				x0, y0, x1, y1 := int64(e.a.x*256), int64(e.a.y*256), int64(e.b.x*256), int64(e.b.y*256)
				if transpose {
					x0, y0 = y0, x0
					x1, y1 = y1, x1
				}
				if y0 == y1 {
					continue
				}
				sign := 1
				if y0 > y1 {
					x0, x1 = x1, x0
					y0, y1 = y1, y0
					sign = -1
				}
				if py < y0 || py >= y1 {
					continue
				}
				dy := y1 - y0
				numer := (x0-int64(sx*16))*dy + (py-y0)*(x1-x0)
				// Strict crossing excludes a sample exactly on this edge, for
				// either winding direction. Quantized atlas axes determine which
				// adjacent contour owns boundary samples after transposition.
				numer--
				last := int(floorDiv(numer, 256*dy)) + scanBounds.Min.X
				until := min(end, last+1) - start
				if until > 0 {
					delta[0] += sign
					delta[until] -= sign
				}
			}
			winding := 0
			for x := range counts {
				winding += delta[x]
				if winding != 0 {
					counts[x]++
				}
			}
		}
		for x, n := range counts {
			at := y*result.Stride + start + x
			if transpose {
				at = (start+x)*result.Stride + y
			}
			result.Pix[at] = uint8((int(n)*255 + 3) / 8)
		}
	}
	return result
}
