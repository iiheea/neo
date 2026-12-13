package rainui

import (
	"bytes"
	"image"
	"image/color"
	"rain/internal/kernel"
	"rain/internal/platform"
	"time"

	"github.com/hajimehoshi/ebiten/v2"
)

// Exercises cache owners and shadow pixels in an isolated, hidden GPU loop.
// No screenshots, formal accounts, network activity or forced collection.
func (v *visualCheck) resourceSteps(g *Game) {
	g.setPage(0)
	v.steps = []checkStep{
		{1, "", func(g *Game) {
			v.resourceWallpaperUpload()
			v.resourceChrome(g)
			v.resourcePageEntry(g)
			v.resourceShadows(g)
			v.resourceWaveBake(g)
			v.resourceNativeWaves(g)
			v.resourceSurfaces(g)
			v.resourceSwitchBackdrop(g)
			v.resourceOverview(g)
			g.setPage(2)
		}},
		{1.6, "", func(g *Game) { g.toggleSubscription("preview-a") }},
		{2.7, "", func(g *Game) { v.resourceSubscription(g); g.setPage(4); g.openModal("ports", "") }},
		{3.4, "", func(g *Game) { v.resourceModal(g, "first") }},
		{3.7, "", func(g *Game) { v.resourceModal(g, "stationary"); g.closeModal() }},
		{4.2, "", func(g *Game) {
			v.resourceAssert(g.modalForeground == nil && g.modalLayer == nil, "closed modal retained temporary images")
			v.resourceAssert(g.shadowAssets["theme-popover-shadow"] == nil, "closed modal retained its popover shadow")
			g.setPage(1)
		}},
		{4.9, "", func(g *Game) {
			v.resourceAssert(g.shadowAssets["theme-node-shadow"] != nil, "returning to nodes did not recreate its shadow")
			v.resourceShadowReload(g, "theme-node-shadow")
			g.controller.Select(g.view.State.Nodes[4].ID)
			g.controller.Poll()
			g.view = g.controller.View()
			g.dirty = true
		}},
		{5.05, "", func(g *Game) {
			v.resourceAssert(g.inspectorContentBuilds > 0, "inspector transition did not cache its content")
			v.resourceEvidence = append(v.resourceEvidence, map[string]any{"name": "inspector", "content_builds": g.inspectorContentBuilds})
		}},
		{5.5, "", func(g *Game) {
			v.resourceAssert(g.inspectorLayer == nil && g.inspectorGhost == nil, "settled inspector retained transition images")
			v.resourceAssert(g.glassBackdrop == nil && g.blurScratchA == nil, "unused wallpaper filter retained images")
			g.wallpaperOpen, g.dirty = true, true
		}},
		{6.1, "", func(g *Game) {
			v.resourceAssert(g.glassBackdrop != nil, "wallpaper popover backing was not created on demand")
			if g.wallpaper == nil {
				v.resourceAssert(g.blurScratchA == nil && g.blurScratchB == nil, "empty wallpaper allocated unused blur scratch images")
			} else {
				v.resourceAssert(g.blurScratchA != nil && g.blurScratchB != nil, "wallpaper blur scratch was not created on demand")
			}
			g.wallpaperOpen, g.dirty = false, true
		}},
		{6.8, "", func(g *Game) {
			v.resourceAssert(g.glassBackdrop == nil && g.blurScratchA == nil, "closed wallpaper retained its filter")
			g.setPage(4)
			v.resourceAssert(g.shadowAssets["theme-node-shadow"] == nil, "inactive nodes page retained its shadow")
			v.resourceAssert(g.shadowAssets["theme-popover-shadow"] == nil, "closed wallpaper retained its popover shadow")
			g.settingsCategory = 4
			g.beginOperation("app-update")
			g.operation("app-update").previewDeadline = 0
		}},
		{7.6, "", func(g *Game) {
			v.resourceEvidence = append(v.resourceEvidence, map[string]any{"name": "busy-settings-before", "base_builds": g.baseBuilds})
		}},
		{8, "", func(g *Game) {
			before := v.resourceEvidence[len(v.resourceEvidence)-1]["base_builds"].(int)
			v.resourceAssert(before == g.baseBuilds, "busy operation rebuilt the entire settings page")
			v.resourceEvidence = append(v.resourceEvidence, map[string]any{"name": "busy-settings-after", "base_builds": g.baseBuilds})
			v.finish(g)
		}},
	}
	v.stepReady = g.clock + v.steps[0].at
}

func (v *visualCheck) resourceChrome(g *Game) {
	states, hits, scale := g.chromeControls, g.hits, g.scale
	v.resourceAssert(g.chromeWallpaperLayer == nil, "idle header retained a press surface")
	defer func() {
		g.releaseChromeWallpaperLayer()
		g.chromeControls, g.hits, g.scale = states, hits, scale
	}()
	for _, dpr := range []float64{1, 1.25, 1.5, 2} {
		g.scale = dpr
		l := g.layoutChrome(g.content.x, "概览")
		dst := ebiten.NewImageWithOptions(pixelBounds(l.wallpaper.inset(-14), dpr), nil)
		background, foreground, initial := g.chromeControlState(0, true, false, false)
		m := &g.chromeControls[0]
		m.initialize(background, foreground, initial)
		m.scale.to(.96, .1)
		var owner *ebiten.Image
		for range 4 {
			m.scale.advance(1.0 / 60)
			g.drawWallpaperButton(dst, l)
			if owner == nil {
				owner = g.chromeWallpaperLayer
			}
			v.resourceAssert(owner != nil && owner == g.chromeWallpaperLayer, "header press rebuilt its image each frame")
		}
		bytes := imageBytes(owner)
		v.resourceAssert(bytes < 90000, "header press allocated more than its small button footprint")
		m.scale.to(1, .1)
		m.scale.advance(1)
		g.drawWallpaperButton(dst, l)
		v.resourceAssert(g.chromeWallpaperLayer == nil, "released header button retained its press image")
		dst.Dispose()
		v.resourceEvidence = append(v.resourceEvidence, map[string]any{"name": "header-press-surface", "dpr": dpr, "rgba_bytes": bytes, "moving_frames_reused": 4, "released_after_settling": g.chromeWallpaperLayer == nil})
	}
}

func (v *visualCheck) resourceWaveBake(g *Game) {
	// Rebuild the same production page twice at a frozen clock. One path bakes
	// its paused wave into the existing page; the other draws it after copying
	// that page. Check opaque wallpaper and transparent native-window backing.
	backdrop := g.backdrop
	if backdrop == nil {
		// The production backdrop is intentionally absent without a wallpaper.
		// Give this focused parity check a private opaque fixture instead of
		// forcing the application to retain an otherwise unused full-window image.
		backdrop = newRenderSurface(g.base.Bounds())
		backdrop.Fill(color.RGBA{R: 23, G: 41, B: 67, A: 255})
		defer backdrop.Dispose()
	}
	oldInitialized, oldBaked := g.heroWaveInitialized, g.heroWaveBaked
	oldBounds, oldContent, oldClip := g.content, g.heroBounds, g.hitClip
	oldHits := append([]hit(nil), g.hits...)
	defer func() {
		g.heroWaveInitialized, g.heroWaveBaked = oldInitialized, oldBaked
		g.content, g.heroBounds, g.hitClip = oldBounds, oldContent, oldClip
		g.hits = oldHits
	}()
	for _, wallpaper := range []bool{true, false} {
		var pixels [2][]byte
		for mode := range 2 {
			base := newRenderSurface(g.base.Bounds())
			out := newRenderSurface(g.base.Bounds())
			if wallpaper {
				base.DrawImage(backdrop, nil)
			}
			g.heroWaveInitialized = mode == 1
			g.hits = g.hits[:0]
			g.drawOverview(base)
			out.DrawImage(base, nil)
			g.drawHeroLayers(out)
			pixels[mode] = make([]byte, imageBytes(out))
			out.ReadPixels(pixels[mode])
			out.Dispose()
			base.Dispose()
		}
		changed := 0
		for i, b := range pixels[0] {
			if b != pixels[1][i] {
				changed++
			}
		}
		v.resourceAssert(changed == 0, "paused wave page cache changed composited pixels")
		v.resourceEvidence = append(v.resourceEvidence, map[string]any{"name": "paused-wave-pixels", "wallpaper_backing": wallpaper, "changed_channels": changed})
	}
}

func (v *visualCheck) resourceSurfaces(g *Game) {
	bounds := g.base.Bounds()
	managed, independent := ebiten.NewImageWithOptions(bounds, nil), newRenderSurface(bounds)
	defer managed.Dispose()
	defer independent.Dispose()
	// Real cached page + dynamic overlay, sampled again as a source after use
	// as a destination. Independent storage must retain the same alpha/pixels.
	managed.DrawImage(g.base, nil)
	independent.DrawImage(g.base, nil)
	g.drawOverviewData(managed)
	g.drawOverviewData(independent)
	left, right := make([]byte, imageBytes(managed)), make([]byte, imageBytes(independent))
	managed.ReadPixels(left)
	independent.ReadPixels(right)
	changed := 0
	for i, x := range left {
		if right[i] != x {
			changed++
		}
	}
	v.resourceAssert(changed == 0, "independent render surface changed page pixels")
	v.resourceEvidence = append(v.resourceEvidence, map[string]any{"name": "independent-surface-pixels", "changed_channels": changed})
}

func (v *visualCheck) resourceNativeWaves(g *Game) {
	native := g.heroNative
	if native == nil || native.cache.bytes() == 0 || native.mask == nil {
		v.resourceAssert(false, "overview did not use the native wave cache")
		return
	}
	raster, mask, compositions := native.cache.builds, native.maskBuilds, native.compositions
	owners := [3]*ebiten.Image{native.mask, native.composed, native.output}
	dst := newRenderSurface(g.base.Bounds())
	defer dst.Dispose()
	r := g.heroBounds
	origin := rect{g.content.x, g.content.y - g.scroll[0], 0, 0}
	for i := range 181 {
		clock := float64(i) / 10
		transforms := [2][3]float32{
			heroWaveTransformValue(clock, 7.5, [3]float64{0, -4, 1}, [3]float64{-14, 5, 1.03}, [3]float64{8, -3, .98}),
			heroWaveTransformValue(clock, 5.8, [3]float64{-6, 4, 1}, [3]float64{12, -6, .97}, [3]float64{-8, 5, 1.03}),
		}
		alpha := float32(.48 + .52*float64(i)/180)
		g.paintHeroWaveNative(dst, r, g.content, origin, g.totalHeight > g.content.h, transforms, [2]float32{alpha, alpha})
	}
	v.resourceAssert(g.heroNativeErr == nil, "native wave cache could not play a complete alternate cycle")
	v.resourceAssert(native.cache.builds == raster && native.maskBuilds == mask, "wave animation rebuilt static SVG rasters or mask")
	v.resourceAssert(owners == [3]*ebiten.Image{native.mask, native.composed, native.output}, "wave animation replaced same-sized surfaces")
	v.resourceAssert(native.compositions-compositions == 181, "native wave cycle lost animated compositions")
	v.resourceEvidence = append(v.resourceEvidence, map[string]any{"name": "native-wave-cycle", "source_clock_seconds": 18, "compositions": native.compositions - compositions, "raster_builds": native.cache.builds - raster, "mask_builds": native.maskBuilds - mask, "same_surfaces": owners == [3]*ebiten.Image{native.mask, native.composed, native.output}, "retained_raster_rgba_bytes": native.cache.bytes()})
}

func (v *visualCheck) resourceAssert(ok bool, message string) {
	if !ok {
		v.failures = append(v.failures, message)
	}
}

// Releasing an inactive texture must not change the exact pixels produced when
// its page is opened again and the embedded source is uploaded on demand.
func (v *visualCheck) resourceShadowReload(g *Game, name string) {
	previousScale := g.scale
	g.scale = 1.5
	defer func() { g.scale = previousScale }()

	shadow := g.shadowAsset(name)
	dst := newRenderSurface(image.Rect(0, 0, 720, 520))
	defer dst.Dispose()
	r := rect{100.25, 100.5, 274, 164}
	g.paintShadowTiles(dst, r, name, shadow)
	before := make([]byte, imageBytes(dst))
	dst.ReadPixels(before)

	g.releaseShadowAsset(name)
	v.resourceAssert(g.shadowAssets[name] == nil, "released shadow remained reachable")
	shadow = g.shadowAsset(name)
	dst.Clear()
	g.paintShadowTiles(dst, r, name, shadow)
	after := make([]byte, imageBytes(dst))
	dst.ReadPixels(after)
	changed := 0
	for i := range before {
		if before[i] != after[i] {
			changed++
		}
	}
	v.resourceAssert(changed == 0, "recreated page shadow changed rendered pixels")
	v.resourceEvidence = append(v.resourceEvidence, map[string]any{"name": "shadow-release-reload", "asset": name, "changed_channels": changed, "rgba_bytes": imageBytes(dst)})
}

func (v *visualCheck) resourceOverview(g *Game) {
	v.resourceAssert(g.orbCanvas != nil, "visible overview did not own its source-sized orb canvas")
	v.resourceAssert(g.heroWaveBaked, "idle wave not baked into existing page cache")
	inventory := g.imageInventory()
	compact := g.imageInventorySummary()
	groupsMatch := len(inventory.Groups) == len(compact.Groups)
	for group, bytes := range inventory.Groups {
		if compact.Groups[group] != bytes {
			groupsMatch = false
			break
		}
	}
	v.resourceAssert(inventory.OwnedBytes == compact.OwnedBytes && inventory.Count == compact.Count && groupsMatch, "compact image inventory changed ownership totals")
	orbCount := 0
	for _, img := range inventory.Images {
		if img.Name == "overview/orb" {
			orbCount++
			v.resourceAssert(img.Bytes == imageBytes(g.orbCanvas), "orb inventory reports wrong byte count")
		}
	}
	v.resourceAssert(orbCount == 1, "orb canvas was missing or counted twice in inventory")
	dst := ebiten.NewImageWithOptions(image.Rect(0, 0, int(g.w*g.scale), int(g.h*g.scale)), nil)
	defer dst.Dispose()
	waveBuilds := g.heroWaveBuilds
	for range 4 {
		dst.Clear()
		g.drawHeroLayers(dst)
	}
	v.resourceAssert(waveBuilds == g.heroWaveBuilds, "idle orb caused repeated paused-wave rendering")
	v.resourceEvidence = append(v.resourceEvidence, map[string]any{"name": "paused-wave-reuse", "wave_builds_before": waveBuilds, "wave_builds_after": g.heroWaveBuilds})
	beforeView := g.view
	defer func() { g.view = beforeView; g.dirty = true }()
	// Make every region visible for this focused check, independently of the
	// normal dashboard scrolling. Its actual geometry is covered by render QA.
	content := g.content
	g.content = rect{-10000, -10000, 30000, 30000}
	defer func() { g.content = content }()
	g.drawOverviewData(dst)
	before := g.overview.builds
	base := g.baseBuilds
	next := g.view
	next.Memory.Host = platform.MemoryValue{Known: true, Bytes: 123 << 20}
	g.acceptView(next)
	g.view = next
	g.drawOverviewData(dst)
	afterMemory := g.overview.builds
	v.resourceAssert(afterMemory[2] == before[2]+1 && afterMemory[0] == before[0] && afterMemory[1] == before[1] && afterMemory[3] == before[3], "memory redrew unrelated overview regions")
	v.resourceAssert(!g.dirty && g.baseBuilds == base, "memory invalidated full overview")
	oldPlots := g.trafficPlots
	g.view.Telemetry.Traffic.Version++
	g.drawOverviewData(dst)
	afterTraffic := g.overview.builds
	v.resourceAssert(afterTraffic[0] == afterMemory[0]+1 && afterTraffic[1] == afterMemory[1]+1 && afterTraffic[2] == afterMemory[2] && afterTraffic[3] == afterMemory[3], "traffic redrew memory/logs")
	for i := range oldPlots {
		v.resourceAssert(oldPlots[i].image == g.trafficPlots[i].image, "new sample replaced a same-sized curve output")
	}
	g.view.Logs = append(append([]kernel.Log(nil), g.view.Logs...), kernel.Log{ID: 99999, At: time.Now(), Text: "isolated cache append"})
	g.view.LogVersion++
	g.drawOverviewData(dst)
	afterLog := g.overview.builds
	v.resourceAssert(afterLog[3] == afterTraffic[3]+1 && afterLog[0] == afterTraffic[0] && afterLog[1] == afterTraffic[1] && afterLog[2] == afterTraffic[2], "new log redrew unrelated regions")
	g.drawOverviewData(dst)
	v.resourceAssert(g.overview.builds == afterLog, "unchanged regions rebuilt")
	v.resourceEvidence = append(v.resourceEvidence, map[string]any{"name": "overview", "initial": before, "after_memory": afterMemory, "after_traffic": afterTraffic, "after_log": afterLog, "same_curve_images": true})
	v.resourceHiddenLayers(g, dst)
}

// Exercise the data pass independently of a layout change that could mask stale layers.
func (v *visualCheck) resourceHiddenLayers(g *Game, dst *ebiten.Image) {
	content := g.content
	read := func(i int) []byte {
		img := g.overview.layers[i]
		pixels := make([]byte, imageBytes(img))
		img.ReadPixels(pixels)
		return pixels
	}
	var old, restored [4][]byte
	for i := range old {
		old[i] = read(i)
	}
	before := g.overview.builds
	g.content = rect{-1000, -1000, 1, 1}
	t := &g.view.Telemetry.Traffic
	t.Version++
	t.Known, t.RateKnown, t.Stale = true, true, false
	t.Up, t.Down = 321543, 7654321
	g.view.Memory.Host.Bytes = 197 << 20
	g.view.Logs = []kernel.Log{{ID: 100001, At: time.Unix(1800000000, 0), Text: "isolated offscreen change"}}
	g.view.LogVersion++
	g.drawOverviewData(dst)
	v.resourceAssert(g.overview.builds == before, "hidden data triggered painting")
	g.content = content
	g.drawOverviewData(dst)
	after := g.overview.builds
	for i := range restored {
		restored[i] = read(i)
	}
	g.overview.invalidate = true
	g.drawOverviewData(dst)
	for i, name := range []string{"upload", "download", "memory", "logs"} {
		want := read(i)
		changed, same := !bytes.Equal(old[i], want), bytes.Equal(restored[i], want)
		v.resourceEvidence = append(v.resourceEvidence, map[string]any{"name": "offscreen-restore", "layer": name, "changed": changed, "matches_redraw": same, "rebuilds": after[i] - before[i]})
		v.resourceAssert(changed && same && after[i] == before[i]+1, name+": stale data on return")
	}
	g.content = g.overview.layout.speed[0]
	g.overview.invalidate = true
	before = g.overview.builds
	g.drawOverviewData(dst)
	g.content = content
	g.drawOverviewData(dst)
	g.drawOverviewData(dst)
	for i := range before {
		v.resourceAssert(g.overview.builds[i] == before[i]+1, "partial layout invalidation lost or redrawn twice")
	}
}

func (v *visualCheck) resourceSubscription(g *Game) {
	v.resourceAssert(g.trafficMasks.points == nil && g.trafficMasks.scale == 0, "overview retained traffic mask geometry after leaving")
	for _, plot := range g.trafficPlots {
		v.resourceAssert(plot.image == nil && plot.points == nil && plot.scratch == nil, "left overview with retained plot data")
	}
	v.resourceAssert(g.heroContent == nil && g.orbCanvas == nil && g.trafficFill == nil && g.trafficLine == nil, "overview retained temporary canvases after leaving")
	if native := g.heroNative; native != nil {
		v.resourceAssert(native.cache.bytes() == 0 && native.mask == nil && native.composed == nil && native.output == nil, "overview retained native wave rasters or surfaces after leaving")
	}
	for _, img := range g.overview.layers {
		v.resourceAssert(img == nil, "overview retained data layers after leaving")
	}
	dst := ebiten.NewImage(int(g.w*g.scale), int(g.h*g.scale))
	defer dst.Dispose()
	s := g.view.State.Subscriptions[0]
	scene := g.scene(s.ID)
	box := scene.r
	title, collapsed, details := 48.0, subscriptionSummaryHeight, subscriptionDetailsHeight(scene.fields)
	for _, p := range g.subscriptionCards {
		if g.view.State.Subscriptions[p.index].ID == s.ID {
			box, title, collapsed, details = p.box, p.titleHeight, p.collapsed, p.details
		}
	}
	// Keep the action rows inside this check's canvas even when the real
	// expanded card currently reaches below the scroll viewport.
	box.y = 20 - collapsed
	clip := g.hitClip
	g.hitClip = rect{}
	defer func() { g.hitClip = clip }()
	busy, busyID, value, target := g.view.Busy, g.view.BusyID, scene.value, scene.target
	defer func() { g.view.Busy, g.view.BusyID = busy, busyID; scene.value, scene.target = value, target }()
	g.view.Busy, g.view.BusyID = true, s.ID
	scene.value, scene.target = 1, 1
	g.drawSubscriptionInfo(dst, s, scene, box, title, collapsed, details)
	g.drawSubscriptionMovingInfo(dst, s, scene, box, title, collapsed, details)
	info, parts := g.informationBuilds, g.subscriptionPartBuilds
	for _, progress := range []float64{.92, .97, 1, 1} {
		scene.value = progress
		g.drawSubscriptionInfo(dst, s, scene, box, title, collapsed, details)
		g.drawSubscriptionMovingInfo(dst, s, scene, box, title, collapsed, details)
		g.drawSubscriptionSpinner(dst, box, 1)
	}
	v.resourceAssert(g.informationBuilds == info && g.subscriptionPartBuilds == parts, "moving subscription rebuilt stationary content")
	v.resourceAssert(g.asset("subscription-umbrella") == g.umbrella, "umbrella decoded twice")
	g.hits = g.hits[:0]
	g.view.Busy, g.view.BusyID = false, ""
	g.drawSubscriptionInfo(dst, s, scene, box, title, collapsed, details)
	g.drawSubscriptionMovingInfo(dst, s, scene, box, title, collapsed, details)
	var updateHit rect
	for _, hit := range g.hits {
		if hit.id == "subAction0-"+s.ID {
			updateHit = hit.r
		}
	}
	expected, _ := subscriptionUpdateBounds(scene, box, collapsed, details, s.ID == g.view.State.PrimarySubscriptionID)
	v.resourceAssert(updateHit == expected && updateHit.w > 0, "cached subscription action moved away from its drawn button")
	coordinates := func(r rect) [4]float64 { return [4]float64{r.x, r.y, r.w, r.h} }
	v.resourceEvidence = append(v.resourceEvidence, map[string]any{"name": "subscription", "information_builds_before": info, "moving_frames_reused": 4, "part_builds": parts, "update_hit": coordinates(updateHit), "expected_hit": coordinates(expected)})
}

func (v *visualCheck) resourceModal(g *Game, name string) {
	if name == "first" {
		v.resourceEvidence = append(v.resourceEvidence, map[string]any{"name": "modal-first", "foreground_builds": g.modalForegroundBuilds})
		return
	}
	for _, sample := range v.resourceEvidence {
		if sample["name"] == "modal-first" {
			v.resourceAssert(sample["foreground_builds"] == g.modalForegroundBuilds, "stationary modal rebuilt its foreground")
		}
	}
	v.resourceAssert(g.modalForeground != nil && imageBytes(g.modalForeground) < imageBytes(g.modalLayer), "modal foreground is not content-sized")
	v.resourceEvidence = append(v.resourceEvidence, map[string]any{"name": "modal-stationary", "foreground_builds": g.modalForegroundBuilds, "foreground_bytes": imageBytes(g.modalForeground), "full_layer_bytes": imageBytes(g.modalLayer)})
}
