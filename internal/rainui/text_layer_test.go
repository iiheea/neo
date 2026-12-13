package rainui

import (
	"math"
	"testing"
)

func TestCachedTextKeepsTheFinalDeviceBaseline(t *testing.T) {
	for _, scale := range []float64{1, 1.25, 1.5, 2} {
		for _, x := range []float64{-23.75, 0, 17.5, 63.984375} {
			for _, y := range []float64{-16.25, 0, 80.125, 219.75} {
				origin, phase := cachedTextOrigin(x, y, scale)
				for _, local := range []float64{12, 33, 107, 12 + 19.25, 12 + 38.5} {
					for axis, p := range [][3]float64{{x, float64(origin.X), phase.x}, {y, float64(origin.Y), phase.y}} {
						got := p[1] + math.Floor((local+p[2])*scale+.5)
						want := math.Floor((p[0]+local)*scale + .5)
						if got != want {
							t.Fatalf("DPR %g axis %d: cached baseline %g != direct %g", scale, axis, got, want)
						}
					}
				}
			}
		}
	}
}
