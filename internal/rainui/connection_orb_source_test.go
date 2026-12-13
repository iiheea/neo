package rainui

import (
	"encoding/json"
	"fmt"
	"image/color"
	"math"
	"os"
	"testing"
)

func TestConnectionOrbAgainstShippedSource(t *testing.T) {
	data, err := os.ReadFile("testdata/connection-orb-source.json")
	if err != nil {
		t.Fatal(err)
	}
	var reference struct {
		Frames []struct {
			Frame             int
			State, PaintColor string
			OK, Bad           float64
			Particles         []struct {
				I               int
				X, Y, Z, DX, DY float64
			}
		}
	}
	if err := json.Unmarshal(data, &reference); err != nil {
		t.Fatal(err)
	}
	o := newOrb()
	// The source harness gives r1 and r2 deterministic values, independent of
	// the production random generator. Success and error use these two seeds.
	a, b, c := point3{-.52, .02, 0}, point3{-.16, .38, 0}, point3{.56, -.36, 0}
	l1, l2 := math.Hypot(b.x-a.x, b.y-a.y), math.Hypot(c.x-b.x, c.y-b.y)
	for i := range o.dots {
		p := &o.dots[i]
		p.r1 = float64(float32((float64((2*i)%180) + .5) / 180))
		p.r2 = float64(float32((float64((2*i+1)%180) + .5) / 180))
		from, to, l := a, b, l1
		d := (float64(i) + .5) / 180 * (l1 + l2)
		if d > l1 {
			d -= l1
			from, to, l = b, c, l2
		}
		u, j := d/l, (p.r1-.5)*.11
		p.check = sourcePoint(point3{mix(from.x, to.x, u) - (to.y-from.y)/l*j, mix(from.y, to.y, u) + (to.x-from.x)/l*j, (p.r2 - .5) * .5})
	}
	index := 0
	for frame := 1; frame <= 480; frame++ {
		// The JS click/update occurs at this timestamp before this frame's draw.
		if state := map[int]string{60: "thinking", 150: "done", 240: "idle", 300: "error", 400: "thinking", 440: "idle"}[frame]; state != "" {
			o.clock = float64(frame) / 60
			o.set(state)
			o.clock -= 1.0 / 60
		}
		hover := frame >= 20 && frame < 55 || frame >= 260 && frame < 290
		millis := float64(frame) / 60 * 1000
		previous := float64(frame-1) / 60 * 1000
		o.stepAt(millis, (millis-previous)/1000, 14, 5, hover)
		if index >= len(reference.Frames) || reference.Frames[index].Frame != frame {
			continue
		}
		if len(reference.Frames[index].Particles) != 180 {
			t.Fatal("source fixture must cover all particles")
		}
		if math.Abs(o.ok.value-reference.Frames[index].OK) > 1e-10 || math.Abs(o.bad.value-reference.Frames[index].Bad) > 1e-10 {
			t.Fatalf("frame %d source color tween differs", frame)
		}
		base := color.NRGBA{125, 147, 172, 255}
		switch reference.Frames[index].State {
		case "thinking":
			base = color.NRGBA{134, 202, 255, 255}
		case "done":
			base = color.NRGBA{125, 205, 255, 255}
		}
		paint := o.paintColor(base)
		if got := fmt.Sprintf("rgb(%d,%d,%d)", paint.R, paint.G, paint.B); got != reference.Frames[index].PaintColor {
			t.Fatalf("frame %d painted color %s source %s", frame, got, reference.Frames[index].PaintColor)
		}
		for _, want := range reference.Frames[index].Particles {
			p := o.dots[want.I]
			for component, pair := range [][2]float64{{p.current.x, want.X}, {p.current.y, want.Y}, {p.current.z, want.Z}, {p.dx, want.DX}, {p.dy, want.DY}} {
				if math.Abs(pair[0]-pair[1]) > 2e-6 {
					t.Fatalf("frame %d particle %d component %d: got %.8f source %.8f", frame, want.I, component, pair[0], pair[1])
				}
			}
		}
		index++
	}
	if index != len(reference.Frames) {
		t.Fatal("missing original source samples")
	}
}
