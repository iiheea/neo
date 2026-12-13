package rainui

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"testing"
)

func TestNamedLatinGlyphsAgainstOriginalCanvas(t *testing.T) {
	ref, e := readSourceTextReference("testdata/latin-white-source.json.gz")
	if e != nil {
		t.Fatal(e)
	}
	for name, hash := range ref.FontHashes {
		data, err := os.ReadFile(filepath.Join(os.Getenv("WINDIR"), "Fonts", name))
		if err != nil || fmt.Sprintf("%x", sha256.Sum256(data)) != hash {
			t.Fatal("independent source font changed", name, err)
		}
	}
	f, e := newDWFontFamilyWeights("Segoe UI Variable Text", false, []int32{300, 350, 400, 600, 700})
	if e != nil {
		t.Fatal(e)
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
			t.Fatal("unknown source weight", c.Weight)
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

func TestChineseWeightSelectionAgainstOriginalPlatformFonts(t *testing.T) {
	data, err := os.ReadFile("testdata/cjk-weight-source.json")
	if err != nil {
		t.Fatal(err)
	}
	var samples []struct {
		Weight int
		Fonts  []struct{ FamilyName, PostScriptName string }
	}
	if err = json.Unmarshal(data, &samples); err != nil || len(samples) != 7 {
		t.Fatal("incomplete independent Chinese weight selection", err)
	}
	instances := map[string]int{"MicrosoftYaHeiUILight": 300, "MicrosoftYaHeiUI": 400, "MicrosoftYaHeiUI-Bold": 700}
	for _, s := range samples {
		if len(s.Fonts) != 1 || cjkKey(fontSizeKey(12), s.Weight, false).weight != instances[s.Fonts[0].PostScriptName] {
			t.Fatal("source Chinese weight differs", s)
		}
	}
}
