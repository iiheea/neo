package rainui

import (
	"crypto/sha256"
	"fmt"
	"image"
	"math"
	"os"
	"path/filepath"
	"testing"
)

func TestSourceColoredGlyphsAndPhases(t *testing.T) {
	ref, err := readSourceTextReference("testdata/colored-glyph-source.json.gz")
	if err != nil {
		t.Fatal(err)
	}
	for name, hash := range ref.FontHashes {
		data, err := os.ReadFile(filepath.Join(os.Getenv("WINDIR"), "Fonts", name))
		if err != nil || fmt.Sprintf("%x", sha256.Sum256(data)) != hash {
			t.Fatal("independent reference font changed", name, err)
		}
	}
	fonts := map[bool]*dwMonoFonts{}
	for _, mono := range []bool{false, true} {
		name := "Microsoft YaHei UI"
		if mono {
			name = "NSimSun"
		}
		f, e := newDWFontFamily(name, mono)
		if e != nil {
			t.Fatal(e)
		}
		defer f.close()
		f.contrast = ref.Contrast
		f.setCoverageGamma(ref.Gamma)
		fonts[mono] = f
	}
	for i, c := range ref.Glyphs {
		f := fonts[c.Family == "NSimSun"]
		face := f.face(c.Size, c.Weight >= 550).(*dwMonoFace)
		x, y, phase := sourceGlyphOrigin(c.X, c.Y)
		lut := &f.colorCoverage[sourcePaintLuminance(c.RGB[0], c.RGB[1], c.RGB[2])]
		dr, mask, _, _, ok := face.glyphMask(float32(phase)/4, 0, c.Rune, lut)
		if !ok {
			t.Fatal("missing original glyph", i)
		}
		bounds := image.Rect(c.Bounds[0], c.Bounds[1], c.Bounds[2], c.Bounds[3])
		if len(c.Alpha) != bounds.Dx()*bounds.Dy() {
			t.Fatal("invalid independent mask", i)
		}
		for py := 0; py < 64; py++ {
			for px := 0; px < 64; px++ {
				var got, want uint8
				if image.Pt(px-x, py-y).In(dr) {
					_, _, _, a := mask.At(px-x-dr.Min.X, py-y-dr.Min.Y).RGBA()
					got = uint8(math.Round(float64(a>>8) * c.Opacity))
				}
				if image.Pt(px, py).In(bounds) {
					want = c.Alpha[(py-bounds.Min.Y)*bounds.Dx()+px-bounds.Min.X]
				}
				if got != want {
					t.Fatalf("source case%d %c %gpx opacity%g origin%g,%g at%d,%d: %d vs%d", i, c.Rune, c.Size, c.Opacity, c.X, c.Y, px, py, got, want)
				}
			}
		}
	}
}
