package rainui

import (
	"math"
	"testing"
)

func TestWaveAtlasScan(t *testing.T) {
	for _, width := range []float64{404.78125, 523.953125, 658.75, 732.5625} {
		for _, dpr := range []float64{1, 1.25, 1.5, 2} {
			for _, front := range []bool{false, true} {
				for _, stroke := range []bool{false, true} {
					sx, sy := float32(width/420)*float32(dpr), float32(213.4375/220)*float32(dpr)
					edges, bounds := waveFillEdges(front, sx, sy)
					if stroke {
						edges, bounds = waveStrokeEdges(front, sx, sy)
					}
					want, w, h := waveMSAAEdgeValues(edges, bounds, width, 213.4375, dpr)
					got := waveAtlasScan(edges, bounds, w, h)
					for y := 0; y < h; y++ {
						for x := 0; x < w; x++ {
							clip := min(1, max(0, math.Ceil(width)*dpr-float64(x))) * min(1, max(0, 213*dpr-float64(y)))
							actual := float64(got.Pix[y*got.Stride+x*4+3]) / 255 * clip
							if math.Abs(actual-float64(want[y*w+x])) > 3e-8 {
								t.Fatalf("%g/%g/%t/%t (%d,%d): scan=%g source-predicate=%g", width, dpr, front, stroke, x, y, actual, want[y*w+x])
							}
						}
					}
				}
			}
		}
	}
}

func BenchmarkWaveAtlasScan(b *testing.B) {
	edges, bounds := waveStrokeEdges(false, float32(658.75/420), float32(213.4375/220))
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		waveAtlasScan(edges, bounds, 659, 213)
	}
}
