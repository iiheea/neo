package rainui

// The Canvas oval coverage mesh/formulas are adapted from Skia
// src/gpu/ganesh/ops/FillRRectOp.cpp, Copyright 2018 Google LLC.
// BSD-3-Clause; see licenses/Skia-BSD-3-Clause.txt. This is a native Go/Kage
// adaptation, not a dependency on a browser or a Skia runtime.
import (
	"github.com/hajimehoshi/ebiten/v2"
	"math"
)

// Skia's constexpr expression rounds Root2Over2 and then its sum with 1
// as float before division. A single final cast selects the adjacent float.
const octoOffset float32 = 1 / float32(1+float32(0.7071067811865476))

// corner.xy, radius outset.xy, AA outset.xy, coverage, linear coverage.
var ovalCoverageVertices = [...][8]float32{
	{-1, +1, 0, -1, +1, 0, 1, 1},
	{-1, -1, 0, +1, +1, 0, 1, 1},
	{-1, -1, +1, 0, 0, +1, 1, 1},
	{+1, -1, -1, 0, 0, +1, 1, 1},
	{+1, -1, 0, +1, -1, 0, 1, 1},
	{+1, +1, 0, -1, -1, 0, 1, 1},
	{+1, +1, -1, 0, 0, -1, 1, 1},
	{-1, +1, +1, 0, 0, -1, 1, 1},
	{-1, +1, 0, -1, -1, 0, 0, 1},
	{-1, -1, 0, +1, -1, 0, 0, 1},
	{-1, -1, +1, 0, 0, -1, 0, 1},
	{+1, -1, -1, 0, 0, -1, 0, 1},
	{+1, -1, 0, +1, +1, 0, 0, 1},
	{+1, +1, 0, -1, +1, 0, 0, 1},
	{+1, +1, -1, 0, 0, +1, 0, 1},
	{-1, +1, +1, 0, 0, +1, 0, 1},
	{-1, -1, 0, +1, -1, 0, 0, 0},
	{-1, -1, 0, +1, +1, 0, 1, 0},
	{-1, -1, +1, 0, 0, +1, 1, 0},
	{-1, -1, +1, 0, 0, -1, 0, 0},
	{-1, -1, +octoOffset, 0, -1, -1, 0, 0},
	{-1, -1, 0, +octoOffset, -1, -1, 0, 0},
	{+1, -1, -1, 0, 0, -1, 0, 0},
	{+1, -1, -1, 0, 0, +1, 1, 0},
	{+1, -1, 0, +1, -1, 0, 1, 0},
	{+1, -1, 0, +1, +1, 0, 0, 0},
	{+1, -1, 0, +octoOffset, +1, -1, 0, 0},
	{+1, -1, -octoOffset, 0, +1, -1, 0, 0},
	{+1, +1, 0, -1, +1, 0, 0, 0},
	{+1, +1, 0, -1, -1, 0, 1, 0},
	{+1, +1, -1, 0, 0, -1, 1, 0},
	{+1, +1, -1, 0, 0, +1, 0, 0},
	{+1, +1, -octoOffset, 0, +1, +1, 0, 0},
	{+1, +1, 0, -octoOffset, +1, +1, 0, 0},
	{-1, +1, +1, 0, 0, +1, 0, 0},
	{-1, +1, +1, 0, 0, -1, 1, 0},
	{-1, +1, 0, -1, +1, 0, 1, 0},
	{-1, +1, 0, -1, -1, 0, 0, 0},
	{-1, +1, 0, -octoOffset, -1, +1, 0, 0},
	{-1, +1, +octoOffset, 0, -1, +1, 0, 0},
}

var ovalCoverageIndices = [...]uint32{
	0, 1, 7, 1, 2, 7, 7, 2, 6, 2, 3, 6, 6, 3, 5, 3, 4, 5,
	0, 1, 8, 1, 9, 8, 2, 3, 10, 3, 11, 10,
	4, 5, 12, 5, 13, 12, 6, 7, 14, 7, 15, 14,
	16, 17, 21, 17, 21, 18, 21, 18, 20, 18, 20, 19,
	22, 23, 27, 23, 27, 24, 27, 24, 26, 24, 26, 25,
	28, 29, 33, 29, 33, 30, 33, 30, 32, 30, 32, 31,
	34, 35, 39, 35, 39, 36, 39, 36, 38, 36, 38, 37,
}

var circleCoverageIndices = [...]uint32{0, 1, 8, 1, 2, 8, 2, 3, 8, 3, 4, 8, 4, 5, 8, 5, 6, 8, 6, 7, 8, 7, 0, 8}
var circleCoverageVertices = [...][2]float32{
	{-.41421356237, -1}, {.41421356237, -1}, {1, -.41421356237}, {1, .41421356237},
	{.41421356237, 1}, {-.41421356237, 1}, {-1, .41421356237}, {-1, -.41421356237}, {0, 0},
}

func abs32(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}

// Canvas casts arc arguments to SkScalar before building its bounding rect.
// Rounding x +/- radius in double instead changes which drawing path is used.
// transform maps Canvas-local coordinates to this native draw surface.
func appendCanvasOval(vertices []ebiten.Vertex, indices []uint32, x, y, radius, scale, tx, ty float32, color [4]float32) ([]ebiten.Vertex, []uint32) {
	l, t, r, b := x-radius, y-radius, x+radius, y+radius
	w, h := r-l, b-t
	sx, sy := w*.5*scale, h*.5*scale
	cx, cy := (l+r)*.5*scale+tx, (t+b)*.5*scale+ty
	base := uint32(len(vertices))
	// Skia's narrow VertexColor stores normalized premultiplied RGBA8.
	for i := range color {
		color[i] = float32(math.Round(float64(color[i]*255))) / 255
	}
	vertex := ebiten.Vertex{ColorR: color[0], ColorG: color[1], ColorB: color[2], ColorA: color[3]}
	if w == h {
		outer := sx + .5
		// CircleOp constructs its device bounds, then recovers the mesh's
		// center and half-width from those float32 edges. Keep that rounding;
		// using outer directly changes coverage at subpixel circle edges.
		left, top, right, bottom := cx-outer, cy-outer, cx+outer, cy+outer
		cx, cy = (left+right)*.5, (top+bottom)*.5
		halfWidth := (right - left) * .5
		for _, p := range circleCoverageVertices {
			v := vertex
			v.DstX, v.DstY = cx+p[0]*halfWidth, cy+p[1]*halfWidth
			v.Custom0, v.Custom1, v.Custom2 = p[0], p[1], outer
			vertices = append(vertices, v)
		}
		for _, i := range circleCoverageIndices {
			indices = append(indices, base+i)
		}
		return vertices, indices
	}
	// Axis-aligned oval specialization of FillRRectOp's vertex stage. The
	// original mesh, tiny-radius demotion, AA inset and arc interpolation are
	// retained; a circle SDF over a square does not reproduce this coverage.
	px, py := 1/sx, 1/sy
	ax, ay := px*.5, py*.5
	for _, a := range ovalCoverageVertices {
		cornerX, cornerY, outX, outY := a[0], a[1], a[2], a[3]
		dirX, dirY, coverage, linear := a[4], a[5], a[6], a[7]
		rx, ry := float32(1), float32(1)
		multiplier := float32(1)
		if ax > 1 || ay > 1 {
			cornerX, cornerY = max(1, ax)*cornerX, max(1, ay)*cornerY
			multiplier = 1 / (max(ax, 1) * max(ay, 1))
			rx, ry = 0, 0
		}
		if rx < ax*1.5 || ry < ay*1.5 {
			rx, ry = 0, 0
			dirX, dirY = a[0], a[1]
			if coverage > .5 {
				dirX, dirY = -dirX, -dirY
			}
			linear = 1
		} else {
			rx = min(max(rx, px*1.5), 2-px*1.5)
			ry = min(max(ry, py*1.5), 2-py*1.5)
			rx -= max(px*.0625-(2-rx-rx), 0) * .5
			ry -= max(py*.0625-(2-ry-ry), 0) * .5
		}
		aaX, aaY := dirX*ax, dirY*ay
		vx, vy := cornerX+outX*rx+aaX, cornerY+outY*ry+aaY
		if coverage > .5 {
			if dirX != 0 && vx*cornerX < 0 {
				back := abs32(vx)
				vx = 0
				vy += back * a[1] * py / px
				coverage = (coverage-.5)*abs32(cornerX)/(abs32(cornerX)+back) + .5
			}
			if dirY != 0 && vy*cornerY < 0 {
				back := abs32(vy)
				vy = 0
				vx += back * a[0] * px / py
				coverage = (coverage-.5)*abs32(cornerY)/(abs32(cornerY)+back) + .5
			}
		}
		v := vertex
		v.DstX, v.DstY, v.Custom3 = vx*sx+cx, vy*sy+cy, 1
		if linear != 0 {
			v.Custom1 = coverage * multiplier
		} else {
			v.Custom0 = 2 - abs32(outX) + aaX/rx*cornerX
			v.Custom1 = 1 - abs32(outY) + aaY/ry*cornerY
		}
		vertices = append(vertices, v)
	}
	for _, i := range ovalCoverageIndices {
		indices = append(indices, base+i)
	}
	return vertices, indices
}
