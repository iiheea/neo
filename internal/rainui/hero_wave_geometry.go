package rainui

// The wave's cubic-to-quadratic stroke construction follows Skia SkStroke.cpp
// and SkGeometry.cpp. Copyright Google LLC / The Android Open Source Project.
// BSD-3-Clause, see licenses/Skia-BSD-3-Clause.txt. This is native Go geometry;
// it does not load a Skia library or browser. Its raster construction
// is shared by the native cache builder and independent diagnostic checks.

import (
	"image"
	"math"
)

type wavePoint struct{ x, y float32 }

func (p wavePoint) add(q wavePoint) wavePoint { return wavePoint{p.x + q.x, p.y + q.y} }
func (p wavePoint) sub(q wavePoint) wavePoint { return wavePoint{p.x - q.x, p.y - q.y} }
func (p wavePoint) mul(v float32) wavePoint   { return wavePoint{p.x * v, p.y * v} }
func (p wavePoint) dot(q wavePoint) float32   { return p.x*q.x + p.y*q.y }
func (p wavePoint) cross(q wavePoint) float32 { return p.x*q.y - p.y*q.x }
func (p wavePoint) lengthSquared() float32    { return p.dot(p) }

func waveUnitRoots(a, b, c float32) []float32 {
	var roots []float32
	divide := func(n, d float64) {
		if n < 0 {
			n, d = -n, -d
		}
		if d == 0 || n == 0 || n >= d {
			return
		}
		r := float32(n / d)
		if r > 0 && r < 1 {
			roots = append(roots, r)
		}
	}
	if a == 0 {
		divide(float64(-c), float64(b))
		return roots
	}
	d := float64(b)*float64(b) - 4*float64(a)*float64(c)
	if d < 0 {
		return nil
	}
	r := float32(math.Sqrt(d))
	q := -(b + r) / 2
	if b < 0 {
		q = -(b - r) / 2
	}
	divide(float64(q), float64(a))
	divide(float64(c), float64(q))
	if len(roots) == 2 {
		if roots[0] > roots[1] {
			roots[0], roots[1] = roots[1], roots[0]
		}
		if roots[0] == roots[1] {
			roots = roots[:1]
		}
	}
	return roots
}

func waveCubicCoefficients(c [4]wavePoint) (a, b, cc wavePoint) {
	a = c[3].add(c[1].sub(c[2]).mul(3)).sub(c[0])
	b = c[2].sub(c[1].mul(2)).add(c[0])
	cc = c[1].sub(c[0])
	return
}

func waveCubicAt(c [4]wavePoint, t float32) (position, tangent wavePoint) {
	a, b, cc := waveCubicCoefficients(c)
	position = a.mul(t).add(b.mul(3)).mul(t).add(cc.mul(3)).mul(t).add(c[0])
	tangent = a.mul(t).add(b.mul(2)).mul(t).add(cc)
	return
}

func waveInflections(c [4]wavePoint) []float32 {
	a, b, cc := waveCubicCoefficients(c)
	return waveUnitRoots(b.cross(a), cc.cross(a), cc.cross(b))
}

// Normalization intentionally computes squared length and sqrt in double,
// then rounds both normalized components once, as the source SkPoint does.
func waveSetLength(p wavePoint, length float32) wavePoint {
	mag := math.Sqrt(float64(p.x)*float64(p.x) + float64(p.y)*float64(p.y))
	if mag == 0 || math.IsInf(mag, 0) || math.IsNaN(mag) {
		return wavePoint{length, 0}
	}
	scale := float64(length) / mag
	return wavePoint{float32(float64(p.x) * scale), float32(float64(p.y) * scale)}
}

type waveQuad struct {
	p    [3]wavePoint
	line bool
}

func waveQuadAt(q [3]wavePoint, t float32) wavePoint {
	a := q[0].sub(q[1].mul(2)).add(q[2])
	b := q[1].sub(q[0]).mul(2)
	return a.mul(t).add(b).mul(t).add(q[0])
}

func waveDistanceToTangent(p, start, tangent wavePoint) float32 {
	t := tangent.dot(p.sub(start)) / tangent.lengthSquared()
	if t >= 0 && t <= 1 {
		return p.sub(start.add(tangent.mul(t))).lengthSquared()
	}
	return p.sub(start).lengthSquared()
}

type waveStroke struct {
	radius, tolerance, side float32
	quads                   []waveQuad
}

func (s *waveStroke) ray(c [4]wavePoint, t float32) (on, tangent, center wavePoint) {
	center, tangent = waveCubicAt(c, t)
	tangent = waveSetLength(tangent, s.radius)
	on = wavePoint{center.x + s.side*tangent.y, center.y - s.side*tangent.x}
	return
}

func (s *waveStroke) intersect(start, end, tangentStart, tangentEnd wavePoint) (control wavePoint, result int, opposite bool) {
	denom := tangentStart.cross(tangentEnd)
	if denom == 0 {
		return control, 0, tangentStart.dot(tangentEnd) < 0
	}
	delta := start.sub(end)
	na, nb := tangentEnd.cross(delta), tangentStart.cross(delta)
	if (na >= 0) == (nb >= 0) {
		d1 := waveDistanceToTangent(start, end, tangentEnd)
		d2 := waveDistanceToTangent(end, start, tangentStart)
		if max(d1, d2) <= s.tolerance*s.tolerance {
			return control, 0, false
		}
		return control, -1, false
	}
	na /= denom
	if na <= na-1 {
		return control, 0, tangentStart.dot(tangentEnd) < 0
	}
	return start.add(tangentStart.mul(na)), 1, false
}

func waveSharpAngle(q [3]wavePoint) bool {
	smaller, larger := q[1].sub(q[0]), q[1].sub(q[2])
	sl, ll := smaller.lengthSquared(), larger.lengthSquared()
	if sl > ll {
		smaller, larger, ll = larger, smaller, sl
	}
	if sl == 0 || ll == 0 {
		return false
	}
	return waveSetLength(smaller, ll).dot(larger) > 0
}

func (s *waveStroke) closeEnough(q [3]wavePoint, near, center wavePoint) bool {
	mid := waveQuadAt(q, .5)
	if near.sub(mid).lengthSquared() <= s.tolerance*s.tolerance {
		return !waveSharpAngle(q)
	}
	if near.x+s.tolerance < min(q[0].x, q[1].x, q[2].x) || near.x-s.tolerance > max(q[0].x, q[1].x, q[2].x) ||
		near.y+s.tolerance < min(q[0].y, q[1].y, q[2].y) || near.y-s.tolerance > max(q[0].y, q[1].y, q[2].y) {
		return false
	}
	v := center.sub(near)
	r0, r1, r2 := v.cross(q[0].sub(near)), v.cross(q[1].sub(near)), v.cross(q[2].sub(near))
	a, b := r2, r1
	a += r0 - 2*b
	b -= r0
	roots := waveUnitRoots(a, 2*b, r0)
	if len(roots) != 1 {
		return false
	}
	t := roots[0]
	error := s.tolerance * (1 - abs32(t-.5)*2)
	return near.sub(waveQuadAt(q, t)).lengthSquared() <= error*error && !waveSharpAngle(q)
}

func (s *waveStroke) cubic(c [4]wavePoint, start, end float32, depth int) {
	onStart, tangentStart, _ := s.ray(c, start)
	onEnd, tangentEnd, _ := s.ray(c, end)
	control, result, opposite := s.intersect(onStart, onEnd, tangentStart, tangentEnd)
	mid := (start + end) * .5
	q := [3]wavePoint{onStart, control, onEnd}
	near, _, center := s.ray(c, mid)
	if result == 0 && !opposite {
		s.quads = append(s.quads, waveQuad{p: q, line: true})
		return
	}
	if result == 1 && s.closeEnough(q, near, center) {
		s.quads = append(s.quads, waveQuad{p: q})
		return
	}
	if depth >= 24 || mid <= start || mid >= end {
		s.quads = append(s.quads, waveQuad{p: q, line: true})
		return
	}
	s.cubic(c, start, mid, depth+1)
	s.cubic(c, mid, end, depth+1)
}

func waveSourceCurves(front bool) [2][4]wavePoint {
	if front {
		return [2][4]wavePoint{{{214, 0}, {156, 56}, {244, 118}, {182, 176}}, {{182, 176}, {158, 198}, {172, 212}, {192, 220}}}
	}
	return [2][4]wavePoint{{{180, 0}, {120, 52}, {210, 114}, {148, 172}}, {{148, 172}, {124, 194}, {140, 210}, {162, 220}}}
}

// The two source waves have nearly parallel tangents at their cubic junction,
// no cusps and butt caps. This constructor is intentionally scoped to that path;
// it is not advertised as a general SVG join/cap/path-effect implementation.
func waveStrokeOutline(front bool, resScale float32) []waveQuad {
	curves := waveSourceCurves(front)
	radius := float32(.7)
	if front {
		radius = .6
	}
	if resScale <= 0 {
		resScale = 1
	}
	s := waveStroke{radius: radius, tolerance: 1 / (resScale * 4)}
	var sides [2][]waveQuad
	for i, side := range []float32{1, -1} {
		s.side = side
		s.quads = nil
		for _, c := range curves {
			first := len(s.quads)
			start := float32(0)
			for _, end := range append(waveInflections(c), 1) {
				s.cubic(c, start, end, 0)
				start = end
			}
			if first > 0 {
				s.quads[first].p[0] = s.quads[first-1].p[2]
			}
		}
		sides[i] = s.quads
	}
	result := sides[0]
	unit := waveSetLength(curves[0][1].sub(curves[0][0]).mul(resScale), 1)
	normal := wavePoint{unit.y * radius, -unit.x * radius}
	result[0].p[0] = curves[0][0].add(normal)
	sides[1][0].p[0] = curves[0][0].sub(normal)
	outerEnd, innerEnd := result[len(result)-1].p[2], sides[1][len(sides[1])-1].p[2]
	result = append(result, waveQuad{p: [3]wavePoint{outerEnd, {}, innerEnd}, line: true})
	for i := len(sides[1]) - 1; i >= 0; i-- {
		q := sides[1][i]
		q.p[0], q.p[2] = q.p[2], q.p[0]
		result = append(result, q)
	}
	return append(result, waveQuad{p: [3]wavePoint{result[len(result)-1].p[2], {}, result[0].p[0]}, line: true})
}

type waveEdge struct{ a, b wavePoint }

// Fixed-count middle-out quadratic curves use the same power-of-two segment
// count as source Wang's formula. Atlas coordinates are established before
// evaluation, then vertices are quantized to the source's 24.8 device grid.
func waveStrokeEdges(front bool, sx, sy float32) ([]waveEdge, image.Rectangle) {
	quads := waveStrokeOutline(front, max(sx, sy))
	left, top, right, bottom := float32(math.Inf(1)), float32(math.Inf(1)), float32(math.Inf(-1)), float32(math.Inf(-1))
	for _, q := range quads {
		for j, p := range q.p {
			if q.line && j == 1 {
				continue
			}
			p.x *= sx
			p.y *= sy
			left, top, right, bottom = min(left, p.x), min(top, p.y), max(right, p.x), max(bottom, p.y)
		}
	}
	bounds := image.Rect(int(math.Floor(float64(left))), int(math.Floor(float64(top))), int(math.Ceil(float64(right))), int(math.Ceil(float64(bottom))))
	origin := wavePoint{float32(bounds.Min.X), float32(bounds.Min.Y)}
	atlasX, atlasY := float32(1), float32(1)
	for atlasX < float32(bounds.Dx()) {
		atlasX *= 2
	}
	for atlasY < float32(bounds.Dy()) {
		atlasY *= 2
	}
	quantize := func(p wavePoint) wavePoint {
		// The original atlas uses the approximate power-of-two backing, with
		// logical draw bounds kept separately. Project before the viewport's
		// 24.8 nearest-even conversion (D3D rasterization rules).
		x, y := float32(p.x*(2/atlasX)-1), float32(p.y*(2/atlasY)-1)
		return wavePoint{float32(math.RoundToEven((float64(x)+1)*float64(atlasX)*128)) / 256, float32(math.RoundToEven((float64(y)+1)*float64(atlasY)*128)) / 256}
	}
	var edges []waveEdge
	for _, q := range quads {
		for i := range q.p {
			p := q.p[i]
			// AffineMatrix::map2Points uses the explicit float4 SIMD operators;
			// map1Point for the last point uses the scalar float2 expression.
			q.p[i] = wavePoint{float32(p.x*sx) - origin.x, float32(p.y*sy) - origin.y}
			if i == 2 {
				q.p[i] = wavePoint{float32(math.FMA(float64(p.x), float64(sx), -float64(origin.x))), float32(math.FMA(float64(p.y), float64(sy), -float64(origin.y)))}
			}
		}
		if q.line {
			edges = append(edges, waveEdge{quantize(q.p[0]), quantize(q.p[2])})
			continue
		}
		v := q.p[0].sub(q.p[1].mul(2)).add(q.p[2])
		segments := 1
		for float32(segments*segments*segments*segments) < v.lengthSquared() {
			segments *= 2
		}
		// PatchWriter converts quadratic controls to cubic controls on the CPU;
		// the original vertex shader evaluates the cubic with De Casteljau.
		mixCPU := func(a, b wavePoint, t float32) wavePoint { return a.add(b.sub(a).mul(t)) }
		mixGPU := func(a, b wavePoint, t float32) wavePoint {
			d := b.sub(a)
			return wavePoint{float32(math.FMA(float64(d.x), float64(t), float64(a.x))), float32(math.FMA(float64(d.y), float64(t), float64(a.y)))}
		}
		cubic := [4]wavePoint{q.p[0], mixCPU(q.p[0], q.p[1], 2.0/3), mixCPU(q.p[2], q.p[1], 2.0/3), q.p[2]}
		last := quantize(q.p[0])
		for i := 1; i <= segments; i++ {
			t := float32(i) / float32(segments)
			ab, bc, cd := mixGPU(cubic[0], cubic[1], t), mixGPU(cubic[1], cubic[2], t), mixGPU(cubic[2], cubic[3], t)
			p := mixGPU(mixGPU(ab, bc, t), mixGPU(bc, cd, t), t)
			if i == segments {
				p = q.p[2]
			}

			p = quantize(p)
			edges = append(edges, waveEdge{last, p})
			last = p
		}
	}
	return edges, bounds
}

var waveMSAASamples = [8][2]int{{9, 5}, {7, 11}, {13, 9}, {5, 3}, {3, 13}, {1, 7}, {11, 15}, {15, 1}}

// Native diagnostic of the small-path atlas coverage. Source SVG fill and
// large-path coverage-AA are separate; never use this routine as a fallback
// for dimensions selecting a different source renderer.
func waveFillEdges(front bool, sx, sy float32) ([]waveEdge, image.Rectangle) {
	curves := waveSourceCurves(front)
	left, top, right, bottom := float32(math.Inf(1)), float32(math.Inf(1)), float32(math.Inf(-1)), float32(math.Inf(-1))
	for _, c := range curves {
		for _, p := range c {
			left = min(left, p.x*sx)
			top = min(top, p.y*sy)
			right = max(right, p.x*sx)
			bottom = max(bottom, p.y*sy)
		}
	}
	right = max(right, 420*sx)
	bounds := image.Rect(int(math.Floor(float64(left))), int(math.Floor(float64(top))), int(math.Ceil(float64(right))), int(math.Ceil(float64(bottom))))
	origin := wavePoint{float32(bounds.Min.X), float32(bounds.Min.Y)}
	w, h := float32(1), float32(1)
	for w < float32(bounds.Dx()) {
		w *= 2
	}
	for h < float32(bounds.Dy()) {
		h *= 2
	}
	mapPoint := func(p wavePoint) wavePoint { return wavePoint{float32(p.x*sx) - origin.x, float32(p.y*sy) - origin.y} }
	quantize := func(p wavePoint) wavePoint {
		x, y := float32(p.x*(2/w)-1), float32(p.y*(2/h)-1)
		return wavePoint{float32(math.RoundToEven((float64(x)+1)*float64(w)*128)) / 256, float32(math.RoundToEven((float64(y)+1)*float64(h)*128)) / 256}
	}
	var edges []waveEdge
	for _, c := range curves {
		for i := range c {
			c[i] = mapPoint(c[i])
		}
		v0, v1 := c[0].sub(c[1].mul(2)).add(c[2]), c[1].sub(c[2].mul(2)).add(c[3])
		n := 1
		for float32(n*n*n*n) < 9*max(v0.lengthSquared(), v1.lengthSquared()) {
			n *= 2
		}
		last := quantize(c[0])
		for i := 1; i <= n; i++ {
			t := float64(i) / float64(n)
			u := 1 - t
			p := wavePoint{float32(u*u*u*float64(c[0].x) + 3*u*u*t*float64(c[1].x) + 3*u*t*t*float64(c[2].x) + t*t*t*float64(c[3].x)), float32(u*u*u*float64(c[0].y) + 3*u*u*t*float64(c[1].y) + 3*u*t*t*float64(c[2].y) + t*t*t*float64(c[3].y))}
			p = quantize(p)
			edges = append(edges, waveEdge{last, p})
			last = p
		}
	}
	last := edges[len(edges)-1].b
	for _, p := range []wavePoint{{420, 220}, {420, 0}, curves[0][0]} {
		next := quantize(mapPoint(p))
		edges = append(edges, waveEdge{last, next})
		last = next
	}
	return edges, bounds
}
