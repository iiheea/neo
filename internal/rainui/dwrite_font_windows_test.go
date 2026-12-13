package rainui

import (
	"encoding/json"
	"image"
	"math"
	"os"
	"testing"

	"golang.org/x/image/math/fixed"
)

// Measure complete system-font ownership, including parsing, without GPU
// rendering or retaining results between iterations. This is startup cost,
// not a resident-memory or display-frame-rate benchmark.
func BenchmarkSystemFontOwner(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		f, err := loadFonts()
		if err != nil {
			b.Fatal(err)
		}
		f.close()
	}
}

func TestSystemMonoGlyphsAgainstProductionCanvas(t *testing.T) {
	data, err := os.ReadFile("testdata/mono-glyph-source.json")
	if err != nil {
		t.Fatal(err)
	}
	var source struct {
		Gamma  float64
		Glyphs []struct {
			Size   float64
			Rune   rune
			Bounds [4]int
			Alpha  []byte
		}
	}
	if err = json.Unmarshal(data, &source); err != nil || len(source.Glyphs) != 15 {
		t.Fatal("incomplete original Canvas glyph evidence", err)
	}
	f, err := newDWMonoFonts()
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	// Reproduce the recorded reference display setting independently of the
	// test machine's current text gamma. This is not a new product default.
	f.setCoverageGamma(source.Gamma)
	for _, glyph := range source.Glyphs {
		face := f.face(glyph.Size, true)
		dr, mask, at, _, ok := face.Glyph(fixed.P(5, 40), glyph.Rune)
		if !ok {
			t.Fatalf("missing %c at %v", glyph.Rune, glyph.Size)
		}
		bounds := image.Rect(glyph.Bounds[0], glyph.Bounds[1], glyph.Bounds[2], glyph.Bounds[3])
		index := 0
		for y := 0; y < 60; y++ {
			for x := 0; x < 80; x++ {
				want := uint8(0)
				if image.Pt(x, y).In(bounds) {
					want = glyph.Alpha[index]
					index++
				}
				got := uint8(0)
				if image.Pt(x, y).In(dr) {
					_, _, _, a := mask.At(x-dr.Min.X+at.X, y-dr.Min.Y+at.Y).RGBA()
					got = uint8(a >> 8)
				}
				if got != want {
					t.Fatalf("%c %vpx (%d,%d): %d vs original %d", glyph.Rune, glyph.Size, x, y, got, want)
				}
			}
		}
		face.Close()
	}
}

func TestHeroStatusAdvanceAgainstProductionDOM(t *testing.T) {
	f, err := loadFonts()
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	data, err := os.ReadFile("testdata/mono-advance-source.json")
	if err != nil {
		t.Fatal(err)
	}
	var source struct {
		Frames []struct{ Size, DOMWidth float64 }
	}
	if err = json.Unmarshal(data, &source); err != nil || len(source.Frames) != 5 {
		t.Fatal("incomplete DOM width evidence", err)
	}
	for _, c := range source.Frames {
		g := &Game{fonts: f, scale: 1}
		got := g.heroStatusWidth("未连接", c.Size)
		if math.Abs(got-c.DOMWidth) > 1e-7 {
			t.Fatalf("%vpx: %v vs DOM %v", c.Size, got, c.DOMWidth)
		}
	}
}
