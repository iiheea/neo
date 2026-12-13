package rainui

import "testing"

func TestEmptySourceGlyphMemoUsesSuccessfulNativeResultOnly(t *testing.T) {
	f, err := newDWFontFamilyWeights("Segoe UI Variable Text", false, []int32{400, 600})
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	face := f.face(17, false).(*dwMonoFace)
	space := face.glyph(' ')
	if !space.ok {
		t.Fatal("real space glyph missing")
	}
	key := sourceGlyphKey{font: cjkFontKey{size: 1088}, phase: 2, luminance: 7, latinWeight: 400, glyphID: space.index}
	original := f.analysis
	calls, fail := 0, false
	f.analysis = func(factory *dwObject, run *dwGlyphRun, matrix uintptr, mode, measure, grid, antialias uint32, x, y float32, analysis **dwObject) uintptr {
		calls++
		if fail {
			return uintptr(uint32(0x80004005))
		}
		return original(factory, run, matrix, mode, measure, grid, antialias, x, y, analysis)
	}
	var g Game
	for i := 0; i < 1000; i++ {
		if glyph := g.sourceGlyph(face, key); glyph != nil {
			t.Fatal("empty source produced a visible glyph")
		}
	}
	if calls != 1 || len(g.sourceGlyphs) != 0 {
		t.Fatalf("1000 identical empty masks used %d native calls and %d images", calls, len(g.sourceGlyphs))
	}
	if allocations := testing.AllocsPerRun(1000, func() { g.sourceGlyph(face, key) }); allocations != 0 {
		t.Fatalf("warm empty lookup allocates: %g", allocations)
	}
	other := key
	other.phase = 3
	g.sourceGlyph(face, other)
	other.luminance = 6
	g.sourceGlyph(face, other)
	if calls != 3 {
		t.Fatal("distinct source keys were incorrectly merged", calls)
	}
	other.phase = 1
	fail = true
	g.sourceGlyph(face, other)
	g.sourceGlyph(face, other)
	if calls != 5 || g.emptyGlyphs.contains(other) {
		t.Fatal("failed native mask was cached instead of retried", calls)
	}
	fail = false
	g.sourceGlyph(face, other)
	g.sourceGlyph(face, other)
	if calls != 6 {
		t.Fatal("native mask did not recover and become reusable", calls)
	}
	g.releaseSourceGlyphs()
	g.sourceGlyph(face, key)
	if calls != 7 {
		t.Fatal("releasing source glyphs retained stale empty keys", calls)
	}
}

func TestEmptyGlyphMemoStaysFixedAndEvictsOldResults(t *testing.T) {
	var memo emptyGlyphMemo
	for i := 1; i <= 1000; i++ {
		key := sourceGlyphKey{glyphID: uint16(i)}
		memo.add(key)
		if memo.count > 8 || !memo.contains(key) {
			t.Fatal("fixed memo grew or failed to remember its latest result")
		}
		if i > 8 && memo.contains(sourceGlyphKey{glyphID: uint16(i - 8)}) {
			t.Fatal("memo retained an evicted result")
		}
	}
}
