package rainui

import (
	"fmt"
	"github.com/hajimehoshi/ebiten/v2"
	"math"
)

// Actual compiled GPU output: sample full and short bars at matching absolute
// heights, independently of the CPU chart-height calculation.
func (v *visualCheck) checkUsageHeatRamp(g *Game) {
	// Keep both target sizes integral at every supported DPI, so equal
	// physical pixel centres represent equal absolute data heights.
	const width, height = 16.0, 192.0
	full := ebiten.NewImage(int(width*g.scale), int(height*g.scale))
	defer full.Dispose()
	short := ebiten.NewImage(int(width*g.scale), int(height/2*g.scale))
	defer short.Dispose()
	paint := func(image *ebiten.Image, h float64) {
		g.quad(image, rect{0, 0, width, h}, g.usageShader, g.usageImages(), map[string]any{"Size": []float32{float32(width * g.scale), float32(h * g.scale)}, "ChartHeight": float32(height * g.scale), "Highlight": float32(0)})
	}
	paint(full, height)
	paint(short, height/2)
	a, b := make([]byte, full.Bounds().Dx()*full.Bounds().Dy()*4), make([]byte, short.Bounds().Dx()*short.Bounds().Dy()*4)
	full.ReadPixels(a)
	short.ReadPixels(b)
	w := full.Bounds().Dx()
	x := w / 2
	for y := 3; y < short.Bounds().Dy()-3; y++ {
		ia := ((y+full.Bounds().Dy()-short.Bounds().Dy())*w + x) * 4
		ib := (y*w + x) * 4
		for c := 0; c < 3; c++ {
			if math.Abs(float64(a[ia+c])-float64(b[ib+c])) > 1 {
				v.failures = append(v.failures, "usage ramp stretched into each short bar")
				return
			}
		}
	}
	for y := 4; y < full.Bounds().Dy()-4; y++ {
		at := (y*w + x) * 4
		prev := ((y-1)*w + x) * 4
		for c := 0; c < 3; c++ {
			if math.Abs(float64(a[at+c])-float64(a[prev+c])) > 24 {
				v.failures = append(v.failures, fmt.Sprintf("usage color discontinuity at row %d", y))
				return
			}
		}
	}
	for _, point := range []struct {
		gb  float64
		rgb [3]float64
	}{{20, [3]float64{26, 109, 247}}, {40, [3]float64{255, 196, 24}}, {60, [3]float64{238, 57, 59}}} {
		y := int((1 - point.gb/60) * height * g.scale)
		at := (y*w + x) * 4
		for c := 0; c < 3; c++ {
			if math.Abs(float64(a[at+c])-point.rgb[c]) > 10 {
				v.failures = append(v.failures, fmt.Sprintf("usage color anchor %.0f GB differs: %v", point.gb, a[at:at+4]))
				break
			}
		}
	}
}
