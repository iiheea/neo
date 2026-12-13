package rainui

import (
	"encoding/json"
	"math"
	"os"
	"testing"
)

func TestSourceSlidersReverseAndSettleWithoutUnboundedRedraw(t *testing.T) {
	x, v, at := 0.0, 0.0, 0.0
	for range 9 {
		stepVerticalSlider(&x, &v, 4, &at, 1.0/60)
	}
	before := x
	stepVerticalSlider(&x, &v, 0, &at, 1.0/60)
	if math.Abs(x-before) > .4 {
		t.Fatal("vertical reversal jumped")
	}
	for range 100 {
		stepVerticalSlider(&x, &v, 0, &at, 1.0/60)
	}
	if x != 0 || v != 0 || stepVerticalSlider(&x, &v, 0, &at, 1.0/60) {
		t.Fatal("settled slider keeps refreshing")
	}
	s := segmentMotion{}
	s.to(2)
	for range 9 {
		s.step(1.0 / 60)
	}
	before = s.position
	s.to(0)
	s.step(1.0 / 60)
	if math.Abs(s.position-before) > .3 {
		t.Fatal("horizontal reversal jumped")
	}
	for range 100 {
		s.step(1.0 / 60)
	}
	if s.position != 0 || s.velocity != 0 || s.step(1.0/60) {
		t.Fatal("settled segment keeps refreshing")
	}
}
func TestPageEntryAndSliderKeyframes(t *testing.T) {
	if pageEase(0) != 0 || pageEase(1) != 1 {
		t.Fatal("page entry endpoint")
	}
	before := 0.0
	for i := range 101 {
		v := pageEase(float64(i) / 100)
		if v < before || v > 1 {
			t.Fatal("entry overshoot")
		}
		before = v
	}
	for _, vertical := range []bool{true, false} {
		sx, sy := sliderScale(.3, vertical)
		if sx != 1 || sy != 1 {
			t.Fatal("lens retained squeeze")
		}
	}
	b, err := os.ReadFile("testdata/slider-motion-source.json")
	if err != nil {
		t.Fatal(err)
	}
	var source struct {
		Scale map[string][]struct{ Time, Value float64 }
		Page  float64
	}
	if json.Unmarshal(b, &source) != nil {
		t.Fatal("invalid motion reference")
	}
	for name, rows := range source.Scale {
		for _, row := range rows {
			vertical := name == "verticalX" || name == "verticalY"
			x, y := sliderScale(row.Time, vertical)
			got := x
			if name == "verticalY" || name == "horizontalY" {
				got = y
			}
			if math.Abs(got-row.Value) > .0001 {
				t.Fatalf("%s at %.3f differs from bundled Motion: %.6f %.6f", name, row.Time, got, row.Value)
			}
		}
	}
	if math.Abs(pageEase(.5)-source.Page) > .00001 {
		t.Fatal("page easing differs from source")
	}
}
