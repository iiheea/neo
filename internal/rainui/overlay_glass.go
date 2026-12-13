package rainui

import "github.com/hajimehoshi/ebiten/v2"

func (g *Game) releaseModalBackdrop() {
	if g.modalBackdrop != nil {
		g.modalBackdrop.Dispose()
		g.scrimBackdrop.Dispose()
		g.modalBackdrop, g.scrimBackdrop = nil, nil
	}
	if g.scrimStage != nil {
		g.scrimStage.Dispose()
		g.scrimStage = nil
	}
}
func (g *Game) prepareModalBackdrop(source *ebiten.Image) {
	g.modalBackdropBuilds++
	w, h := max(1, (source.Bounds().Dx()+3)/4), max(1, (source.Bounds().Dy()+3)/4)
	if g.modalBackdrop == nil || g.modalBackdrop.Bounds().Dx() != w || g.modalBackdrop.Bounds().Dy() != h {
		g.releaseModalBackdrop()
		g.modalBackdrop, g.scrimBackdrop = ebiten.NewImage(w, h), ebiten.NewImage(w, h)
	}
	// Both filters come from the actual page, including its text and effects.
	// quarter-size textures are reused while a dialog is open and freed on close.
	g.blurBackdrop(g.scrimBackdrop, source, 6)
	// Composite the scrim before applying the dialog's own filter. Multiplying
	// brightness after contrast does not preserve the CSS operation order.
	stage := g.scrimStage
	if stage == nil || stage.Bounds().Dx() != w || stage.Bounds().Dy() != h {
		if stage != nil {
			stage.Dispose()
		}
		stage = ebiten.NewImage(w, h)
		g.scrimStage = stage
	}
	stage.Clear()
	stage.DrawRectShader(w, h, g.sourceGlassShader, &ebiten.DrawRectShaderOptions{Images: [4]*ebiten.Image{g.scrimBackdrop}, Uniforms: map[string]any{
		"Size": []float32{float32(w), float32(h)}, "BackdropScale": []float32{1, 1}, "HasBackdrop": float32(1), "Adjust": []float32{1, 1, 1}, "Tint": []float32{0, 0, 0, .56},
	}})
	sigma := 11.0
	if g.wallpaper != nil {
		sigma = 22
	}
	g.blurBackdrop(g.modalBackdrop, stage, sigma*float64(w)/float64(source.Bounds().Dx()))
}
func (g *Game) drawModalScrim(dst *ebiten.Image) {
	if g.scrimBackdrop == nil {
		return
	}
	r := rect{0, 0, g.w, g.h}
	g.quad(dst, r, g.sourceGlassShader, [4]*ebiten.Image{g.scrimBackdrop}, map[string]any{
		"Size": []float32{float32(r.w * g.scale), float32(r.h * g.scale)}, "Origin": []float32{float32(r.x * g.scale), float32(r.y * g.scale)},
		"Radius": float32(0), "Tint": []float32{0, 0, 0, .56}, "Border": []float32{0, 0, 0, 0}, "Adjust": []float32{1, 1, 1}, "HasBackdrop": float32(1),
		"BackdropScale": []float32{float32(g.scrimBackdrop.Bounds().Dx()) / float32(g.base.Bounds().Dx()), float32(g.scrimBackdrop.Bounds().Dy()) / float32(g.base.Bounds().Dy())}, "OverlayOpacity": float32(clamp(g.modalAnim.value, .00001, 1)),
	})
}
func (g *Game) modalGlass(dst *ebiten.Image, r rect, radius float64) {
	g.modalSurface = r
	if g.paintingModal {
		return
	}
	if g.modalBackdrop == nil {
		g.glass(dst, r, radius)
		return
	}
	adjust := []float32{1.85, 1.04, 1.05}
	if g.wallpaper != nil {
		adjust = []float32{1.65, 1.03, .88}
	}
	tint := []float32{14.0 / 255, 15.0 / 255, 20.0 / 255, .72}
	if g.view.Modal == "diagnostics" || g.view.Modal == "nodeSheet" {
		tint = []float32{12.0 / 255, 13.0 / 255, 18.0 / 255, .68}
	}
	g.sourceGlass(dst, r, radius, g.modalBackdrop, adjust, tint, []float32{0, 0, 0, 0}, .22)
	g.sourceCardShadow(dst, r, "theme-popover-shadow")
}

func (g *Game) popoverGlass(dst *ebiten.Image, r rect, radius float64) {
	m := cardMaterial(g.wallpaper != nil, g.themeShade())
	g.sourceGlass(dst, r, radius, g.glassBackdrop, m.adjust, []float32{14.0 / 255, 15.0 / 255, 20.0 / 255, .72}, []float32{0, 0, 0, 0}, .22)
}
