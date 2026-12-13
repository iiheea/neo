package rainui

import (
	"github.com/hajimehoshi/ebiten/v2"
	"image"
)

// Independently verified controls and overlays may sample a local backdrop.
// Default cards keep sharp wallpaper; the user-controlled card filter is separate.
func (g *Game) prepareGlassBackdrop(dst *ebiten.Image, sigma float64) {
	dst.Clear()
	if g.wallpaper == nil {
		return
	}
	g.blurBackdrop(dst, g.backdrop, sigma)
}

func (g *Game) releaseGlassBackdrop() {
	if g.glassBackdrop != nil {
		g.glassBackdrop.Dispose()
		g.glassBackdrop = nil
	}
	g.glassBackdropDirty = true
}

// Only the wallpaper popover samples this material. Ordinary pages and cards
// do not need a permanently allocated copy or its Gaussian scratch images.
func (g *Game) preparePopoverBackdrop() {
	if !g.wallpaperOpen && g.wallpaperAnim.value == 0 {
		g.releaseGlassBackdrop()
		return
	}
	w, h := max(1, (g.base.Bounds().Dx()+3)/4), max(1, (g.base.Bounds().Dy()+3)/4)
	if g.glassBackdrop == nil || g.glassBackdrop.Bounds().Size() != image.Pt(w, h) {
		g.releaseGlassBackdrop()
		g.glassBackdrop = ebiten.NewImage(w, h)
	}
	if g.glassBackdropDirty {
		g.prepareGlassBackdrop(g.glassBackdrop, cardMaterial(g.wallpaper != nil, g.themeShade()).blur)
		g.glassBackdropDirty = false
	}
}

func (g *Game) releaseUnusedBlurScratch() {
	if g.glassBackdrop != nil || g.cardBackdrop != nil || g.modalBackdrop != nil || g.blurScratchA == nil {
		return
	}
	g.blurScratchA.Dispose()
	g.blurScratchB.Dispose()
	g.blurScratchA, g.blurScratchB = nil, nil
}

func (g *Game) blurBackdrop(dst, source *ebiten.Image, sigma float64) {
	dst.Clear()
	w, h := dst.Bounds().Dx(), dst.Bounds().Dy()
	if g.blurScratchA == nil || g.blurScratchA.Bounds().Dx() != w || g.blurScratchA.Bounds().Dy() != h {
		if g.blurScratchA != nil {
			g.blurScratchA.Dispose()
			g.blurScratchB.Dispose()
		}
		g.blurScratchA, g.blurScratchB = ebiten.NewImage(w, h), ebiten.NewImage(w, h)
	}
	a, b := g.blurScratchA, g.blurScratchB
	a.Clear()
	b.Clear()
	op := &ebiten.DrawImageOptions{Filter: ebiten.FilterLinear}
	op.GeoM.Scale(float64(w)/float64(source.Bounds().Dx()), float64(h)/float64(source.Bounds().Dy()))
	a.DrawImage(source, op)
	// Two separable Gaussian passes combine to the requested sigma. Adjacent
	// samples are interpolated by the shader; sparse point samples produced
	// the visible horizontal/vertical bands in the previous material.
	sx := sigma * g.scale * float64(w) / float64(source.Bounds().Dx()) / 1.41421356237
	sy := sigma * g.scale * float64(h) / float64(source.Bounds().Dy()) / 1.41421356237
	for range 2 {
		b.Clear()
		b.DrawRectShader(w, h, g.blurShader, &ebiten.DrawRectShaderOptions{Images: [4]*ebiten.Image{a}, Uniforms: map[string]any{"Direction": []float32{1, 0}, "Sigma": float32(sx)}})
		a.Clear()
		a.DrawRectShader(w, h, g.blurShader, &ebiten.DrawRectShaderOptions{Images: [4]*ebiten.Image{b}, Uniforms: map[string]any{"Direction": []float32{0, 1}, "Sigma": float32(sy)}})
	}
	dst.DrawImage(a, nil)
}

func (g *Game) sourceGlass(dst *ebiten.Image, r rect, radius float64, backdrop *ebiten.Image, adjust []float32, tint, border []float32, inset float32) {
	g.quad(dst, r, g.sourceGlassShader, [4]*ebiten.Image{backdrop}, map[string]any{
		"Size":   []float32{float32(r.w * g.scale), float32(r.h * g.scale)},
		"Origin": []float32{float32(r.x * g.scale), float32(r.y * g.scale)},
		"Radius": float32(radius * g.scale), "BorderWidth": float32(g.scale),
		"Tint": tint, "Border": border, "InsetHighlight": inset, "Adjust": adjust, "HasBackdrop": float32(1),
		"BackdropScale": []float32{float32(backdrop.Bounds().Dx()) / float32(g.base.Bounds().Dx()), float32(backdrop.Bounds().Dy()) / float32(g.base.Bounds().Dy())},
	})
}

func (g *Game) subscriptionPanel(dst *ebiten.Image, r rect, radius float64, tint, border []float32) {
	g.quad(dst, r, g.sourceGlassShader, [4]*ebiten.Image{}, map[string]any{
		"Size": []float32{float32(r.w * g.scale), float32(r.h * g.scale)}, "Radius": float32(radius * g.scale),
		"BorderWidth": float32(g.scale), "Tint": tint, "Border": border,
	})
}

func (g *Game) subscriptionParentGlass(dst *ebiten.Image, r rect) {
	// Only the outer card samples wallpaper. Its nested surfaces retain this
	// filtered parent and the original transparent tint/effect layering.
	tint := cardMaterial(g.wallpaper != nil, g.themeShade()).tint
	if g.cardBackdrop != nil {
		g.cardSurface(dst, r, 16, tint, []float32{0, 0, 0, 0})
	} else {
		g.paintSourceCardBackground(dst, r, 16, tint)
	}
	g.sourceCardShadow(dst, r, "subscription-parent-shadow")
}

func (g *Game) subscriptionGlass(dst *ebiten.Image, r rect, progress float64, hovered bool) {
	// subscription-cards.css: .nr-card, :hover, and no-wallpaper override.
	tint := []float32{10.0 / 255, 12.0 / 255, 18.0 / 255, float32(g.themeShade())}
	if g.wallpaper == nil {
		tint = []float32{1, 1, 1, 6.0 / 255}
	}
	a := float32(.17 + .1*progress)
	border := []float32{225.0 / 255, 237.0 / 255, 251.0 / 255, a}
	if hovered {
		border = []float32{207.0 / 255, 221.0 / 255, 238.0 / 255, 77.0 / 255}
	}
	// With the real DOM hierarchy, hiding only decorative rain and
	// toggling the declared card filter leaves all interior wallpaper pixels
	// unchanged at the default blur=0. The outer parent owns the optional card
	// filter; repainting wallpaper here would erase its tint and other layers.
	g.subscriptionPanel(dst, r, 25, tint, border)
	g.sourceCardShadow(dst, r, "subscription-shadow")
}

// Slice the original CSS shadow at its straight edges. The source box is
// 200x200 with 40px outer padding, exported at 4x by the source-inspection
// script. Corners stay unscaled; only uniform straight edge spans stretch.
func (g *Game) sourceCardShadow(dst *ebiten.Image, r rect, name string) {
	shadow := g.shadowAsset(name)
	if shadow == nil {
		return
	}
	g.paintShadowTiles(dst, r, name, shadow)
}

func (g *Game) paintShadowTiles(dst *ebiten.Image, r rect, name string, shadow *shadowAsset) {
	size := shadow.size
	s := float64(size.X) / 280
	source := [4]float64{0, 100, 180, 280}
	targetX := [4]float64{r.x - 40, r.x + 60, r.x + r.w - 60, r.x + r.w + 40}
	targetY := [4]float64{r.y - 40, r.y + 60, r.y + r.h - 60, r.y + r.h + 40}
	if len(name) > 6 && name[:6] == "theme-" {
		s = float64(size.X) / 360
		corner := min(48, min(r.w, r.h)/2)
		source = [4]float64{0, 80 + corner, 280 - corner, 360}
		targetX = [4]float64{r.x - 80, r.x + corner, r.x + r.w - corner, r.x + r.w + 80}
		targetY = [4]float64{r.y - 80, r.y + corner, r.y + r.h - corner, r.y + r.h + 80}
	}
	// Small controls use the original material, but are not these card shadows.
	if (r.w < 120 || r.h < 120) && !(len(name) > 6 && name[:6] == "theme-") {
		return
	}
	for row := range 3 {
		for col := range 3 {
			original := image.Rect(int(source[col]*s), int(source[row]*s), int(source[col+1]*s), int(source[row+1]*s))
			for _, img := range shadow.tiles {
				bounds := original.Intersect(img.Bounds())
				if bounds.Empty() {
					continue
				}
				part := img.SubImage(bounds).(*ebiten.Image)
				op := &ebiten.DrawImageOptions{Filter: ebiten.FilterLinear}
				op.GeoM.Translate(float64(bounds.Min.X-original.Min.X), float64(bounds.Min.Y-original.Min.Y))
				op.GeoM.Scale((targetX[col+1]-targetX[col])*g.scale/float64(original.Dx()), (targetY[row+1]-targetY[row])*g.scale/float64(original.Dy()))
				op.GeoM.Translate(targetX[col]*g.scale, targetY[row]*g.scale)
				dst.DrawImage(part, op)
			}
		}
	}
}
