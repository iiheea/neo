package rainui

import (
	"image"
	"math"
)

// Carry the final device-pixel phase into rasterization, then composite the
// cache at an integer origin. This is the same baseline as drawing text at
// its final position and avoids filtering an already antialiased glyph twice.
type textLayerPhase struct{ x, y float64 }

// Keep rounding invariant under integer translations, including negative
// coordinates while scrolling. Match the source glyph rasterizer's origin.
func textPixel(v float64) float64 { return math.Floor(v + .5) }

func cachedTextOrigin(x, y, scale float64) (image.Point, textLayerPhase) {
	px, py := x*scale, y*scale
	ox, oy := math.Floor(px), math.Floor(py)
	return image.Pt(int(ox), int(oy)), textLayerPhase{(px - ox) / scale, (py - oy) / scale}
}
