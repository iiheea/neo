package rainui

import (
	"math"
	"rain/internal/kernel"
	"testing"
	"time"
)

func TestTrafficPlotUsesCardBoundsWithoutMinimumOverflow(t *testing.T) {
	for _, height := range []float64{146.25, 184, 240, 340} {
		for _, extra := range []float64{0, 14, 28, 70} {
			box := rect{280, 57.25, 200, height}
			plot := trafficPlotRect(box, extra)
			if plot.w <= 0 || plot.h < 0 {
				t.Fatal("invalid plot")
			}
			if plot.h > 0 && plot.y+plot.h > box.y+box.h-12+.001 {
				t.Fatal("forced plot height crosses card bottom")
			}
		}
	}
}

func TestTrafficSpikeStrokeAndEndpointHavePaintMarginAtEachDPI(t *testing.T) {
	now := time.Now()
	var points []kernel.TrafficPoint
	for i := range 65 {
		value := 0.0
		if i == 14 || i == 35 || i == 64 {
			value = 1 << 40
		}
		points = append(points, kernel.TrafficPoint{At: now.Add(time.Duration(i-64) * time.Second), Up: value, Down: value, Gap: i == 0})
	}
	for _, scale := range []float64{1, 1.25, 1.5, 2} {
		for _, height := range []float64{1, 6, 12, 20, 48, 62, 146} {
			for _, p := range sparkPoints(points, 0, 240, height) {
				y := (p.y + trafficPaintMargin) * scale
				bottom := (height + 2*trafficPaintMargin) * scale
				if y-4*scale < 0 || y+4*scale > bottom || math.IsNaN(y) || math.IsInf(y, 0) {
					t.Fatalf("DPI %g height%g painted stroke or point clipped at y=%g", scale, height, y)
				}
			}
		}
	}
}
