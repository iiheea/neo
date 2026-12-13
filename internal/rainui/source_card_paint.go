package rainui

import (
	"math"

	"github.com/hajimehoshi/ebiten/v2"
)

// The original CSS paints the axis-aligned border box at independently rounded
// edges before applying the device scale. Keep hit/layout rectangles unchanged.
// This paints only the solid lg-glass-bg layer, not nested subscription cards,
// borders, shadows, text, blur or animated content.
func (g *Game) paintSourceCardBackground(dst *ebiten.Image, r rect, radius float64, tint []float32) {
	left, top := math.Round(r.x), math.Round(r.y)
	right, bottom := math.Round(r.x+r.w), math.Round(r.y+r.h)
	if right <= left || bottom <= top {
		return
	}
	s := float32(g.scale)
	size := []float32{float32(right-left) * s, float32(bottom-top) * s}
	x, y := float32(left)*s, float32(top)*s
	ix, iy := int(math.Floor(float64(x))), int(math.Floor(float64(y)))
	offset := []float32{x - float32(ix), y - float32(iy)}
	rw, rh := int(math.Ceil(float64(size[0]))), int(math.Ceil(float64(size[1])))
	w, h := int(math.Ceil(float64(offset[0]+float32(rw)))), int(math.Ceil(float64(offset[1]+float32(rh))))
	// imageDstOrigin is the current image/subimage's texture origin. Converting
	// from absolute app pixels here also preserves clipped/nonzero-bound layers.
	origin := dst.Bounds().Min
	g.quad(dst, rect{float64(ix) / g.scale, float64(iy) / g.scale, float64(w) / g.scale, float64(h) / g.scale}, g.sourceCardPaintShader, [4]*ebiten.Image{}, map[string]any{
		"TargetOrigin": []float32{float32(ix - origin.X), float32(iy - origin.Y)},
		"Offset":       offset, "ShapeSize": size,
		"RasterSize":  []float32{float32(rw), float32(rh)},
		"BackingSize": []float32{float32((rw + 63) / 64 * 64), float32((rh + 63) / 64 * 64)},
		"Radius":      float32(radius) * s, "Tint": tint,
	})
}
