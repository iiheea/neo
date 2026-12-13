package rainui

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"testing"
)

func TestMetalBendMatchesOriginalHook(t *testing.T) {
	data, err := os.ReadFile("testdata/metal-bend-source.json")
	if err != nil {
		t.Fatal(err)
	}
	var reference struct {
		Width, Height float64
		Samples       []struct {
			T, Px, Py       float64
			Active, Pressed bool
			Points          [][2]float64
		}
	}
	if err = json.Unmarshal(data, &reference); err != nil {
		t.Fatal(err)
	}
	b := metalBend{}
	bounds := rect{0, 0, reference.Width, reference.Height}
	positions := [][2]float64{{0, 0}, {40, 0}, {125, 0}, {125, 1.15}, {142, 0}, {284, 17}, {125, 34}, {142, 17}}
	for frame, s := range reference.Samples {
		dt := 1.0 / 60
		if frame == 0 {
			dt = .001
		}
		b.step(dt, bounds, s.Px, s.Py, s.Active, s.Pressed)
		for i, p := range positions {
			got := b.point(p[0], p[1])
			want := s.Points[i]
			if math.Hypot(got.x-want[0], got.y-want[1]) > 1e-7 {
				t.Fatalf("frame %d point %d: got %.9f,%.9f want %.9f,%.9f", frame, i, got.x, got.y, want[0], want[1])
			}
		}
	}
}

func TestMetalGlowMatchesOriginalFunction(t *testing.T) {
	data, err := os.ReadFile("testdata/metal-glow-source.json")
	if err != nil {
		t.Fatal(err)
	}
	var reference struct {
		Samples []struct {
			T, Envelope, Opacity, X, Y, Angle, Wander float64
			Index                                     int
			Tint                                      string
		}
	}
	if err = json.Unmarshal(data, &reference); err != nil {
		t.Fatal(err)
	}
	s := metalGlow{random: func() float64 { return .37 }}
	for frame, want := range reference.Samples {
		s.step(want.T, 284, 34, 17, func(x, y float64) [3]float64 {
			phase := int(math.Round((want.T-1)*1000)/2400) % 3
			center := []float64{20, 260, 140}[phase]
			v := .02 + .65*math.Exp(-((x-center)*(x-center)+(y-4)*(y-4))/450)
			return [3]float64{v, v * .72, v * .44}
		})
		if s.index != want.Index || math.Abs(s.envelope-want.Envelope) > 1e-7 || math.Abs(s.opacity-want.Opacity) > 1e-7 || math.Abs(s.wander-want.Wander) > 1e-7 {
			t.Fatalf("frame %d: index %d/%d envelope %.9f/%.9f opacity %.9f/%.9f wander %.9f/%.9f", frame, s.index, want.Index, s.envelope, want.Envelope, s.opacity, want.Opacity, s.wander, want.Wander)
		}
		// Original draw caching deliberately holds positions below .25px.
		if math.Hypot(s.point.x-want.X, s.point.y-want.Y) > .36 {
			t.Fatalf("frame %d position mismatch", frame)
		}
		var r, g, b int
		fmt.Sscanf(want.Tint, "rgb(%d,%d,%d)", &r, &g, &b)
		for i, v := range []int{r, g, b} {
			if math.Abs(float64(s.tint[i])*255-float64(v)) > 1.01 {
				t.Fatalf("frame %d tint mismatch", frame)
			}
		}
	}
}

func TestMetalOutlineAndArcStayOnSourceBoundary(t *testing.T) {
	for _, w := range []float64{42.3, 137, 284} {
		h := 23.5
		if w > 100 {
			h = 34
		}
		r := h / 2
		for _, p := range metalOutline(0, 0, w, h, r) {
			if p.x < -1e-8 || p.x > w+1e-8 || p.y < -1e-8 || p.y > h+1e-8 {
				t.Fatal("outline outside source bounds")
			}
		}
		for i := range 1000 {
			p := metalArc(float64(i)/1000*metalPerimeter(w, h, r), w, h, r, 1.5, 0)
			if p.x < 1.5-1e-8 || p.x > w-1.5+1e-8 || p.y < 1.5-1e-8 || p.y > h-1.5+1e-8 {
				t.Fatal("glow point outside edge inset")
			}
		}
	}
}
