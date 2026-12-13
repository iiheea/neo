package rainui

// Development-only generalization of the existing Skia FillRRectOp coverage
// mesh in canvas_oval.go (Skia BSD-3-Clause, licenses/Skia-BSD-3-Clause.txt).
// This candidate is selected only by cmd/surfacecheck. No product caller uses it.
import (
	"math"

	"github.com/hajimehoshi/ebiten/v2"
)

func (g *Game) paintSurfaceMeshCandidate(dst *ebiten.Image, r rect, radius float64, tint []float32) {
	l, t, right, bottom := float32(r.x), float32(r.y), float32(r.x+r.w), float32(r.y+r.h)
	scale := float32(g.scale)
	localSX, localSY := (right-l)*.5, (bottom-t)*.5
	sx, sy := localSX*scale, localSY*scale
	cx, cy := (l+right)*.5*scale, (t+bottom)*.5*scale
	px, py := 1/sx, 1/sy
	ax, ay := px*.5, py*.5
	baseRX, baseRY := float32(radius)/localSX, float32(radius)/localSY
	premult := [4]float32{tint[0] * tint[3], tint[1] * tint[3], tint[2] * tint[3], tint[3]}
	for i := range premult {
		premult[i] = float32(math.Round(float64(premult[i]*255))) / 255
	}
	vertex := ebiten.Vertex{ColorR: premult[0], ColorG: premult[1], ColorB: premult[2], ColorA: premult[3]}
	vertices := make([]ebiten.Vertex, 0, len(ovalCoverageVertices))
	for _, a := range ovalCoverageVertices {
		cornerX, cornerY, outX, outY := a[0], a[1], a[2], a[3]
		dirX, dirY, coverage, linear := a[4], a[5], a[6], a[7]
		rx, ry := baseRX, baseRY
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
	dst.DrawTrianglesShader32(vertices, ovalCoverageIndices[:], g.dotShader, nil)
}
