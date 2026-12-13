package rainui

import (
	"encoding/json"
	"os"
	"testing"
)

func TestChromeBoxesMatchCompleteOriginalDOMExactly(t *testing.T) {
	data, err := os.ReadFile("testdata/chrome-source.json")
	if err != nil {
		t.Fatal(err)
	}
	var ref struct {
		FullDOM bool
		Frames  []struct {
			Width, DPR float64
			Measured   map[string]struct {
				X, Y, W, H, Baseline float64
			}
		}
	}
	if err := json.Unmarshal(data, &ref); err != nil {
		t.Fatal(err)
	}
	if !ref.FullDOM || len(ref.Frames) != 16 {
		t.Fatal("missing independent original header geometry")
	}
	fonts, err := loadFonts()
	if err != nil {
		t.Fatal(err)
	}
	defer fonts.close()
	for _, frame := range ref.Frames {
		g := &Game{w: frame.Width, scale: frame.DPR, fonts: fonts, check: &visualCheck{}}
		l := g.layoutChrome(225, "概览")
		g.recordChromeGeometry(l)
		for selector, want := range frame.Measured {
			got := g.check.geometryRects[selector]
			if len(got) != 1 || got[0] != (geometryBox{want.X, want.Y, want.W, want.H}) {
				t.Errorf("%gpx DPR%g %s: %v want %v", frame.Width, frame.DPR, selector, got, want)
			}
		}
		if l.titleBaseline != frame.Measured[".page-crumb"].Baseline || l.wallpaperBaseline != frame.Measured["#wallpaper-label"].Baseline {
			t.Errorf("DPR%g original inline baselines do not match", frame.DPR)
		}
	}
}
