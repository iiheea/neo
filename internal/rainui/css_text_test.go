package rainui

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hajimehoshi/ebiten/v2/text/v2"
)

func TestSegoeTextNamedWeightsAgainstOriginalPlatformFonts(t *testing.T) {
	b, err := os.ReadFile("testdata/font-weight-source.json")
	if err != nil {
		t.Fatal(err)
	}
	var source struct {
		FontHash string
		Samples  []struct {
			Weight int
			Width  float64
			Fonts  []struct{ PostScriptName string }
		}
	}
	if err = json.Unmarshal(b, &source); err != nil || len(source.Samples) != 29 {
		t.Fatal("incomplete independent platform selection", err)
	}
	fontBytes, err := os.ReadFile(filepath.Join(os.Getenv("WINDIR"), "Fonts", "SegUIVar.ttf"))
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(fontBytes)) != source.FontHash {
		t.Fatal("system font differs from measured original", err)
	}
	f, err := loadFonts()
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	instances := map[string]int{"Segoe-UI-Variable-Text-Light": 300, "Segoe-UI-Variable-Text-Semilight": 350, "Segoe-UI-Variable-Text": 400, "Segoe-UI-Variable-Text-Semibold": 600, "Segoe-UI-Variable-Text-Bold": 700}
	for _, s := range source.Samples {
		if len(s.Fonts) != 1 || segoeTextWeight(s.Weight) != instances[s.Fonts[0].PostScriptName] {
			t.Fatalf("weight %d selected a different named Text face", s.Weight)
		}
		width := math.Ceil(f.cssTextWidth("Rain · Tokyo", 14, s.Weight, false)*64) / 64
		if width != s.Width {
			t.Errorf("weight %d width %.10f vs original %.10f", s.Weight, width, s.Width)
		}
		face := f.variableFace(14, float32(s.Weight))
		selected := f.variableFace(14, float32(instances[s.Fonts[0].PostScriptName]))
		if text.Advance("Rain · Tokyo", face) != text.Advance("Rain · Tokyo", selected) {
			t.Errorf("weight %d painted with a different instance than measured", s.Weight)
		}
	}
}

func TestSettingsInlineWidthsAgainstFullProductionDOM(t *testing.T) {
	data, err := os.ReadFile("testdata/settings-inline-source.json")
	if err != nil {
		t.Fatal(err)
	}
	var source struct {
		Samples []struct {
			Text       string
			Size       float64
			Weight     int
			Tabular    bool
			Width, Box float64
		}
	}
	if err = json.Unmarshal(data, &source); err != nil || len(source.Samples) != 7 {
		t.Fatal("incomplete independent source", err)
	}
	f, err := loadFonts()
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	for _, s := range source.Samples {
		width := f.cssTextWidth(s.Text, s.Size, s.Weight, s.Tabular)
		if math.Abs(width-s.Width) > 1e-7 {
			t.Fatalf("%q: %.10f vs original %.10f", s.Text, width, s.Width)
		}
		pad := 22.0
		if s.Tabular {
			pad = 16
		}
		if box := math.Ceil(width*64)/64 + pad; box != s.Box {
			t.Fatalf("%q box %v vs original %v", s.Text, box, s.Box)
		}
	}
	// Fractional sizes must change both the painted face and measured width.
	if text.Advance("0.2.0-dev", f.tabular(10.5, 600)) >= text.Advance("0.2.0-dev", f.tabular(11, 600)) {
		t.Fatal("fractional native face still rounded up")
	}
	// Fractional system scale can produce two sizes inside one old quarter-
	// pixel cache bucket. Each must keep its own independently shaped width.
	first := f.cssTextWidth("0.2.0-dev", 10.5, 600, true)
	nearby := f.cssTextWidth("0.2.0-dev", 10.6, 600, true)
	clear(f.cssWidths)
	if nearby <= first || nearby != f.cssTextWidth("0.2.0-dev", 10.6, 600, true) {
		t.Fatal("nearby fractional sizes aliased a cached inline width")
	}
	for i := range 300 {
		f.cssTextWidth(strings.Repeat("x", i%15+1)+string(rune(0x4e00+i)), 11, 600, false)
	}
	if len(f.cssWidths) > 256 {
		t.Fatal("unbounded inline width cache")
	}
	before := len(f.cssWidths)
	f.cssTextWidth(strings.Repeat("long", 200), 11, 600, false)
	if len(f.cssWidths) != before {
		t.Fatal("arbitrary long value retained in width cache")
	}
}
