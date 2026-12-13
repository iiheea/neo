package rainui

// Independent diagnostic raster; never used as a product cache builder.
import (
	"image"
	"math"
)

func waveRasterTriangle(coverage []float64, width, height int, q [3]wavePoint, alpha [3]float64) {
	a, b, c := q[0], q[1], q[2]
	left, top := max(0, int(math.Floor(float64(min(a.x, b.x, c.x))))), max(0, int(math.Floor(float64(min(a.y, b.y, c.y)))))
	right, bottom := min(width, int(math.Ceil(float64(max(a.x, b.x, c.x))))), min(height, int(math.Ceil(float64(max(a.y, b.y, c.y)))))
	denom := float64((b.y-c.y)*(a.x-c.x) + (c.x-b.x)*(a.y-c.y))
	if denom == 0 {
		return
	}
	for y := top; y < bottom; y++ {
		for x := left; x < right; x++ {
			px, py := float64(x)+.5, float64(y)+.5
			u := (float64(b.y-c.y)*(px-float64(c.x)) + float64(c.x-b.x)*(py-float64(c.y))) / denom
			v := (float64(c.y-a.y)*(px-float64(c.x)) + float64(a.x-c.x)*(py-float64(c.y))) / denom
			// Evaluate all three edge determinants independently. Deriving the
			// last weight by subtraction can move an exact binary coverage below
			// its 12-bit storage boundary.
			w := (float64(a.y-b.y)*(px-float64(b.x)) + float64(b.x-a.x)*(py-float64(b.y))) / denom
			if u >= 0 && v >= 0 && w >= 0 {
				at := y*width + x
				coverage[at] = max(coverage[at], u*alpha[0]+v*alpha[1]+w*alpha[2])
			}
		}
	}
}

func waveStrokeCoverage(front bool, width, height, dpr float64) *image.Alpha {
	inner, outer := waveStrokeRamps(front, width, height, dpr)
	return waveCoverageRaster(inner, outer, width, height, dpr)
}

func waveCoverageValues(inner, outer []wavePoint, width, height, dpr float64) ([]float64, int, int) {
	w, h := int(math.Ceil(math.Ceil(width)*dpr)), int(math.Ceil(math.Floor(height)*dpr))
	coverage := make([]float64, w*h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			px, py := float64(x)+.5, float64(y)+.5
			winding := 0
			for i, a := range inner {
				b := inner[(i+1)%len(inner)]
				dy := float64(b.y - a.y)
				if dy == 0 {
					continue
				}
				t := (py - float64(a.y)) / dy
				if py >= float64(min(a.y, b.y)) && py < float64(max(a.y, b.y)) && float64(a.x)+t*float64(b.x-a.x) >= px {
					if dy > 0 {
						winding++
					} else {
						winding--
					}
				}
			}
			if winding != 0 {
				coverage[y*w+x] = 1
			}
		}
	}
	left, top, right, bottom := inner[0].x, inner[0].y, inner[0].x, inner[0].y
	for _, p := range inner {
		left = min(left, p.x)
		top = min(top, p.y)
		right = max(right, p.x)
		bottom = max(bottom, p.y)
	}
	horizontal := right-left > bottom-top
	for i := range inner {
		j := (i + 1) % len(inner)
		a, b := i, j
		reverse := outer[a].y > outer[b].y || outer[a].y == outer[b].y && outer[a].x > outer[b].x
		if horizontal {
			reverse = outer[a].x > outer[b].x || outer[a].x == outer[b].x && outer[a].y < outer[b].y
		}
		if reverse {
			a, b = b, a
		}
		waveRasterTriangle(coverage, w, h, [3]wavePoint{outer[a], outer[b], inner[b]}, [3]float64{0, 0, 1})
		waveRasterTriangle(coverage, w, h, [3]wavePoint{outer[a], inner[b], inner[a]}, [3]float64{0, 1, 1})
	}
	return coverage, w, h
}

func waveCoverageRaster(inner, outer []wavePoint, width, height, dpr float64) *image.Alpha {
	coverage, w, h := waveCoverageValues(inner, outer, width, height, dpr)
	out := image.NewAlpha(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			a := min(1, max(0, coverage[y*w+x]))
			a *= min(1, max(0, math.Ceil(width)*dpr-float64(x))) * min(1, max(0, math.Floor(height)*dpr-float64(y)))
			out.Pix[y*w+x] = uint8(max(0, math.Ceil(math.Floor(a*4096)/4096*255-.5)))
		}
	}
	return out
}

func waveFillCoverage(front bool, width, height, dpr float64) *image.Alpha {
	inner, outer := waveFillRamps(front, width, height, dpr)
	return waveCoverageRaster(inner, outer, width, height, dpr)
}
