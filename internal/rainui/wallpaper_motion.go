package rainui

import (
	"github.com/hajimehoshi/ebiten/v2"
	"image"
)

func wallpaperSliderIndex(id string) (int, bool) {
	if len(id) == 7 && id[:6] == "slider" && id[6] >= '0' && id[6] <= '2' {
		return int(id[6] - '0'), true
	}
	return 0, false
}
func (g *Game) wallpaperValue(index int) *float64 {
	switch index {
	case 0:
		return &g.appearance.Dim
	case 1:
		return &g.appearance.Shade
	case 2:
		return &g.appearance.CardBlur
	}
	return nil
}
func (g *Game) stepWallpaper(dt float64) {
	target := 0.0
	if g.wallpaperOpen {
		target = 1
	}
	if target != g.wallpaperAnim.target {
		g.wallpaperAnim.to(target)
	}
	before := g.wallpaperAnim.value
	g.wallpaperAnim.step(dt)
	if before != g.wallpaperAnim.value {
		g.pointerDirty = true
	}
	if g.wallpaperAnim.value == 0 && g.wallpaperLayer != nil {
		g.wallpaperLayer.Dispose()
		g.wallpaperLayer = nil
		g.wallpaperHits = nil
		g.pointerDirty = true
		g.releasePopoverShadowIfIdle()
	}
}

// Use the existing overlay spring for this newly requested popover transition.
// The source wallpaper button retains its own hover/press timings.
func (g *Game) drawWallpaperOverlay(dst *ebiten.Image, rebuild bool) {
	r := wallpaperGeometry(g.w)
	pad := 2.0 // antialias allowance; this panel no longer has an outer shadow.
	bounds := image.Rect(int((r.x-pad)*g.scale), int((r.y-pad)*g.scale), int((r.x+r.w+pad)*g.scale), int((r.y+r.h+pad)*g.scale))
	if g.wallpaperLayer == nil || g.wallpaperLayer.Bounds() != bounds {
		if g.wallpaperLayer != nil {
			g.wallpaperLayer.Dispose()
		}
		g.wallpaperLayer = ebiten.NewImageWithOptions(bounds, nil)
		rebuild = true
	}
	if rebuild {
		g.wallpaperLayer.Clear()
		g.drawWallpaperPopover(g.wallpaperLayer)
		g.wallpaperHits = append(g.wallpaperHits[:0], g.hits...)
	}
	p := g.wallpaperAnim.value
	scale := mix(.96, 1, p)
	op := &ebiten.DrawImageOptions{Filter: ebiten.FilterLinear}
	anchorX, anchorY := (r.x+r.w)*g.scale, r.y*g.scale
	op.GeoM.Translate(float64(bounds.Min.X)-anchorX, float64(bounds.Min.Y)-anchorY)
	op.GeoM.Scale(scale, scale)
	op.GeoM.Translate(anchorX, anchorY-5*(1-p)*g.scale)
	op.ColorScale.ScaleAlpha(float32(clamp(p, 0, 1)))
	dst.DrawImage(g.wallpaperLayer, op)
	// Input uses exactly the same transform as the visible panel. The button
	// remains reachable so a second click can reverse an unfinished opening.
	g.hits = g.hits[:0]
	for _, h := range g.wallpaperHits {
		if h.id != "wallpaperDismiss" {
			h.r = rect{anchorX/g.scale + (h.r.x-anchorX/g.scale)*scale, anchorY/g.scale + (h.r.y-anchorY/g.scale)*scale - 5*(1-p), h.r.w * scale, h.r.h * scale}
		}
		if !g.wallpaperOpen {
			h.action = nil
		}
		g.hits = append(g.hits, h)
	}
	for _, h := range g.baseHits {
		if h.id == "wallpaper" {
			g.hits = append(g.hits, h)
			break
		}
	}
}

func (g *Game) hasVisibleAnimation() bool {
	if g.reducedMotion() {
		// Actual task feedback remains visible, while ornamental loops stop.
		if g.page == 0 && g.orb != nil {
			return g.orb.state == "thinking" || g.orb.state == "error" || g.orb.clock-g.orb.changed < .9
		}
		if g.page == 4 {
			for _, s := range g.operations {
				if s.busy() {
					if _, visible := g.visibleOperationOrb(s); visible {
						return true
					}
				}
			}
		}
		return false
	}
	if g.pageElapsed < .28 || g.modalAnim.value != g.modalAnim.target || g.wallpaperAnim.value != g.wallpaperAnim.target {
		return true
	}
	if g.page == 0 {
		return g.orbRect.inset(-40).intersects(g.content) || g.heroBounds.intersects(g.content) && (g.connectionWavesRunning() || g.heroWaveOpacity.value != g.heroWaveOpacity.target)
	}
	if g.page == 2 {
		for _, p := range g.subscriptionCards {
			if p.box.intersects(g.content) {
				return true
			}
		}
	}
	if g.page == 4 {
		for _, s := range g.operations {
			if _, visible := g.visibleOperationOrb(s); visible {
				return true
			}
		}
	}
	return false
}
