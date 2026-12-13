package rainui

// Analytic-AA construction for the source waves' simple filled stroke
// contours. Adapted from Skia GrTriangulator / GrAATriangulator, Copyright
// Google LLC, BSD-3-Clause (licenses/Skia-BSD-3-Clause.txt). This diagnostic
// handles only these simple source wave contours; it does not implement
// self-intersections, overlap collapse or arbitrary SVG joins.

import (
	"math"
)

func waveQuarter(p wavePoint) wavePoint {
	return wavePoint{float32(math.Floor(float64(p.x*4)+.5)) * .25, float32(math.Floor(float64(p.y*4)+.5)) * .25}
}

func waveLineDistanceSquared(p, a, b wavePoint) float32 {
	u, v := b.sub(a), p.sub(a)
	length, dot := u.lengthSquared(), u.dot(v)
	if dot <= 0 {
		return v.lengthSquared()
	}
	if dot > length {
		return b.sub(p).lengthSquared()
	}
	det := u.cross(v)
	return (det / length) * det
}

func waveLinearContour(quads []waveQuad, sx, sy float32) []wavePoint {
	var contour []wavePoint
	for _, q := range quads {
		for i := range q.p {
			q.p[i].x *= sx
			q.p[i].y *= sy
		}
		if len(contour) == 0 {
			contour = append(contour, waveQuarter(q.p[0]))
		}
		if q.line {
			contour = append(contour, waveQuarter(q.p[2]))
			continue
		}
		a := q.p[2].sub(q.p[1].mul(2)).add(q.p[0])
		b := q.p[1].sub(q.p[0]).mul(2)
		denom := 2 * a.lengthSquared()
		t := float32(0)
		if denom != 0 {
			t = (-a.x*b.x - a.y*b.y) / denom
		}
		n := 1
		u := float32(1)
		for n < 1024 {
			u = 1 / float32(n)
			before, mid, after := waveQuadAt(q.p, t-.5*u), waveQuadAt(q.p, t), waveQuadAt(q.p, t+.5*u)
			if waveLineDistanceSquared(mid, before, after) < .0625 {
				break
			}
			n++
		}
		for j := 1; j <= n; j++ {
			contour = append(contour, waveQuarter(waveQuadAt(q.p, float32(j)*u)))
		}
	}
	if len(contour) > 1 && contour[0] == contour[len(contour)-1] {
		contour = contour[:len(contour)-1]
	}
	return waveSanitizeContour(contour)
}

func waveSanitizeContour(contour []wavePoint) []wavePoint {
	for changed := true; changed; {
		changed = false
		out := make([]wavePoint, 0, len(contour))
		for i, p := range contour {
			prev, next := contour[(i+len(contour)-1)%len(contour)], contour[(i+1)%len(contour)]
			if prev == p || p.sub(prev).cross(next.sub(prev)) == 0 {
				changed = true
				continue
			}
			out = append(out, p)
		}
		contour = out
	}
	return contour
}

type waveLine struct{ a, b, c float64 }

func waveNormalizedLine(p, q wavePoint) waveLine {
	l := waveLine{float64(q.y) - float64(p.y), float64(p.x) - float64(q.x), float64(p.y)*float64(q.x) - float64(p.x)*float64(q.y)}
	length := math.Sqrt(l.a*l.a + l.b*l.b)
	if length != 0 {
		scale := 1 / length
		l.a *= scale
		l.b *= scale
		l.c *= scale
	}
	return l
}
func (l waveLine) intersection(o waveLine) (wavePoint, bool) {
	denom := l.a*o.b - l.b*o.a
	if denom == 0 {
		return wavePoint{}, false
	}
	scale := 1 / denom
	p := wavePoint{float32((l.b*o.c - o.b*l.c) * scale), float32((o.a*l.c - l.a*o.c) * scale)}
	return waveQuarter(p), true
}

func waveContourRamps(contour []wavePoint) (inner, outer []wavePoint) {
	area := float64(0)
	for i, p := range contour {
		q := contour[(i+1)%len(contour)]
		area += float64(p.x)*float64(q.y) - float64(q.x)*float64(p.y)
	}
	lines := make([]waveLine, len(contour))
	for i, p := range contour {
		l := waveNormalizedLine(p, contour[(i+1)%len(contour)])
		if area > 0 {
			l.a = -l.a
			l.b = -l.b
			l.c = -l.c
		}
		lines[i] = l
	}
	for i, p := range contour {
		a, b := lines[(i+len(lines)-1)%len(lines)], lines[i]
		a.c -= .5
		b.c -= .5
		inn, ok1 := a.intersection(b)
		a, b = lines[(i+len(lines)-1)%len(lines)], lines[i]
		a.c += .5
		b.c += .5
		ext, ok2 := a.intersection(b)
		if !ok1 || !ok2 {
			l := lines[i]
			inn = wavePoint{p.x + float32(l.a*.5), p.y + float32(l.b*.5)}
			ext = wavePoint{p.x - float32(l.a*.5), p.y - float32(l.b*.5)}
		}
		inner = append(inner, inn)
		outer = append(outer, ext)
	}
	return
}

func waveStrokeRamps(front bool, width, height, dpr float64) ([]wavePoint, []wavePoint) {
	sx, sy := float32(width/420)*float32(dpr), float32(height/220)*float32(dpr)
	return waveStrokeRampsAtScale(front, sx, sy)
}
func waveStrokeRampsAtScale(front bool, sx, sy float32) ([]wavePoint, []wavePoint) {
	contour := waveLinearContour(waveStrokeOutline(front, max(sx, sy)), sx, sy)
	return waveContourRamps(contour)
}

func waveFillRamps(front bool, width, height, dpr float64) ([]wavePoint, []wavePoint) {
	sx, sy := float32(width/420)*float32(dpr), float32(height/220)*float32(dpr)
	return waveFillRampsAtScale(front, sx, sy)
}
func waveFillRampsAtScale(front bool, sx, sy float32) ([]wavePoint, []wavePoint) {
	curves := waveSourceCurves(front)
	for i := range curves {
		for j := range curves[i] {
			curves[i][j].x *= sx
			curves[i][j].y *= sy
		}
	}
	contour := []wavePoint{waveQuarter(curves[0][0])}
	var linearize func([4]wavePoint, int)
	linearize = func(c [4]wavePoint, pointsLeft int) {
		d1, d2 := waveLineDistanceSquared(c[1], c[0], c[3]), waveLineDistanceSquared(c[2], c[0], c[3])
		if pointsLeft < 2 || d1 < .0625 && d2 < .0625 {
			contour = append(contour, waveQuarter(c[3]))
			return
		}
		mid := func(p, q wavePoint) wavePoint { return p.mul(.5).add(q.mul(.5)) }
		a, b, cc := mid(c[0], c[1]), mid(c[1], c[2]), mid(c[2], c[3])
		d, e := mid(a, b), mid(b, cc)
		f := mid(d, e)
		linearize([4]wavePoint{c[0], a, d, f}, pointsLeft/2)
		linearize([4]wavePoint{f, e, cc, c[3]}, pointsLeft/2)
	}
	for _, c := range curves {
		linearize(c, 1024)
	}
	contour = append(contour, waveQuarter(wavePoint{420 * sx, 220 * sy}), waveQuarter(wavePoint{420 * sx, 0}))
	contour = waveSanitizeContour(contour)
	inner, outer := waveContourRamps(contour)
	return inner, outer
}
