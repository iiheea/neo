package rainui

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"image"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/hajimehoshi/ebiten/v2/text/v2"
	"golang.org/x/image/math/fixed"
)

func TestSystemSansGlyphsAgainstOriginalCanvas(t *testing.T) {
	data, err := os.ReadFile("testdata/sans-glyph-source.json")
	if err != nil {
		t.Fatal(err)
	}
	var ref struct {
		Gamma      float64
		FontHashes map[string]string
		Glyphs     []struct {
			Size            float64
			Weight          int
			Rune            rune
			Width, DOMWidth float64
			Bounds          [4]int
			Alpha           []byte
			Fonts           []struct{ FamilyName, PostScriptName string }
		}
	}
	if err = json.Unmarshal(data, &ref); err != nil || len(ref.Glyphs) != 414 {
		t.Fatal("incomplete independent sans glyph reference", err)
	}
	for name, hash := range ref.FontHashes {
		bytes, err := os.ReadFile(filepath.Join(os.Getenv("WINDIR"), "Fonts", name))
		if err != nil || fmt.Sprintf("%x", sha256.Sum256(bytes)) != hash {
			t.Fatal("system font differs from the independent original reference", name, err)
		}
	}
	f, err := loadFonts()
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	f.systemSans.setCoverageGamma(ref.Gamma)
	for _, c := range ref.Glyphs {
		if len(c.Fonts) != 1 || c.Fonts[0].FamilyName != "Microsoft YaHei UI" {
			t.Fatal("source fallback changed", c.Fonts)
		}
		f.weight(c.Size, c.Weight, false)
		face := f.cjkFaces[cjkKey(fontSizeKey(c.Size), c.Weight, false)].(*text.GoXFace).UnsafeInternal().(*dwMonoFace)
		dr, mask, at, advance, ok := face.Glyph(fixed.P(5, 32), c.Rune)
		if !ok || float64(advance)/64 != c.DOMWidth {
			t.Fatalf("%c %gpx: advance %g vs original DOM %g", c.Rune, c.Size, float64(advance)/64, c.DOMWidth)
		}
		bounds := image.Rect(c.Bounds[0], c.Bounds[1], c.Bounds[2], c.Bounds[3])
		if len(c.Alpha) != bounds.Dx()*bounds.Dy() {
			t.Fatal("incomplete source mask")
		}
		for y := 0; y < 48; y++ {
			for x := 0; x < 48; x++ {
				var got, want uint8
				if image.Pt(x, y).In(dr) {
					_, _, _, a := mask.At(x-dr.Min.X+at.X, y-dr.Min.Y+at.Y).RGBA()
					got = uint8(a >> 8)
				}
				if image.Pt(x, y).In(bounds) {
					want = c.Alpha[(y-bounds.Min.Y)*bounds.Dx()+x-bounds.Min.X]
				}
				if got != want {
					t.Fatalf("%c %gpx weight%d (%d,%d): %d vs original %d", c.Rune, c.Size, c.Weight, x, y, got, want)
				}
			}
		}
	}
}

func TestOverviewHeadingBaselineAgainstOriginalDOM(t *testing.T) {
	data, err := os.ReadFile("testdata/overview-heading-source.json")
	if err != nil {
		t.Fatal(err)
	}
	var ref struct {
		Cases []struct {
			Width    int
			DPR      float64
			Headings []struct {
				Text     string
				Baseline float64
				Head     struct{ X, Y, W, H float64 }
			}
		}
	}
	if err = json.Unmarshal(data, &ref); err != nil || len(ref.Cases) != 12 {
		t.Fatal("incomplete independent heading reference", err)
	}
	for _, c := range ref.Cases {
		if len(c.Headings) != 5 {
			t.Fatal("incomplete original headings")
		}
		for _, h := range c.Headings {
			row := rect{h.Head.X, h.Head.Y, h.Head.W, h.Head.H}
			if got := overviewHeadingBaseline(row); got != h.Baseline {
				t.Fatalf("%s at %d/%g: baseline %g vs original %g", h.Text, c.Width, c.DPR, got, h.Baseline)
			}
		}
	}
}

func TestFontCachePreservesCSSDeviceSize(t *testing.T) {
	f, err := loadFonts()
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	for _, size := range []float64{12.5, 13.75, 15.625, 16.5, 18.75, 19.53125} {
		f.weight(size, 600, false)
		face := f.cjkFaces[cjkKey(fontSizeKey(size), 700, false)].(*text.GoXFace).UnsafeInternal().(*dwMonoFace)
		if face.size != math.Round(size*64)/64 {
			t.Fatalf("font cache rounded %g to %g", size, face.size)
		}
	}
	if fontSizeKey(15.625) == fontSizeKey(15.75) {
		t.Fatal("distinct original sizes alias")
	}
}
