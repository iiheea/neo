package rainui

import (
	"encoding/json"
	"os"
	"strconv"
	"testing"
)

// Independent browser readings of the unmodified source's WAAPI press and
// wave opacity at each millisecond. Exact float32 opacity/progress, without
// weakening the separate GPU pixel comparisons.
func TestConnectionTimingMatchesOriginalBrowser(t *testing.T) {
	data, err := os.ReadFile("testdata/connection-timing-source.json")
	if err != nil {
		t.Fatal(err)
	}
	var source struct {
		Press []struct {
			Ms       float64
			Progress *float64
			Scale    float64
		}
		Opacity []struct {
			Ms      float64
			Opacity float32
		}
		Duration, Ease string
		Chain          []struct {
			Target, Advance, Duration float64
			Samples                   []struct {
				Ms      float64
				Opacity float32
			}
		}
		Reversals []struct {
			At, Duration float64
			Before       float32
			Samples      []struct {
				Ms      float64
				Opacity float32
			}
		}
	}
	if err = json.Unmarshal(data, &source); err != nil {
		t.Fatal(err)
	}
	if len(source.Press) != 381 || len(source.Opacity) != 351 || source.Duration != "0.35s" || source.Ease != "ease" {
		t.Fatal("incomplete original connection animation evidence")
	}
	for _, f := range source.Press {
		if f.Progress == nil {
			continue
		} // Non-filling WAAPI effect has ended.
		got := cssBezier(f.Ms/380, 0, 0, .58, 1)
		if float32(got) != float32(*f.Progress) {
			t.Errorf("press %gms progress: %.12g want %.12g", f.Ms, got, *f.Progress)
		}
		// getComputedStyle serializes the actual scale with six significant
		// decimal digits. Compare that same textual precision, not a guessed
		// epsilon against an already truncated string.
		scale := orbPressScale(f.Ms / 1000)
		if strconv.FormatFloat(scale, 'g', 6, 64) != strconv.FormatFloat(f.Scale, 'g', 6, 64) {
			t.Errorf("press %gms scale: %.12g source serialization %.12g", f.Ms, scale, f.Scale)
		}
	}
	for _, f := range source.Opacity {
		if f.Ms == 350 {
			continue
		} // Effect ends; its source CSS value resumes.
		got := float32(mix(.48, 1, cssBezier(f.Ms/350, .25, .1, .25, 1)))
		if got != f.Opacity {
			t.Errorf("opacity %gms: %.12g want %.12g", f.Ms, got, f.Opacity)
		}
	}
	if len(source.Reversals) != 5 {
		t.Fatal("missing actual CSS transition reversal evidence")
	}
	for _, c := range source.Reversals {
		m := sourceOpacityTween{calmTween: calmTween{value: float64(float32(.48)), target: float64(float32(.48))}}
		m.to(1, .35)
		m.advance(c.At / 1000)
		if float32(m.value) != c.Before {
			t.Fatalf("before reversal at %gms differs", c.At)
		}
		m.to(.48, .35)
		if float32(m.duration*1000) != float32(c.Duration) {
			t.Errorf("reversal %gms duration: %.12g want %.12g", c.At, m.duration*1000, c.Duration)
		}
		for _, f := range c.Samples {
			copy := m
			copy.advance(f.Ms / 1000)
			if float32(copy.value) != f.Opacity {
				t.Errorf("reversal %gms at %gms: %.12g want %.12g", c.At, f.Ms, copy.value, f.Opacity)
			}
		}
	}
	if len(source.Chain) != 5 {
		t.Fatal("missing chained CSS reversals")
	}
	m := sourceOpacityTween{calmTween: calmTween{value: float64(float32(.48)), target: float64(float32(.48))}}
	for i, c := range source.Chain {
		m.to(c.Target, .35)
		if float32(m.duration*1000) != float32(c.Duration) {
			t.Errorf("chain %d duration %.12g want %.12g", i, m.duration*1000, c.Duration)
		}
		for _, f := range c.Samples {
			copy := m
			copy.advance(f.Ms / 1000)
			if float32(copy.value) != f.Opacity {
				t.Errorf("chain %d at %gms: %.12g want %.12g", i, f.Ms, copy.value, f.Opacity)
			}
		}
		m.advance(c.Advance / 1000)
	}
}
