package rainui

import (
	"cmp"
	"image"
	"slices"

	"github.com/hajimehoshi/ebiten/v2"
)

// Large writable surfaces alternate source/destination roles. Keeping their
// storage independent avoids automatic atlas migration and temporary copies.
// Pixels, resolution, filtering and animation timing are unchanged.
func newRenderSurface(bounds image.Rectangle) *ebiten.Image {
	return ebiten.NewImageWithOptions(bounds, &ebiten.NewImageOptions{Unmanaged: true})
}

func imageBytes(img *ebiten.Image) int64 {
	if img == nil {
		return 0
	}
	return int64(img.Bounds().Dx()) * int64(img.Bounds().Dy()) * 4
}

func (b *metalBuffers) bytes() int64 {
	var n int64
	for _, img := range []*ebiten.Image{b.mask, b.inner, b.glowInner, b.ring, b.glow, b.glowScratch, b.reflectionOwners[0], b.reflectionOwners[1], b.reflectionOwners[2]} {
		n += imageBytes(img)
	}
	return n
}
func (b *metalBuffers) dispose() {
	for _, img := range []*ebiten.Image{b.mask, b.inner, b.glowInner, b.ring, b.glow, b.glowScratch, b.reflectionOwners[0], b.reflectionOwners[1], b.reflectionOwners[2]} {
		if img != nil {
			img.Dispose()
		}
	}
}

const sharedImageCacheBudget int64 = 24 << 20

// Covers the ordinary combined pool limits without retaining a one-off giant
// candidate list after an unusually large active frame. Keys are cleared before
// reuse so removed text/font entries cannot remain reachable through scratch.
const maxImageCacheEvictionScratch = 2048

type imageCacheEntry struct {
	kind   int
	used   uint64
	bytes  int64
	buffer [2]int
	mask   maskKey
	sprite metalSpriteKey
	shadow textShadowKey
	glyph  sourceGlyphKey
}

// One budget for reconstructible images. Entries used anywhere in this Draw
// are protected until the frame has finished; active effects never rebuild
// merely to satisfy a quota. Check only after allocation, or a bounded retry
// when the active set itself exceeds the budget.
func (g *Game) trimImageCaches() {
	if !g.cacheBudgetDirty && (g.cacheBudgetRetry == 0 || g.frames < g.cacheBudgetRetry) {
		return
	}
	var total int64
	var bytes [5]int64
	var counts, eligible [5]int
	account := func(kind int, used uint64, size int64) {
		total += size
		bytes[kind] += size
		counts[kind]++
		if used < g.cacheFrameStart {
			eligible[kind]++
		}
	}
	for _, b := range g.metalBufferCache {
		account(0, b.used, b.bytes())
	}
	for key, img := range g.masks {
		account(1, g.maskUsed[key], imageBytes(img))
	}
	for _, s := range g.metalSprites {
		account(2, s.used, imageBytes(s.image))
	}
	for _, s := range g.textShadows {
		account(3, s.used, int64(s.bytes))
	}
	for _, s := range g.sourceGlyphs {
		account(4, s.used, imageBytes(s.image))
	}
	limits := [5]int{8, 128, 32, textShadowEntries, 1024}
	byteLimits := [5]int64{sharedImageCacheBudget, 4 << 20, 4 << 20, textShadowBudget, 2 << 20}
	over := func(kind int) bool { return counts[kind] > limits[kind] || bytes[kind] > byteLimits[kind] }
	capacity := 0
	for kind := range counts {
		if total > sharedImageCacheBudget || over(kind) {
			capacity += eligible[kind]
		}
	}
	// Most checks are within budget, or contain only the current frame's
	// protected images. Neither case needs a key list or a sort. If eviction
	// is needed, retain exactly the same global LRU order among candidates.
	entries := g.cacheEvictionScratch[:0]
	if cap(entries) < capacity {
		entries = make([]imageCacheEntry, 0, capacity)
	}
	defer func() {
		clear(entries)
		if cap(entries) <= maxImageCacheEvictionScratch {
			g.cacheEvictionScratch = entries[:0]
		} else {
			g.cacheEvictionScratch = nil
		}
	}()
	add := func(e imageCacheEntry) {
		if e.used < g.cacheFrameStart && (total > sharedImageCacheBudget || over(e.kind)) {
			entries = append(entries, e)
		}
	}
	if capacity > 0 {
		for key, b := range g.metalBufferCache {
			add(imageCacheEntry{kind: 0, used: b.used, bytes: b.bytes(), buffer: key})
		}
		for key, img := range g.masks {
			add(imageCacheEntry{kind: 1, used: g.maskUsed[key], bytes: imageBytes(img), mask: key})
		}
		for key, s := range g.metalSprites {
			add(imageCacheEntry{kind: 2, used: s.used, bytes: imageBytes(s.image), sprite: key})
		}
		for key, s := range g.textShadows {
			add(imageCacheEntry{kind: 3, used: s.used, bytes: int64(s.bytes), shadow: key})
		}
		for key, s := range g.sourceGlyphs {
			add(imageCacheEntry{kind: 4, used: s.used, bytes: imageBytes(s.image), glyph: key})
		}
		slices.SortFunc(entries, func(a, b imageCacheEntry) int { return cmp.Compare(a.used, b.used) })
	}
	for _, e := range entries {
		if e.used >= g.cacheFrameStart || (total <= sharedImageCacheBudget && !over(e.kind)) {
			continue
		}
		switch e.kind {
		case 0:
			b := g.metalBufferCache[e.buffer]
			if g.metalBuffers == b {
				g.metalBuffers = nil
			}
			b.dispose()
			delete(g.metalBufferCache, e.buffer)
		case 1:
			g.masks[e.mask].Dispose()
			delete(g.masks, e.mask)
			delete(g.maskUsed, e.mask)
		case 2:
			g.metalSprites[e.sprite].image.Dispose()
			delete(g.metalSprites, e.sprite)
		case 3:
			s := g.textShadows[e.shadow]
			g.textShadowBytes -= s.bytes
			s.image.Dispose()
			delete(g.textShadows, e.shadow)
		case 4:
			g.sourceGlyphs[e.glyph].image.Dispose()
			delete(g.sourceGlyphs, e.glyph)
		}
		total -= e.bytes
		bytes[e.kind] -= e.bytes
		counts[e.kind]--
	}
	g.cacheBudgetDirty, g.cacheBudgetRetry = false, 0
	if total > sharedImageCacheBudget || over(0) || over(1) || over(2) || over(3) || over(4) {
		g.cacheBudgetRetry = g.frames + 30
	}
}
