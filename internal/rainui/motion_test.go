package rainui

import (
	"github.com/hajimehoshi/ebiten/v2"
	"math"
	"testing"
)

func TestNativeShadersCompile(t *testing.T) {
	paths, err := resources.ReadDir("shaders")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range paths {
		t.Run(p.Name(), func(t *testing.T) {
			source, err := resources.ReadFile("shaders/" + p.Name())
			if err != nil {
				t.Fatal(err)
			}
			shader, err := ebiten.NewShader(source)
			if err != nil {
				t.Fatal(err)
			}
			shader.Dispose()
		})
	}
}
func TestSubscriptionRainPausesAndResumes(t *testing.T) {
	s := subScene{r: rect{0, 0, 326, 218}}
	viewport := rect{0, 0, 900, 600}
	for range 120 {
		s.advanceMotion(1.0/60, viewport)
	}
	if s.rainTime != 0 {
		t.Fatal("closed rain clock advanced")
	}
	s.to(1)
	for range 60 {
		s.advanceMotion(1.0/60, viewport)
	}
	if s.value != 1 || s.rainTime < .99 {
		t.Fatal("opening did not start rain")
	}
	s.to(0)
	for range 60 {
		s.advanceMotion(1.0/60, viewport)
	}
	closedAt := s.rainTime
	for range 120 {
		s.advanceMotion(1.0/60, viewport)
	}
	if s.rainTime != closedAt {
		t.Fatal("closed rain did not pause")
	}
	s.to(1)
	s.advanceMotion(1.0/60, viewport)
	if math.Abs(s.rainTime-closedAt-1.0/60) > 1e-9 {
		t.Fatal("rain reset or caught up instead of resuming")
	}
	pausedAt := s.rainTime
	for range 120 {
		s.advanceMotion(1.0/60, rect{0, 800, 900, 600})
	}
	if s.rainTime != pausedAt {
		t.Fatal("offscreen motion was not paused")
	}
	s.advanceMotion(1.0/60, viewport)
	if s.rainTime <= pausedAt {
		t.Fatal("visible motion failed to resume")
	}
}

func TestDisclosureReversesFromCurrentPosition(t *testing.T) {
	d := disclosure{}
	d.to(1)
	for range 12 {
		d.step(1.0 / 60)
	}
	before := d.value
	if before <= 0 || before >= 1 {
		t.Fatal(before)
	}
	d.to(0)
	if d.value != before {
		t.Fatal("reversal jumped")
	}
	d.step(1.0 / 60)
	if d.value >= before || math.Abs(d.value-before) > .025 {
		t.Fatalf("reversal is abrupt: %v to %v", before, d.value)
	}
	for range 60 {
		d.step(1.0 / 60)
	}
	if d.value != 0 {
		t.Fatal("disclosure failed to finish")
	}
}
func TestOrbMorphsStayFinite(t *testing.T) {
	o := newOrb()
	for _, state := range []string{"idle", "thinking", "done", "thinking", "error", "idle"} {
		o.set(state)
		for range 120 {
			o.step(1.0/60, 14, 5, true)
			for _, p := range o.dots {
				if math.IsNaN(p.current.x) || math.IsNaN(p.dx) || math.Abs(p.dx) > 100 {
					t.Fatal("invalid particle state")
				}
			}
		}
	}
}
