package rainui

// Brute-force independent predicate evaluation; never in product rendering.
import (
	"image"
	"math"
)

func waveStrokeMSAA(front bool, width, height float64, dpr float64) *image.Alpha {
	coverage, w, h := waveStrokeMSAAValues(front, width, height, dpr)
	out := image.NewAlpha(image.Rect(0, 0, w, h))
	for i, alpha := range coverage {
		out.Pix[i] = uint8(max(0, math.Ceil(math.Floor(float64(alpha)*4096)/4096*255-.5)))
	}
	return out
}

func waveStrokeMSAAValues(front bool, width, height float64, dpr float64) ([]float32, int, int) {
	sx, sy := float32(width/420)*float32(dpr), float32(height/220)*float32(dpr)
	edges, bounds := waveStrokeEdges(front, sx, sy)
	return waveMSAAEdgeValues(edges, bounds, width, height, dpr)
}

func waveMSAAEdgeValues(edges []waveEdge, bounds image.Rectangle, width, height, dpr float64) ([]float32, int, int) {
	wp2, hp2 := 1, 1
	for wp2 < bounds.Dx() {
		wp2 *= 2
	}
	for hp2 < bounds.Dy() {
		hp2 *= 2
	}
	transposed := bounds.Dy() > bounds.Dx()
	if wp2 == hp2 {
		transposed = bounds.Dx() > bounds.Dy()
	}
	w, h := int(math.Ceil(math.Ceil(width)*dpr)), int(math.Ceil(math.Floor(height)*dpr))
	out := make([]float32, w*h)
	for y := max(0, bounds.Min.Y); y < min(h, bounds.Max.Y); y++ {
		for x := max(0, bounds.Min.X); x < min(w, bounds.Max.X); x++ {
			covered := 0
			for _, sample := range waveMSAASamples {
				sx, sy := sample[0], sample[1]
				if transposed {
					sx, sy = sy, sx
				}
				px, py := int64((x-bounds.Min.X)*256+sx*16), int64((y-bounds.Min.Y)*256+sy*16)
				if transposed {
					px, py = py, px
				}
				winding := 0
				for _, e := range edges {
					x0, y0, x1, y1 := int64(e.a.x*256), int64(e.a.y*256), int64(e.b.x*256), int64(e.b.y*256)
					if transposed {
						x0, y0, x1, y1 = y0, x0, y1, x1
					}
					if y0 == y1 {
						continue
					}
					sign := 1
					if y0 > y1 {
						x0, x1 = x1, x0
						y0, y1 = y1, y0
						sign = -1
					}
					if py < y0 || py >= y1 {
						continue
					}
					determinant := (x0-px)*(y1-y0) + (py-y0)*(x1-x0)
					if determinant > 0 {
						winding += sign
					}
				}
				if winding != 0 {
					covered++
				}
			}
			alpha := float64((covered*255 + 3) / 8)
			alpha *= min(1, max(0, math.Ceil(width)*dpr-float64(x))) * min(1, max(0, math.Floor(height)*dpr-float64(y)))
			// Fragment output conversion at a fractional viewport edge is an
			// RGBA8 store; retain the source adapter's lower-halfway rule.
			out[y*w+x] = float32(alpha / 255)
		}
	}
	return out, w, h
}

func waveFillMSAA(front bool, width, height, dpr float64) *image.Alpha {
	edges, bounds := waveFillEdges(front, float32(width/420)*float32(dpr), float32(height/220)*float32(dpr))
	coverage, w, h := waveMSAAEdgeValues(edges, bounds, width, height, dpr)
	out := image.NewAlpha(image.Rect(0, 0, w, h))
	for i, a := range coverage {
		out.Pix[i] = uint8(max(0, math.Ceil(math.Floor(float64(a)*4096)/4096*255-.5)))
	}
	return out
}
