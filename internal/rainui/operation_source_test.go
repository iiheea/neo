package rainui

import (
	"encoding/json"
	"math"
	"os"
	"testing"
)

func TestOperationOrbMatchesOriginalEngine(t *testing.T) {
	b, e := os.ReadFile("testdata/controls-source.json")
	if e != nil {
		t.Fatal(e)
	}
	var ref struct {
		Frames []struct {
			Phase string
			T     float64
			Dots  []struct {
				X, Y, Z, R, White float64
				A                 *float64
			}
			Lines []operationLine
		}
	}
	if e = json.Unmarshal(b, &ref); e != nil {
		t.Fatal(e)
	}
	for _, f := range ref.Frames {
		phase := "checking"
		if f.Phase == "connecting" {
			phase = "downloading"
		}
		got := operationDots(phase, f.T)
		lines := operationLines(phase, f.T)
		if len(lines) != len(f.Lines) {
			t.Fatalf("%s %v lines %d want %d", phase, f.T, len(lines), len(f.Lines))
		}
		for i, l := range f.Lines {
			v := lines[i]
			for _, p := range [][2]float64{{v.X1, l.X1}, {v.Y1, l.Y1}, {v.X2, l.X2}, {v.Y2, l.Y2}, {v.White, l.White}, {v.A, l.A}, {v.W, l.W}} {
				if math.Abs(p[0]-p[1]) > 1e-7 {
					t.Fatalf("%s t=%v line=%d got %v want %v", phase, f.T, i, p[0], p[1])
				}
			}
		}
		if len(got) != len(f.Dots) {
			t.Fatalf("%s %v dots %d want %d", phase, f.T, len(got), len(f.Dots))
		}
		for i, d := range f.Dots {
			a := 1.0
			if d.A != nil {
				a = *d.A
			}
			values := [][2]float64{{got[i].X, d.X}, {got[i].Y, d.Y}, {got[i].Z, d.Z}, {got[i].R, d.R}, {got[i].White, d.White}, {got[i].A, a}}
			for j, p := range values {
				if math.Abs(p[0]-p[1]) > 1e-7 {
					t.Fatalf("%s t=%v dot=%d component=%d got=%v source=%v", phase, f.T, i, j, p[0], p[1])
				}
			}
		}
	}
}
