package rainui

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"image"
	"math"
	"os"
	"testing"
)

func TestNamedMonoGlyphsAgainstOriginalCanvas(t *testing.T) {
	ref, err := readSourceTextReference("testdata/mono-white-source.json.gz")
	if err != nil {
		t.Fatal(err)
	}
	for name, hash := range ref.FontHashes {
		data, err := readSourceFontFile(name)
		if err != nil || fmt.Sprintf("%x", sha256.Sum256(data)) != hash {
			t.Fatal("independent source font changed", name, err)
		}
	}
	f, err := newDWFontFamilyWeights("Cascadia Mono", false, []int32{400, 600, 700})
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	f.contrast = ref.Contrast
	f.setCoverageGamma(ref.Gamma)
	for i, c := range ref.Glyphs {
		index := -1
		for j, w := range f.weights {
			if int(w) == c.Weight {
				index = j
			}
		}
		if index < 0 {
			t.Fatal("unknown original weight", c.Weight)
		}
		face := &dwMonoFace{fonts: f, size: c.Size, index: index, glyphs: map[rune]dwGlyph{}}
		dr, mask, _, _, ok := face.glyphMask(5, 40, c.Rune, &f.coverage)
		if !ok {
			t.Fatal("missing", c.Rune)
		}
		wantRect := image.Rect(c.Bounds[0], c.Bounds[1], c.Bounds[2], c.Bounds[3])
		for y := 0; y < 64; y++ {
			for x := 0; x < 64; x++ {
				var got, want byte
				if image.Pt(x, y).In(dr) {
					_, _, _, a := mask.At(x-dr.Min.X, y-dr.Min.Y).RGBA()
					got = byte(a >> 8)
				}
				if image.Pt(x, y).In(wantRect) {
					want = c.Alpha[(y-c.Bounds[1])*wantRect.Dx()+x-c.Bounds[0]]
				}
				if got != want {
					t.Fatalf("mask %d %c %g/%d (%d,%d) %d vs %d", i, c.Rune, c.Size, c.Weight, x, y, got, want)
				}
			}
		}
	}
	t.Log("exact independent masks", len(ref.Glyphs))
}

func TestTrackedIPWidthAgainstOriginalDOM(t *testing.T) {
	ref, err := readSourceTextReference("testdata/mono-tracked-source.json.gz")
	if err != nil {
		t.Fatal(err)
	}
	f, err := loadFonts()
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	for _, c := range ref.Glyphs {
		g := &Game{fonts: f, scale: c.DPR}
		got := g.heroStatusWidth(c.Text, c.Size/c.DPR)
		if math.Abs(got-c.DOMWidth) > 1e-7 {
			t.Fatalf("%q %gpx DPR%g width %g vs original %g", c.Text, c.Size/c.DPR, c.DPR, got, c.DOMWidth)
		}
	}
}

func TestMonoWeightSelectionAgainstOriginalPlatformFonts(t *testing.T) {
	data, err := os.ReadFile("testdata/mono-weight-source.json")
	if err != nil {
		t.Fatal(err)
	}
	var samples []struct {
		Weight int
		Fonts  []struct{ FamilyName, PostScriptName string }
	}
	if err = json.Unmarshal(data, &samples); err != nil || len(samples) != 12 {
		t.Fatal("incomplete independent weight selection", err)
	}
	instances := map[string]int{"CascadiaMonoRoman-Light": 300, "CascadiaMonoRoman-SemiLight": 350, "CascadiaMonoRoman": 400, "CascadiaMonoRoman-SemiBold": 600, "CascadiaMonoRoman-Bold": 700}
	for _, s := range samples {
		if len(s.Fonts) != 1 || s.Fonts[0].FamilyName != "Cascadia Mono" || segoeTextWeight(s.Weight) != instances[s.Fonts[0].PostScriptName] {
			t.Fatal("original monospace weight differs", s)
		}
	}
}
