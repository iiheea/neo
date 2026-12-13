// Copyright Jakub Antalik (metal-fx), MIT. Original blur arithmetic oracle.
package rainui

import (
	"math"
	"math/rand/v2"
	"testing"
)

// Keep the pre-optimization arithmetic as an independent allocation-owning
// oracle. The production path only changes the owners of its temporary arrays.
func referenceMetalBoxBlur(data []float64, w, h int, sigma float64) {
	if sigma <= .05 {
		return
	}
	base := int(math.Floor(math.Sqrt(4*sigma*sigma + 1)))
	if base%2 == 0 {
		base--
	}
	upper := base + 2
	m := int(math.Round((12*sigma*sigma - 3*float64(base*base) - 12*float64(base) - 9) / (-4*float64(base) - 4)))
	tmp := make([]float64, len(data))
	for pass := range 3 {
		box := upper
		if pass < m {
			box = base
		}
		radius := (box - 1) / 2
		weight := 1 / float64(2*radius+1)
		for y := range h {
			sum := 0.0
			for x := -radius; x <= radius; x++ {
				sum += data[y*w+max(0, min(w-1, x))]
			}
			for x := range w {
				tmp[y*w+x] = sum * weight
				sum += data[y*w+min(w-1, x+radius+1)] - data[y*w+max(0, x-radius)]
			}
		}
		for x := range w {
			sum := 0.0
			for y := -radius; y <= radius; y++ {
				sum += tmp[max(0, min(h-1, y))*w+x]
			}
			for y := range h {
				data[y*w+x] = sum * weight
				sum += tmp[min(h-1, y+radius+1)*w+x] - tmp[max(0, y-radius)*w+x]
			}
		}
	}
}

func TestMetalBlurScratchPreservesAllBits(t *testing.T) {
	random := rand.New(rand.NewPCG(73, 991))
	for _, size := range [][2]int{{1, 1}, {1, 17}, {19, 1}, {2, 3}, {31, 27}, {113, 64}} {
		w, h := size[0], size[1]
		scratch := make([]float64, w*h)
		for i := range scratch {
			scratch[i] = math.NaN()
		}
		// Reuse one dirty buffer across several layers, including tiny/large
		// radii, odd sizes, one-pixel edges and the production early return.
		for _, sigma := range []float64{0, .05, .051, .1, .9, 2.1, 4.8, 8.4, 16.8, 25.2} {
			actual := make([]float64, w*h)
			for i := range actual {
				actual[i] = random.Float64()
			}
			expected := append([]float64(nil), actual...)
			referenceMetalBoxBlur(expected, w, h, sigma)
			metalBoxBlur(actual, scratch, w, h, sigma)
			for i := range actual {
				if math.Float64bits(actual[i]) != math.Float64bits(expected[i]) {
					t.Fatalf("%dx%d sigma=%g pixel=%d: %x != %x", w, h, sigma, i, math.Float64bits(actual[i]), math.Float64bits(expected[i]))
				}
			}
		}
	}
}

var metalScratchBenchmarkValue float64

func BenchmarkMetalGlowLayerScratch(b *testing.B) {
	const w, h = 240, 180
	for _, shared := range []bool{false, true} {
		name := "original"
		if shared {
			name = "shared"
		}
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				var blur, scratch []float64
				if shared {
					blur = make([]float64, w*h)
					scratch = make([]float64, w*h)
				}
				for _, sigma := range []float64{8.4, 4.8, 2.1, .9} {
					if !shared {
						blur = make([]float64, w*h)
					}
					for i := range blur {
						blur[i] = float64(i%256) / 255
					}
					if shared {
						metalBoxBlur(blur, scratch, w, h, sigma)
					} else {
						referenceMetalBoxBlur(blur, w, h, sigma)
					}
					metalScratchBenchmarkValue = blur[len(blur)-1]
				}
			}
		})
	}
}
