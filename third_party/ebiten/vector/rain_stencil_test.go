package vector

import (
	"math"
	"testing"

	"github.com/hajimehoshi/ebiten/v2"
)

func TestRainMovingSubpathStorage(t *testing.T) {
	var path Path
	build := func(long, count int) {
		for i := range count {
			path.MoveTo(0, float32(i))
			n := 1
			if i == long {
				n = 2048
			}
			for j := range n {
				path.LineTo(float32(j+1), float32(i))
			}
		}
	}
	for i := range 64 {
		build(i, 64)
		path.Reset()
		large := 0
		for _, sub := range path.subPaths[:cap(path.subPaths)] {
			if cap(sub.ops) >= 2048 {
				large++
			}
		}
		if large != 1 {
			t.Fatalf("break %d retained %d long buffers", i, large)
		}
	}
	build(0, 1)
	path.Reset()
	path.Reset()
	for _, sub := range path.subPaths[1:cap(path.subPaths)] {
		if sub.ops != nil {
			t.Fatal("retired segment still retained its commands")
		}
	}
	if n := testing.AllocsPerRun(20, func() {
		build(-1, 1)
		path.Reset()
		build(0, 1)
		path.Reset()
	}); n != 0 {
		t.Fatalf("steady stroke reallocated %v times", n)
	}
}

func TestRainStencilDisconnectedFans(t *testing.T) {
	var path Path
	path.MoveTo(1, 2)
	path.LineTo(3, 4)
	path.QuadTo(6, 1, 9, 8)
	path.MoveTo(-3, -4)
	path.LineTo(2, 1)
	path.LineTo(5, -2)
	for _, sample := range offsetAndColorsAA {
		v, indices := appendStencilFan([]ebiten.Vertex{{DstX: 101}}, []uint32{0, 0, 0}, &path, sample, 12, -7)
		if len(v) != 7 || len(indices) != 21 || v[0].DstX != 101 {
			t.Fatalf("broken fan or prefix: %d %v", len(v), indices)
		}
		points := []point{{1, 2}, {3, 4}, {9, 8}, {-3, -4}, {2, 1}, {5, -2}}
		for k, source := range []int{0, 0, 1, 1, 0, 2, 2, 0, 0, 3, 3, 4, 4, 3, 5, 5, 3, 3} {
			p := points[source]
			got := v[indices[3+k]]
			want := ebiten.Vertex{DstX: p.x + sample.offsetX + 12, DstY: p.y + sample.offsetY - 7, ColorR: sample.colorR, ColorG: sample.colorG, ColorB: sample.colorB, ColorA: sample.colorA}
			if got != want {
				t.Fatalf("triangle vertex %d: %+v != %+v", k, got, want)
			}
		}
	}
}

func TestRainLongFanRepeatedEndpoints(t *testing.T) {
	var p Path
	for _, x := range []float32{1, 20} {
		p.MoveTo(x, 0)
		p.LineTo(x+2, 2)
		// LineTo suppresses identical points. Cusps retain the control point
		// in the separate Bezier pass even though the fan edge is empty.
		for range 65 {
			p.QuadTo(x+9, 6, x+2, 2)
		}
		p.LineTo(x+2, 2.00001)
		p.LineTo(x, 5)
		p.Close()
	}
	for _, sample := range offsetAndColorsAA {
		vs, indices := appendStencilFan(nil, nil, &p, sample, 0, 0)
		if len(vs) != 10 || len(indices) != 24 {
			t.Fatalf("lost a distinct endpoint or retained duplicates: %d vertices, %v", len(vs), indices)
		}
		for _, base := range []int{0, 5} {
			if vs[base+1].DstY == vs[base+2].DstY || vs[base] != vs[base+4] {
				t.Fatal("lost a small difference or the closing edge")
			}
		}
		for k, want := range []uint32{0, 0, 1, 1, 0, 2, 2, 0, 3, 3, 0, 4, 5, 5, 6, 6, 5, 7, 7, 5, 8, 8, 5, 9} {
			if indices[k] != want {
				t.Fatalf("fan crossed a break or changed winding: %v", indices)
			}
		}
	}
}

func TestRainStencilCoverageGuard(t *testing.T) {
	for _, center := range []float32{-16383, -1, 0, 1, 16383} {
		if !stencilBetweenCenters(center-.25, center, center+.25) {
			t.Fatalf("missed empty gap at %v", center)
		}
		for _, x := range []float32{center - .5, center + .5, center - .375, center + .375, center + 1, float32(math.NaN()), float32(math.Inf(1))} {
			if stencilBetweenCenters(x, center, center) || stencilBetweenCenters(center, x, center) || stencilBetweenCenters(center, center, x) {
				t.Fatalf("discarded boundary center=%v x=%v", center, x)
			}
		}
	}
	for _, x := range []float32{-32768, -16384, 16384, 32768} {
		if stencilBetweenCenters(x, x, x) {
			t.Fatalf("discarded unbounded coordinate %v", x)
		}
	}
}
