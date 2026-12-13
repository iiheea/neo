package rainui

import (
	"fmt"
	"image"
	"slices"
)

// Compare the exact optimized Draw output with the independent old behavior
// (force page reconstruction on every entry frame). Readback is diagnostic
// only, never part of the performance measurement.
func (v *visualCheck) resourcePageEntry(g *Game) {
	oldCheck, oldScale, oldW, oldH := g.check, g.scale, g.w, g.h
	g.check = nil
	defer func() {
		g.scale, g.w, g.h = oldScale, oldW, oldH
		g.setPage(0)
		g.pageElapsed = 1
		g.backgroundDirty, g.dirty = true, true
		// Restore a fully drawn overview, which the following resource checks
		// require. Nested Draw must not recurse into the visualCheck capture.
		out := newRenderSurface(image.Rect(0, 0, int(oldW*oldScale), int(oldH*oldScale)))
		g.pointerDirty = true
		g.Draw(out)
		out.Dispose()
		g.check = oldCheck
	}()
	for _, scale := range []float64{1, 1.5, 2} {
		g.scale = scale
		g.w, g.h = 1280, 800
		surface := newRenderSurface(image.Rect(0, 0, int(g.w*scale), int(g.h*scale)))
		for _, page := range []int{1, 3, 0} {
			g.setPage(page)
			g.pageElapsed = .02
			g.backgroundDirty, g.dirty = true, true
			g.pointerDirty = true
			g.Draw(surface)
			for _, at := range []float64{.04, .12, .23} {
				g.pageElapsed = at
				before := g.pageContentBuilds
				dataBefore := g.overview.builds
				g.invalidatePageEntryMotion()
				g.Draw(surface)
				if page == 0 {
					v.resourceAssert(g.overview.builds == dataBefore, "entry motion rebuilt unchanged overview data")
					v.resourceAssert(g.pageContentBuilds == before+1, "overview animation stopped during entry")
				} else {
					v.resourceAssert(g.pageContentBuilds == before, "entry compositor rebuilt unchanged page")
				}
				cached := make([]byte, imageBytes(surface))
				surface.ReadPixels(cached)
				type target struct {
					id string
					r  rect
				}
				hits := make([]target, len(g.hits))
				for i, h := range g.hits {
					hits[i] = target{h.id, h.r}
				}
				g.dirty, g.pointerDirty = true, true
				g.Draw(surface)
				if page == 0 {
					v.resourceAssert(g.overview.builds != dataBefore, "reference did not rebuild visible overview data")
				}
				reference := make([]byte, len(cached))
				surface.ReadPixels(reference)
				changed := different(cached, reference)
				want := make([]target, len(g.hits))
				for i, h := range g.hits {
					want[i] = target{h.id, h.r}
				}
				v.resourceAssert(changed == 0, fmt.Sprintf("page entry parity page%d scale%g time%g: %d channels", page, scale, at, changed))
				v.resourceAssert(slices.Equal(hits, want), "entry cache moved or duplicated hit geometry")
				v.resourceEvidence = append(v.resourceEvidence, map[string]any{"name": "page-entry-cache", "page": page, "scale": scale, "time": at, "changed_channels": changed, "same_hits": slices.Equal(hits, want), "unchanged_page_builds": g.pageContentBuilds - before - 1})
			}
		}
		surface.Dispose()
	}
}
