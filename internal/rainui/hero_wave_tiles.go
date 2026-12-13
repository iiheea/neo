package rainui

import (
	"image"
	"math"
)

// Source tiling snaps the recorded origin down to 128 texels, rounds compact
// tile dimensions to 64, and keeps one overlapping border texel on each side.
// tileLimit comes from the viewport's raster policy, independently of paint.
func waveRasterTiles(width, height, scale, scaleY float64, front bool, tileLimit image.Point) (waveRasterSpec, [4]int) {
	if scaleY == 0 {
		scaleY = scale
	}
	spec := waveRasterSpec{width: width, height: height, scale: scale, scaleY: scaleY, front: front,
		extent: image.Pt(int(math.Ceil(float64(float32(math.Round(width))*float32(scale)))), int(math.Ceil(float64(float32(math.Round(height))*float32(scaleY)))))}
	sx, sy := float32(width/420)*float32(scale), float32(height/220)*float32(scaleY)
	_, paintBounds := waveStrokeEdges(front, sx, sy)
	left, top := max(0, paintBounds.Min.X/128*128), max(0, paintBounds.Min.Y/128*128)
	tiling := image.Rect(left, top, spec.extent.X, spec.extent.Y)
	roundUp := func(v, n int) int { return (v + n - 1) / n * n }
	tw, th := min(roundUp(tiling.Dx(), 64), tileLimit.X), min(roundUp(tiling.Dy(), 64), tileLimit.Y)
	if tw < 3 || th < 3 || tiling.Empty() {
		return spec, [4]int{}
	}
	for y := top; ; y += th - 2 {
		for x := left; ; x += tw - 2 {
			spec.tiles = append(spec.tiles, image.Rect(x, y, x+tw, y+th))
			if x+tw >= tiling.Max.X {
				break
			}
		}
		if y+th >= tiling.Max.Y {
			break
		}
	}
	return spec, [4]int{tiling.Min.X, tiling.Min.Y, tiling.Dx(), tiling.Dy()}
}
