package rainui

import (
	"math"
	"reflect"
	"testing"
)

// The pre-cache calculation is deliberately independent of cache keys, lookup
// and invalidation. Exact float equality protects the original tint thresholds.
func referenceMetalSample(pixels *[96 * 96 * 4]byte, w, h, scale, x, y float64) [3]float64 {
	spanX, spanY := min(1, w/140/scale), min(1, h/40/scale)
	px := int(math.Round((.5 + (x/w-.5)*spanX) * 96))
	py := 95 - int(math.Round(95-(.5+(y/h-.5)*spanY)*96))
	var c [3]float64
	count := 0.0
	for sy := max(0, py-2); sy < min(96, py+3); sy++ {
		for sx := max(0, px-2); sx < min(96, px+3); sx++ {
			for channel := range 3 {
				c[channel] += float64(pixels[(sy*96+sx)*4+channel]) / 255
			}
			count++
		}
	}
	if count > 0 {
		for channel := range 3 {
			c[channel] /= count
		}
	}
	return c
}

func fillMetalSample(g *Game, revision int) {
	for i := range g.metalPixels {
		g.metalPixels[i] = byte((i*37 + i/13 + revision*71) % 256)
	}
	g.metalSampleReadbacks++
}

func TestMetalSampleCachePreservesExactColorsAndInvalidates(t *testing.T) {
	g := &Game{}
	for revision := range 3 {
		fillMetalSample(g, revision)
		for _, size := range [][3]float64{{140, 40, 1.6}, {260.25, 46.5, 1.6}, {22, 14, 1}, {512, 96, 1}} {
			for y := -4; y <= 104; y++ {
				for x := -4; x <= 104; x++ {
					sx, sy := float64(x)*size[0]/100, float64(y)*size[1]/100
					want := referenceMetalSample(&g.metalPixels, size[0], size[1], size[2], sx, sy)
					for range 2 {
						if got := g.sampleMetal(size[0], size[1], size[2], sx, sy); got != want {
							t.Fatalf("revision=%d size=%v position=%d,%d: %v != %v", revision, size, x, y, got, want)
						}
					}
				}
			}
		}
	}
}

func TestMetalSampleCachePreservesContinuousGlow(t *testing.T) {
	g := &Game{}
	a, b := metalGlow{}, metalGlow{}
	for frame := range 720 {
		if frame%90 == 0 {
			fillMetalSample(g, frame/90)
		}
		w, h := 140+30*math.Sin(float64(frame)/71), 40+4*math.Sin(float64(frame)/93)
		a.random, b.random = func() float64 { return .63 }, func() float64 { return .63 }
		a.step(float64(frame)/60, w, h, h/2, func(x, y float64) [3]float64 { return g.sampleMetal(w, h, 1.6, x, y) })
		b.step(float64(frame)/60, w, h, h/2, func(x, y float64) [3]float64 { return referenceMetalSample(&g.metalPixels, w, h, 1.6, x, y) })
		a.random, b.random = nil, nil
		if !reflect.DeepEqual(a, b) {
			t.Fatalf("glow state changed at frame %d", frame)
		}
	}
}

func BenchmarkMetalGlowSamplePositions(b *testing.B) {
	g := &Game{}
	fillMetalSample(g, 1)
	var positions [16]metalPoint
	for i := range positions {
		positions[i] = metalArc(float64(i)/16*metalPerimeter(140, 40, 20), 140, 40, 20, 1.5, 0)
	}
	for _, cached := range []bool{false, true} {
		name := "original"
		if cached {
			name = "cached"
		}
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				for _, p := range positions {
					if cached {
						g.sampleMetal(140, 40, 1.6, p.x, p.y)
					} else {
						referenceMetalSample(&g.metalPixels, 140, 40, 1.6, p.x, p.y)
					}
				}
			}
		})
	}
}
