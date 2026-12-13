package rainui

import (
	"image"
	"io"
	"os"
	"path/filepath"
	"rain/internal/client"
	"rain/internal/kernel"
	"rain/internal/platform"
	"testing"

	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/text/v2"
	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
)

func TestSharedChineseFacesPreserveOriginalFontMetrics(t *testing.T) {
	f, err := loadFonts()
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	// The original parser loaded the entire TTC, but used this same index.
	for _, weight := range []int{400, 600} {
		for _, mono := range []bool{false, true} {
			name := "msyh.ttc"
			if weight >= 550 {
				name = "msyhbd.ttc"
			}
			if mono && f.systemMono != nil {
				name = "simsun.ttc"
			}
			data, err := os.ReadFile(filepath.Join(os.Getenv("WINDIR"), "Fonts", name))
			if err != nil {
				t.Fatal(err)
			}
			collection, err := opentype.ParseCollection(data)
			if err != nil {
				t.Fatal(err)
			}
			source, err := collection.Font(1)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := opentype.NewFace(source, &opentype.FaceOptions{Size: 12, DPI: 72, Hinting: font.HintingVertical})
			if err != nil {
				t.Fatal(err)
			}
			var reference font.Face = raw
			var system *dwMonoFonts
			if mono && f.systemMono != nil {
				system, err = newDWMonoFonts()
				if err != nil {
					t.Fatal(err)
				}
				reference = system.face(12, weight >= 550)
			}
			face := text.NewGoXFace(reference)
			for _, w := range []int{weight, weight + 20, weight + 40} {
				for _, str := range []string{"概览与节点", "真实内存占用", "訂閱詳細資訊"} {
					if got, want := text.Advance(str, f.weight(12, w, mono)), text.Advance(str, face); got != want {
						t.Fatalf("font metric changed for %s: %v/%v", str, got, want)
					}
				}
			}
			raw.Close()
			if system != nil {
				reference.(io.Closer).Close()
				system.close()
			}
		}
	}
	wantFaces := 2
	if f.systemMono != nil {
		wantFaces += 2 // regular and Windows-simulated bold must not alias.
	}
	if len(f.cjkFaces) != wantFaces {
		t.Fatalf("same-size Chinese faces not shared: %d", len(f.cjkFaces))
	}
	if f.variable != nil && len(f.files) != 0 {
		t.Fatal("unused outline fonts were loaded alongside the source system families")
	}
}

func TestDataOnlyUpdatesDoNotInvalidatePageLayout(t *testing.T) {
	for _, modal := range []string{"", "kernel"} {
		for _, change := range []string{"memory", "traffic", "logs"} {
			g := &Game{page: 0, view: client.View{Modal: modal}}
			next := g.view
			switch change {
			case "memory":
				next.Memory.Host = platform.MemoryValue{Known: true, Bytes: 123 << 20}
			case "traffic":
				next.Telemetry.Traffic.Version++
			case "logs":
				next.LogVersion++
			}
			g.acceptView(next)
			if g.dirty || !g.pointerDirty || (modal == "kernel" && !g.modalLayerDirty) {
				t.Fatalf("%s/%s invalidation: full=%v pointer=%v modal=%v", modal, change, g.dirty, g.pointerDirty, g.modalLayerDirty)
			}
		}
	}
	g := &Game{page: 4, view: client.View{Modal: "kernel"}}
	next := g.view
	next.Memory.Host = platform.MemoryValue{Known: true, Bytes: 10 << 20}
	g.acceptView(next)
	if g.dirty || !g.modalLayerDirty {
		t.Fatal("memory details invalidated the settings page")
	}
	g = &Game{page: 0}
	next = g.view
	next.Status.Phase = kernel.Running
	g.acceptView(next)
	if !g.dirty {
		t.Fatal("connection status failed to refresh layout")
	}
}

func TestMissingAssetsDoNotGrowLookupCache(t *testing.T) {
	g := &Game{}
	for range 100 {
		if g.asset("vector-only-fallback") != nil {
			t.Fatal("missing asset resolved")
		}
	}
	if len(g.icons) != 0 {
		t.Fatal("missing lookup retained entries")
	}
	if allocs := testing.AllocsPerRun(100, func() { g.asset("vector-only-fallback") }); allocs != 0 {
		t.Fatalf("missing lookups allocate: %v", allocs)
	}
}

func TestImageCacheBudgetsEvictOldEntriesIndividually(t *testing.T) {
	g := &Game{cacheFrameStart: 100, cacheBudgetDirty: true, metalBufferCache: map[[2]int]*metalBuffers{}, masks: map[maskKey]*ebiten.Image{}, maskUsed: map[maskKey]uint64{}, metalSprites: map[metalSpriteKey]metalSprite{}}
	for i := 0; i < 9; i++ {
		g.metalBufferCache[[2]int{i, 1}] = &metalBuffers{used: uint64(i + 1), mask: ebiten.NewImage(4, 4)}
	}
	active := g.metalBufferCache[[2]int{0, 1}]
	active.used = 100
	g.trimImageCaches()
	if len(g.metalBufferCache) != 8 || g.metalBufferCache[[2]int{0, 1}] != active || g.metalBufferCache[[2]int{1, 1}] != nil {
		t.Fatal("buffer eviction dropped active entry or did not pick oldest")
	}
	for i := 0; i < 4; i++ {
		key := maskKey{s: string(rune('a' + i))}
		g.masks[key], g.maskUsed[key] = ebiten.NewImage(513, 512), uint64(i+1)
	}
	g.cacheBudgetDirty = true
	g.trimImageCaches()
	if len(g.masks) != 3 || g.masks[maskKey{s: "a"}] != nil {
		t.Fatal("text mask byte budget did not evict oldest only")
	}
	g.disposeMetal()
	for _, img := range g.masks {
		img.Dispose()
	}
	img := ebiten.NewImageWithOptions(image.Rect(100, 200, 104, 205), nil)
	defer img.Dispose()
	if bytes := imageBytes(img); bytes != 80 {
		t.Fatalf("image size counted origin rather than content: %d", bytes)
	}
}

func TestSharedBudgetProtectsWholeActiveFrameAndReclaimsAfterIt(t *testing.T) {
	g := &Game{cacheClock: 20, cacheFrameStart: 10, frames: 1, cacheBudgetDirty: true,
		metalBufferCache: map[[2]int]*metalBuffers{}, textShadows: map[textShadowKey]*textShadowImage{}}
	defer g.disposeMetal()
	defer g.releaseTextShadows()
	// Each pool fits its own former limit; together they exceed 24 MiB.
	for i := range 5 {
		g.metalBufferCache[[2]int{i, 0}] = &metalBuffers{used: uint64(10 + i), mask: ebiten.NewImage(1024, 1024)}
	}
	key := textShadowKey{text: "inactive"}
	g.textShadows[key] = &textShadowImage{used: 1, bytes: 8 << 20, image: ebiten.NewImage(2048, 1024)}
	g.textShadowBytes = 8 << 20
	g.trimImageCaches()
	if len(g.metalBufferCache) != 5 || len(g.textShadows) != 0 || g.textShadowBytes != 0 {
		t.Fatal("shared budget did not evict older cache while preserving every active buffer")
	}
	g.metalBufferCache[[2]int{5, 0}] = &metalBuffers{used: 15, mask: ebiten.NewImage(1025, 1024)}
	g.cacheBudgetDirty = true
	g.trimImageCaches()
	if len(g.metalBufferCache) != 6 || g.cacheBudgetRetry == 0 {
		t.Fatal("active working set was evicted or failed to request later reclamation")
	}
	g.cacheFrameStart = 30
	g.frames = g.cacheBudgetRetry
	g.metalBufferCache[[2]int{5, 0}].used = 30
	g.trimImageCaches()
	if len(g.metalBufferCache) != 5 || g.metalBufferCache[[2]int{0, 0}] != nil || g.metalBufferCache[[2]int{5, 0}] == nil {
		t.Fatal("inactive oldest entry was not reclaimed after the active frame")
	}
	if g.cacheBudgetRetry != 0 {
		t.Fatal("cache kept rescanning after meeting budget")
	}
}

func TestSourceGlyphCacheIsBoundedAndReleasesOwners(t *testing.T) {
	g := &Game{sourceGlyphs: map[sourceGlyphKey]*sourceGlyphImage{}, cacheFrameStart: 2000, cacheBudgetDirty: true}
	defer g.releaseSourceGlyphs()
	for i := 0; i < 1025; i++ {
		g.sourceGlyphs[sourceGlyphKey{rune: rune(i)}] = &sourceGlyphImage{image: ebiten.NewImage(2, 2), used: uint64(i + 1)}
	}
	active := g.sourceGlyphs[sourceGlyphKey{rune: 0}]
	active.used = 2000
	g.trimImageCaches()
	if len(g.sourceGlyphs) != 1024 || g.sourceGlyphs[sourceGlyphKey{rune: 0}] != active || g.sourceGlyphs[sourceGlyphKey{rune: 1}] != nil {
		t.Fatal("source glyph entry limit dropped active content or retained oldest")
	}
	g.releaseSourceGlyphs()
	// A few large glyph owners must obey the byte limit independently of count.
	for i := 0; i < 3; i++ {
		g.sourceGlyphs[sourceGlyphKey{rune: rune(i)}] = &sourceGlyphImage{image: ebiten.NewImage(513, 512), used: uint64(i + 1)}
	}
	g.cacheBudgetDirty = true
	g.trimImageCaches()
	if len(g.sourceGlyphs) != 1 || g.sourceGlyphs[sourceGlyphKey{rune: 2}] == nil {
		t.Fatal("source glyph byte limit not enforced")
	}
	g.releaseSourceGlyphs()
	if len(g.sourceGlyphs) != 0 || g.textGlyphScratch != nil || g.textDrawScratch != nil {
		t.Fatal("source glyph owners retained at release")
	}
}

func TestImageCacheBudgetChecksAvoidTemporaryLists(t *testing.T) {
	g := &Game{cacheFrameStart: 100, metalBufferCache: map[[2]int]*metalBuffers{}}
	for i := range 8 {
		g.metalBufferCache[[2]int{i, 0}] = &metalBuffers{used: uint64(i + 1)}
	}
	check := func() {
		g.cacheBudgetDirty = true
		g.trimImageCaches()
	}
	if allocs := testing.AllocsPerRun(100, check); allocs != 0 {
		t.Fatalf("within-budget check allocated a temporary list: %v", allocs)
	}
	if len(g.metalBufferCache) != 8 || g.cacheBudgetRetry != 0 {
		t.Fatal("within-budget check changed owners or scheduled a retry")
	}
	for i := range 9 {
		g.metalBufferCache[[2]int{i, 0}] = &metalBuffers{used: 100}
	}
	if allocs := testing.AllocsPerRun(100, check); allocs != 0 {
		t.Fatalf("fully protected overflow allocated a temporary list: %v", allocs)
	}
	if len(g.metalBufferCache) != 9 || g.cacheBudgetRetry == 0 {
		t.Fatal("fully protected overflow lost owners or failed to schedule a retry")
	}
}

func TestImageCacheBudgetEvictionReusesAndClearsScratch(t *testing.T) {
	g := &Game{cacheFrameStart: 2000, metalBufferCache: map[[2]int]*metalBuffers{}}
	var owners [9]metalBuffers
	check := func() {
		for i := range owners {
			owners[i].used = uint64(i + 1)
			g.metalBufferCache[[2]int{i, 0}] = &owners[i]
		}
		g.cacheBudgetDirty = true
		g.trimImageCaches()
	}
	check()
	if allocs := testing.AllocsPerRun(100, check); allocs != 0 {
		t.Fatalf("warmed eviction allocated a candidate list: %v", allocs)
	}
	if len(g.metalBufferCache) != 8 || g.metalBufferCache[[2]int{0, 0}] != nil {
		t.Fatal("scratch reuse changed oldest-entry eviction")
	}
	if len(g.cacheEvictionScratch) != 0 || cap(g.cacheEvictionScratch) == 0 {
		t.Fatal("scratch was not retained empty for reuse")
	}
	for _, entry := range g.cacheEvictionScratch[:cap(g.cacheEvictionScratch)] {
		if entry != (imageCacheEntry{}) {
			t.Fatal("scratch retains an evicted key")
		}
	}
	// Oversized stale sets are processed normally but their temporary key
	// storage must not become an unbounded second cache.
	for i := range maxImageCacheEvictionScratch + 1 {
		g.metalBufferCache[[2]int{i, 0}] = &metalBuffers{used: uint64(i + 1)}
	}
	g.cacheFrameStart = 10000
	g.cacheBudgetDirty = true
	g.trimImageCaches()
	if len(g.metalBufferCache) != 8 || g.cacheEvictionScratch != nil {
		t.Fatal("oversized eviction retained its scratch or failed the pool limit")
	}
}
