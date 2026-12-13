package rainui

// Scoped port of GrTriangulator's simple-contour sweep and monotone emission.
// Copyright Google LLC / The Android Open Source Project, BSD-3-Clause; see
// licenses/Skia-BSD-3-Clause.txt. Not a general self-intersecting SVG renderer.
import (
	"fmt"
	"sort"
)

type waveSweepVertex struct {
	p            wavePoint
	above, below []*waveSweepEdge
}
type waveSweepEdge struct {
	top, bottom *waveSweepVertex
	wind        int
	left, right *waveSweepPoly
	used        [2]bool
}
type waveSweepMono struct {
	side  int
	edges []*waveSweepEdge
}
type waveSweepPoly struct {
	first   *waveSweepVertex
	wind    int
	partner *waveSweepPoly
	monos   []waveSweepMono
}

func waveSweepLess(a, b *waveSweepVertex) bool {
	return a.p.x < b.p.x || a.p.x == b.p.x && a.p.y > b.p.y
}
func waveSweepNewEdge(a, b *waveSweepVertex) *waveSweepEdge {
	if waveSweepLess(a, b) {
		return &waveSweepEdge{top: a, bottom: b, wind: 1}
	}
	return &waveSweepEdge{top: b, bottom: a, wind: -1}
}
func (e *waveSweepEdge) distance(v *waveSweepVertex) float64 {
	if e.top == v || e.bottom == v {
		return 0
	}
	a, b, p := e.top.p, e.bottom.p, v.p
	return (float64(b.y)-float64(a.y))*float64(p.x) + (float64(a.x)-float64(b.x))*float64(p.y) + float64(a.y)*float64(b.x) - float64(a.x)*float64(b.y)
}
func (p *waveSweepPoly) last() *waveSweepVertex {
	if len(p.monos) == 0 {
		return p.first
	}
	m := p.monos[len(p.monos)-1]
	return m.edges[len(m.edges)-1].bottom
}
func (p *waveSweepPoly) add(e *waveSweepEdge, side int) *waveSweepPoly {
	if e.used[side] {
		return p
	}
	partner, ret := p.partner, p
	if partner != nil {
		p.partner = nil
		partner.partner = nil
	}
	if len(p.monos) == 0 {
		p.monos = append(p.monos, waveSweepMono{side, []*waveSweepEdge{e}})
		e.used[side] = true
	} else if e.bottom == p.last() {
		return ret
	} else if side == p.monos[len(p.monos)-1].side {
		m := &p.monos[len(p.monos)-1]
		m.edges = append(m.edges, e)
		e.used[side] = true
	} else {
		join := &waveSweepEdge{top: p.last(), bottom: e.bottom, wind: 1}
		m := &p.monos[len(p.monos)-1]
		m.edges = append(m.edges, join)
		join.used[m.side] = true
		if partner != nil {
			partner.add(join, side)
			ret = partner
		} else {
			p.monos = append(p.monos, waveSweepMono{side, []*waveSweepEdge{join}})
			join.used[side] = true
		}
	}
	return ret
}

func waveSweepTriangles(points []wavePoint) ([][3]wavePoint, error) {
	if len(points) < 3 {
		return nil, fmt.Errorf("wave contour has fewer than three points")
	}
	vs := make([]*waveSweepVertex, len(points))
	for i, p := range points {
		vs[i] = &waveSweepVertex{p: p}
	}
	insert := func(sequence []*waveSweepEdge, e *waveSweepEdge, point *waveSweepVertex) []*waveSweepEdge {
		at := len(sequence)
		for i, other := range sequence {
			if other.distance(point) < 0 {
				at = i
				break
			}
		}
		sequence = append(sequence, nil)
		copy(sequence[at+1:], sequence[at:])
		sequence[at] = e
		return sequence
	}
	for i, v := range vs {
		e := waveSweepNewEdge(v, vs[(i+1)%len(vs)])
		e.top.below = insert(e.top.below, e, e.bottom)
		e.bottom.above = insert(e.bottom.above, e, e.top)
	}
	sort.SliceStable(vs, func(i, j int) bool { return waveSweepLess(vs[i], vs[j]) })
	var active []*waveSweepEdge
	var polys []*waveSweepPoly
	newPoly := func(v *waveSweepVertex, wind int) *waveSweepPoly {
		p := &waveSweepPoly{first: v, wind: wind}
		polys = append(polys, p)
		return p
	}
	index := func(e *waveSweepEdge) int {
		for i, p := range active {
			if p == e {
				return i
			}
		}
		return -1
	}
	remove := func(e *waveSweepEdge) bool {
		i := index(e)
		if i < 0 {
			return false
		}
		active = append(active[:i], active[i+1:]...)
		return true
	}
	for _, v := range vs {
		var le, re *waveSweepEdge
		var lp, rp *waveSweepPoly
		if len(v.above) > 0 {
			first, last := index(v.above[0]), index(v.above[len(v.above)-1])
			if first < 0 || last < 0 {
				return nil, fmt.Errorf("wave contour needs intersection processing")
			}
			if first > 0 {
				le = active[first-1]
			}
			if last+1 < len(active) {
				re = active[last+1]
			}
			lp, rp = v.above[0].left, v.above[len(v.above)-1].right
		} else {
			first := -1
			for j := len(active) - 1; j >= 0; j-- {
				if active[j].distance(v) > 0 {
					first = j
					break
				}
			}
			if first >= 0 {
				le = active[first]
			}
			if first+1 < len(active) {
				re = active[first+1]
			}
			if le != nil {
				lp = le.right
			}
			if re != nil {
				rp = re.left
			}
		}
		if len(v.above) > 0 {
			if lp != nil {
				lp = lp.add(v.above[0], 1)
			}
			if rp != nil {
				rp = rp.add(v.above[len(v.above)-1], 0)
			}
			for i, e := range v.above[:len(v.above)-1] {
				r := v.above[i+1]
				if !remove(e) {
					return nil, fmt.Errorf("invalid wave sweep edge")
				}
				if e.right != nil {
					e.right.add(e, 0)
				}
				if r.left != nil && r.left != e.right {
					r.left.add(e, 1)
				}
			}
			if !remove(v.above[len(v.above)-1]) {
				return nil, fmt.Errorf("invalid wave final edge")
			}
			if len(v.below) == 0 && lp != nil && rp != nil && lp != rp {
				lp.partner = rp
				rp.partner = lp
			}
		}
		if len(v.below) > 0 {
			if len(v.above) == 0 && lp != nil && rp != nil {
				if lp == rp {
					if len(lp.monos) > 0 && lp.monos[len(lp.monos)-1].side == 0 {
						lp = newPoly(lp.last(), lp.wind)
						le.right = lp
					} else {
						rp = newPoly(rp.last(), rp.wind)
						re.left = rp
					}
				}
				join := &waveSweepEdge{top: lp.last(), bottom: v, wind: 1}
				lp = lp.add(join, 1)
				rp = rp.add(join, 0)
			}
			left := v.below[0]
			left.left = lp
			at := 0
			if le != nil {
				at = index(le) + 1
			}
			active = append(active, nil)
			copy(active[at+1:], active[at:])
			active[at] = left
			for _, right := range v.below[1:] {
				at = index(left) + 1
				active = append(active, nil)
				copy(active[at+1:], active[at:])
				active[at] = right
				wind := left.wind
				if left.left != nil {
					wind += left.left.wind
				}
				if wind != 0 {
					p := newPoly(v, wind)
					left.right = p
					right.left = p
				}
				left = right
			}
			v.below[len(v.below)-1].right = rp
		}
	}
	if len(active) != 0 {
		return nil, fmt.Errorf("incomplete wave sweep")
	}
	var result [][3]wavePoint
	for pi := len(polys) - 1; pi >= 0; pi-- {
		p := polys[pi]
		for _, m := range p.monos {
			polygon := []*waveSweepVertex{m.edges[0].top}
			for _, e := range m.edges {
				if m.side == 1 {
					polygon = append(polygon, e.bottom)
				} else {
					polygon = append(polygon, nil)
					copy(polygon[1:], polygon[:len(polygon)-1])
					polygon[0] = e.bottom
				}
			}
			for i, guard := 1, 0; i < len(polygon)-1; guard++ {
				if guard > len(points)*len(points)*4 {
					return nil, fmt.Errorf("non-simple wave polygon")
				}
				a, b, c := polygon[i-1].p, polygon[i].p, polygon[i+1].p
				cross := (float64(b.x)-float64(a.x))*(float64(c.y)-float64(b.y)) - (float64(b.y)-float64(a.y))*(float64(c.x)-float64(b.x))
				if len(polygon) == 3 || cross >= 0 {
					tri := [3]wavePoint{a, b, c}
					if p.wind > 0 {
						tri[0], tri[2] = tri[2], tri[0]
					}
					result = append(result, tri)
					if len(polygon) == 3 {
						break
					}
					polygon = append(polygon[:i], polygon[i+1:]...)
					if i > 1 {
						i--
					}
				} else {
					i++
				}
			}
		}
	}
	return result, nil
}
