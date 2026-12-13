package rainui

import (
	"image"
)

// Native scan conversion for the eight original atlas sample positions.
// Evaluates the same integer edge predicate, once per edge/sample/row; the
// prefix scan then resolves winding. No per-pixel edge traversal is retained.
// Write premultiplied white coverage directly into the final upload format.
// Keep the full original extent and coordinates, including transparent borders.
func waveAtlasScan(edges []waveEdge, bounds image.Rectangle, width, height int) *image.RGBA {
	result := image.NewRGBA(image.Rect(0, 0, width, height))
	wp2, hp2 := 1, 1
	for wp2 < bounds.Dx() {
		wp2 *= 2
	}
	for hp2 < bounds.Dy() {
		hp2 *= 2
	}
	transpose := bounds.Dy() > bounds.Dx()
	if wp2 == hp2 {
		transpose = bounds.Dx() > bounds.Dy()
	}
	// The original atlas actually transposes the path, not only the sample
	// pattern. Its top-left edge ownership must therefore use atlas axes too.
	scanBounds := bounds
	scanWidth, scanHeight := width, height
	if transpose {
		scanBounds = image.Rect(bounds.Min.Y, bounds.Min.X, bounds.Max.Y, bounds.Max.X)
		scanWidth, scanHeight = height, width
	}
	start, end := max(0, scanBounds.Min.X), min(scanWidth, scanBounds.Max.X)
	if start >= end {
		return result
	}
	delta := make([]int, end-start+1)
	counts := make([]uint8, end-start)
	floorDiv := func(a, b int64) int64 {
		q := a / b
		if a%b < 0 {
			q--
		}
		return q
	}
	for y := max(0, scanBounds.Min.Y); y < min(scanHeight, scanBounds.Max.Y); y++ {
		clear(counts)
		for _, sample := range waveMSAASamples {
			clear(delta)
			sx, sy := sample[0], sample[1]
			py := int64((y-scanBounds.Min.Y)*256 + sy*16)
			for _, e := range edges {
				x0, y0, x1, y1 := int64(e.a.x*256), int64(e.a.y*256), int64(e.b.x*256), int64(e.b.y*256)
				if transpose {
					x0, y0 = y0, x0
					x1, y1 = y1, x1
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
				dy := y1 - y0
				numer := (x0-int64(sx*16))*dy + (py-y0)*(x1-x0)
				// Strict crossing excludes a sample exactly on this edge, for
				// either winding direction. Quantized atlas axes determine which
				// adjacent contour owns boundary samples after transposition.
				numer--
				last := int(floorDiv(numer, 256*dy)) + scanBounds.Min.X
				until := min(end, last+1) - start
				if until > 0 {
					delta[0] += sign
					delta[until] -= sign
				}
			}
			winding := 0
			for x := range counts {
				winding += delta[x]
				if winding != 0 {
					counts[x]++
				}
			}
		}
		for x, n := range counts {
			at := y*result.Stride + (start+x)*4
			if transpose {
				at = (start+x)*result.Stride + y*4
			}
			a := uint8((int(n)*255 + 3) / 8)
			pixel := result.Pix[at : at+4]
			pixel[0], pixel[1], pixel[2], pixel[3] = a, a, a, a
		}
	}
	return result
}
