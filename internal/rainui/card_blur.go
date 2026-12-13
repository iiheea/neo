package rainui

import "github.com/hajimehoshi/ebiten/v2"

// Keep the window wallpaper sharp. One optional filtered copy is sampled only
// by rounded outer card surfaces, before their text and animated content.
// Nested surfaces keep the parent's composition instead of erasing it with
// another copy of raw wallpaper.
func (g *Game) prepareCardBackdrop() {
	strength := g.appearance.CardBlur
	if strength <= 0 || g.wallpaper == nil {
		if g.cardBackdrop != nil {
			g.cardBackdrop.Dispose()
			g.cardBackdrop = nil
		}
		g.cardBackdropStrength = 0
		return
	}
	w, h := max(1, (g.backdrop.Bounds().Dx()+3)/4), max(1, (g.backdrop.Bounds().Dy()+3)/4)
	if g.cardBackdrop == nil || g.cardBackdrop.Bounds().Dx() != w || g.cardBackdrop.Bounds().Dy() != h {
		if g.cardBackdrop != nil {
			g.cardBackdrop.Dispose()
		}
		g.cardBackdrop = ebiten.NewImage(w, h)
		g.cardBackdropDirty = true
	}
	if !g.cardBackdropDirty && strength == g.cardBackdropStrength {
		return
	}
	g.blurBackdrop(g.cardBackdrop, g.backdrop, 40*strength)
	g.cardBackdropStrength, g.cardBackdropDirty = strength, false
	g.cardBackdropBuilds++
}

func (g *Game) cardSurface(dst *ebiten.Image, r rect, radius float64, tint, border []float32) {
	if g.cardBackdrop != nil {
		g.sourceGlass(dst, r, radius, g.cardBackdrop, []float32{1, 1, 1}, tint, border, 0)
		return
	}
	g.subscriptionPanel(dst, r, radius, tint, border)
}
