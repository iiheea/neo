package rainui

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/hajimehoshi/ebiten/v2/text/v2"
)

func TestSourceRunCachePreservesPositionsAcrossEviction(t *testing.T) {
	f, err := loadFonts()
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	key := fontKey{fontSizeKey(15.625), 600, false}
	face := f.weight(15.625, 600, false)
	first := f.cssGlyphRun("Rain 123 / 设R", key, face, 1)
	if len(first) == 0 || !cssRunMatches(first, text.AppendLazyGlyphs(nil, "Rain 123 / 设R", face, nil)) {
		t.Fatal("source cluster identities lost")
	}
	again := f.cssGlyphRun("Rain 123 / 设R", key, face, 1)
	if &first[0] != &again[0] {
		t.Fatal("unchanged run was shaped again")
	}
	// Same device font size can come from different CSS sizes/DPR. The source
	// hundredth-pixel truncation precedes DPR, so these must not share a run.
	scaled := f.cssGlyphRun("Rain 123 / 设R", key, face, 1.25)
	if &scaled[0] == &first[0] {
		t.Fatal("different source DPI aliased shaped positions")
	}
	for i := range 600 {
		s := fmt.Sprintf("server-%d-%s", i, strings.Repeat("x", i%70))
		f.cssGlyphRun(s, key, face, 1)
		if len(f.cssRuns) > 128 || f.cssRunGlyphs > 4096 {
			t.Fatal("unbounded shaped run cache")
		}
	}
	if !reflect.DeepEqual(first, f.cssGlyphRun("Rain 123 / 设R", key, face, 1)) {
		t.Fatal("eviction changed original positions")
	}
	before := len(f.cssRuns)
	if f.cssGlyphRun(strings.Repeat("x", 513), key, face, 1) != nil || len(f.cssRuns) != before {
		t.Fatal("arbitrary long value retained")
	}
	if f.cssGlyphRun("a\nb", key, face, 1) != nil {
		t.Fatal("single-line positioning changed multiline layout")
	}
	f.close()
	if len(f.cssRuns) != 0 || len(f.latinFaces) != 0 || f.systemLatin != nil || f.systemLight != nil || f.systemMonoLatin != nil {
		t.Fatal("source font/cache owners retained at close")
	}
}

func TestOriginalTextFixturesStayComplete(t *testing.T) {
	for path, count := range map[string]int{"testdata/latin-white-source.json.gz": 1105, "testdata/latin-colored-source.json.gz": 9600, "testdata/latin-dom-source.json.gz": 4320, "testdata/latin-dpr-source.json.gz": 3840, "testdata/mono-white-source.json.gz": 663, "testdata/mono-colored-source.json.gz": 3456, "testdata/mono-y-source.json.gz": 2304, "testdata/mono-dom-source.json.gz": 1152, "testdata/mono-tracked-source.json.gz": 192} {
		ref, err := readSourceTextReference(path)
		if err != nil || len(ref.Glyphs) != count {
			t.Fatal("incomplete original text evidence", path, err)
		}
		if len(ref.FontHashes) == 0 {
			t.Fatal("source text missing font identity", path)
		}
	}
}

func TestSourceGlyphFamilyCacheDoesNotAliasWeightsOrAlternates(t *testing.T) {
	f, err := loadFonts()
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	key := fontKey{fontSizeKey(15.625), 600, false}
	proportional := f.cssGlyphRun("111", key, f.weight(15.625, 600, false), 1)
	tabular := f.cssGlyphRun("111", key, f.tabular(15.625, 600), 1)
	if len(proportional) != 3 || len(tabular) != 3 || reflect.DeepEqual(proportional, tabular) {
		t.Fatal("tabular feature lost or aliased")
	}
	regular := f.sourceLatinFace(fontKey{key.size, 400, false})
	semibold := f.sourceLatinFace(key)
	mono := f.sourceLatinFace(fontKey{key.size, 600, true})
	if mono == nil || mono == semibold || mono.fonts == semibold.fonts {
		t.Fatal("source Cascadia/Segoe owners aliased")
	}
	monoKey := fontKey{key.size, 600, true}
	monoRun := f.cssGlyphRun("111", monoKey, f.weight(15.625, 600, true), 1)
	if len(monoRun) != 3 || reflect.DeepEqual(monoRun, proportional) {
		t.Fatal("monospace run aliased proportional digits")
	}
	if regular == semibold || f.sourceLatinFace(fontKey{key.size, 620, false}) != semibold {
		t.Fatal("named weights not shared exactly")
	}
	if f.weight(12, 300, false) == f.weight(12, 350, false) || cjkKey(fontSizeKey(12), 300, false) == cjkKey(fontSizeKey(12), 350, false) {
		t.Fatal("original Chinese Light fallback lost")
	}
}
