package rainui

import (
	"encoding/json"
	"math"
	"os"
	"testing"
)

func TestWaveRasterCoordinatesFollowOriginalScrollLayer(t *testing.T) {
	data, err := os.ReadFile("testdata/hero-mask-source.json")
	if err != nil {
		t.Fatal(err)
	}
	var source struct {
		Cases []struct {
			Name        string
			DPR         float64
			Hero, Stage struct{ X, Y, W, H float64 }
			Scroll      struct{ X, Y, W, H, ClientW, ClientH, ScrollW, ScrollH float64 }
		}
	}
	if err = json.Unmarshal(data, &source); err != nil || len(source.Cases) != 16 {
		t.Fatal("incomplete original raster geometry", err)
	}
	for _, c := range source.Cases {
		r := rect{c.Hero.X, c.Hero.Y, c.Hero.W, c.Hero.H}
		composited := c.Scroll.ScrollW > c.Scroll.ClientW || c.Scroll.ScrollH > c.Scroll.ClientH
		origin := rect{c.Scroll.X, c.Scroll.Y, 0, 0}
		u := heroWaveRasterUniforms(r, origin, composited, c.DPR, 0, 1)
		// Compute the expected edges from independent original stage rectangles,
		// not heroWaveLayout, to detect a geometry or layer-origin regression.
		ox, oy := 0.0, 0.0
		if composited {
			ox, oy = math.Round(origin.x*c.DPR), math.Round(origin.y*c.DPR)
		} else {
			origin = rect{}
		}
		left := ox + math.Round(c.Stage.X-origin.x)*c.DPR
		right := ox + math.Round(c.Stage.X+c.Stage.W-origin.x)*c.DPR
		top := oy + math.Round(c.Stage.Y-origin.y)*c.DPR
		bottom := oy + math.Round(c.Stage.Y+c.Stage.H-origin.y)*c.DPR
		for key, want := range map[string][2]float32{"MaskStage": {float32(left - r.x*c.DPR), float32(right - left)}, "MaskVertical": {float32(top - r.y*c.DPR), float32(bottom - top)}} {
			got := u[key].([]float32)
			if got[0] != want[0] || got[1] != want[1] {
				t.Errorf("%s %s got %v want %v", c.Name, key, got, want)
			}
		}
	}
}

func TestWaveGeometryMatchesOriginalDOMAtEveryWidth(t *testing.T) {
	data, err := os.ReadFile("testdata/hero-wave-layout-source.json")
	if err != nil {
		t.Fatal(err)
	}
	var source struct {
		Geometry []struct {
			Width             float64
			Hero, Stage, Wave struct{ X, Y, W, H float64 }
		}
	}
	if err = json.Unmarshal(data, &source); err != nil || len(source.Geometry) != 4 {
		t.Fatal("incomplete original wave geometry", err)
	}
	for _, c := range source.Geometry {
		stage, wave := heroWaveLayout(c.Hero.W, c.Hero.H)
		if want := (rect{c.Stage.X, c.Stage.Y, c.Stage.W, c.Stage.H}); stage != want {
			t.Errorf("width %v stage: got %+v want %+v", c.Width, stage, want)
		}
		if want := (rect{c.Wave.X, c.Wave.Y, c.Wave.W, c.Wave.H}); wave != want {
			t.Errorf("width %v SVG: got %+v want %+v", c.Width, wave, want)
		}
	}
}

func TestWavePaintOriginsMatchOriginalCompositor(t *testing.T) {
	data, err := os.ReadFile("testdata/hero-wave-layer-source.json")
	if err != nil {
		t.Fatal(err)
	}
	var source struct {
		Cases []struct {
			Name    string
			DPR     float64
			SVGSpan [2]float64
			Hero    struct{ X, Y, W, H float64 }
			Scroll  struct{ X, Y, ClientW, ClientH, ScrollW, ScrollH, Left, Top float64 }
			Layers  []struct {
				Width, Height float64
				Transform     [16]float64
				ViewBoxScale  [2]float64
			}
		}
	}
	if err = json.Unmarshal(data, &source); err != nil || len(source.Cases) != 24 {
		t.Fatal("incomplete original SVG paint-layer evidence", err)
	}
	for _, c := range source.Cases {
		if len(c.Layers) != 2 {
			t.Fatalf("%s: missing source layers", c.Name)
		}
		r := rect{c.Hero.X, c.Hero.Y, c.Hero.W, c.Hero.H}
		origin := rect{c.Scroll.X - c.Scroll.Left, c.Scroll.Y - c.Scroll.Top, 0, 0}
		composited := c.Scroll.ScrollW > c.Scroll.ClientW || c.Scroll.ScrollH > c.Scroll.ClientH
		u := heroWaveRasterUniforms(r, origin, composited, c.DPR, 0, 1)
		_, wave := heroWaveLayout(r.w, r.h)
		for i, key := range []string{"BackTransform", "FrontTransform"} {
			layer := c.Layers[i]
			transform := u[key].([]float32)
			gotOrigin := u["WaveOrigin"].([]float32)
			for axis, cssOrigin := range []float64{r.x, r.y} {
				got := float32(cssOrigin*c.DPR) + gotOrigin[axis] + transform[axis]*float32(c.DPR)
				want := float32(layer.Transform[12+axis] * c.DPR)
				if got != want {
					t.Errorf("%s %s axis %d: got %v want %v", c.Name, key, axis, got, want)
				}
			}
			if math.Round(wave.w) != layer.Width || math.Round(wave.h) != layer.Height {
				t.Errorf("%s: source paint bounds changed", c.Name)
			}
		}
		// Paint bounds are integer, while the SVG's computed CSS width and
		// height remain fractional. Do not replace those with layer bounds.
		gotSpan := u["WaveSpan"].([]float32)
		for axis, span := range c.SVGSpan {
			if gotSpan[axis] != float32(span*c.DPR) {
				t.Errorf("%s SVG axis %d: got %v want %v", c.Name, axis, gotSpan[axis], float32(span*c.DPR))
			}
		}
	}
}

func TestWaveTransformsMatchOriginalCompositorExactly(t *testing.T) {
	data, err := os.ReadFile("testdata/hero-wave-layout-source.json")
	if err != nil {
		t.Fatal(err)
	}
	var source struct {
		Frames []struct {
			Name       string
			Ms         float64
			Transforms [2][3]float32
		}
		Motion []struct {
			Ms         float64
			Transforms [2][3]float32
		}
	}
	if err = json.Unmarshal(data, &source); err != nil || len(source.Frames) != 4 {
		t.Fatal("incomplete original compositor matrices", err)
	}
	for _, f := range source.Frames {
		u := heroWaveUniforms(821, 184, 1, f.Ms/1000, 1)
		for i, name := range []string{"BackTransform", "FrontTransform"} {
			got := u[name].([]float32)
			for j, want := range f.Transforms[i] {
				if got[j] != want {
					t.Errorf("%s %s[%d]: got %.12g want %.12g", f.Name, name, j, got[j], want)
				}
			}
		}
	}
	if len(source.Motion) != 181 {
		t.Fatal("incomplete full-cycle source motion")
	}
	for _, f := range source.Motion {
		u := heroWaveUniforms(821, 184, 1, f.Ms/1000, 1)
		for i, name := range []string{"BackTransform", "FrontTransform"} {
			got := u[name].([]float32)
			for j, want := range f.Transforms[i] {
				if got[j] != want {
					t.Errorf("%gms %s[%d]: got %.12g want %.12g", f.Ms, name, j, got[j], want)
				}
			}
		}
	}
}
