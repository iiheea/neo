package rainui

// CSS declaration parameters, not proof of effective backdrop sampling. The
// full DOM renders ordinary cards over sharp wallpaper: glass() uses only tint.
// These filter parameters are reserved for independently verified overlays.
import (
	"github.com/hajimehoshi/ebiten/v2"
	"image"
	"image/color"
	"math"
)

type surfaceMaterial struct {
	tint, border, adjust []float32
	blur                 float64
}

func cardMaterial(wallpaper bool, shade float64) surfaceMaterial {
	m := surfaceMaterial{tint: []float32{10.0 / 255, 12.0 / 255, 18.0 / 255, float32(shade)}, border: []float32{1, 1, 1, .075}, adjust: []float32{1.85, 1.04, 1.05}, blur: 11}
	if wallpaper {
		m.adjust = []float32{1.65, 1.03, .88}
		m.blur = 22
	}
	return m
}
func subMaterial(shade, hover, border float64) surfaceMaterial {
	return surfaceMaterial{tint: []float32{float32(mix(8, 14, hover) / 255), float32(mix(10, 18, hover) / 255), float32(mix(16, 28, hover) / 255), float32(mix(shade, min(1, shade+.08), hover))}, border: []float32{1, 1, 1, float32(border)}}
}
func (g *Game) subSurface(dst *ebiten.Image, r rect, radius, hover, border float64) {
	m := subMaterial(g.themeShade(), hover, border)
	g.subscriptionPanel(dst, r, radius, m.tint, m.border)
}
func (g *Game) nodeSurface(dst *ebiten.Image, r rect, hover float64, selected, inUse bool) {
	m := subMaterial(g.themeShade(), 0, mix(.09, .28, hover))
	m.tint = []float32{float32(mix(8, 16, hover) / 255), float32(mix(10, 20, hover) / 255), float32(mix(16, 28, hover) / 255), float32(mix(g.themeShade(), min(1, g.themeShade()+.08), hover))}
	if selected {
		m.border = []float32{186.0 / 255, 226.0 / 255, 1, .48}
	}
	if !inUse {
		g.cardSurface(dst, r, 16, m.tint, m.border)
		g.sourceCardShadow(dst, r, "theme-node-shadow")
		return
	}
	whiteAlpha, blueAlpha := nodeInUseGradientAlpha(g.themeShade(), hover)
	g.gradientSurface(dst, r, 16, g.cardBackdrop, []float32{1, 1, 1}, []float32{1, 1, 1, whiteAlpha}, []float32{116.0 / 255, 190.0 / 255, 1, blueAlpha}, []float32{116.0 / 255, 190.0 / 255, 1, blueAlpha}, .999, []float32{.4226183, .9063078}, []float32{190.0 / 255, 228.0 / 255, 1, .66}, .58, 0)
}

// Node search, filters and delay chips share the global card material. Keep
// their hit targets and control-specific focus/selection treatments separate.
func nodeToolbarMaterial(wallpaper bool, shade, hover, border float64) surfaceMaterial {
	m := cardMaterial(wallpaper, shade)
	hover = clamp(hover, 0, 1)
	shade = clamp(shade, 0, 1)
	m.tint[3] = float32(mix(shade, min(1, shade+.08), hover))
	m.border = []float32{1, 1, 1, float32(border)}
	return m
}

func (g *Game) nodeToolbarSurface(dst *ebiten.Image, r rect, radius, hover, border float64) {
	m := nodeToolbarMaterial(g.wallpaper != nil, g.themeShade(), hover, border)
	g.cardSurface(dst, r, radius, m.tint, m.border)
}

func (g *Game) nodeToolbarButtonSurface(dst *ebiten.Image, r rect, hover float64, primary bool) {
	if primary {
		strength := mix(.72, .88, clamp(g.themeShade(), 0, 1))
		k := float32(mix(1, 1.08, hover))
		g.gradientSurface(dst, r, r.h/2, nil, []float32{1, 1, 1}, []float32{118.0 / 255 * k, 194.0 / 255 * k, k, float32(strength)}, []float32{36.0 / 255 * k, 127.0 / 255 * k, k, float32(strength)}, []float32{36.0 / 255 * k, 127.0 / 255 * k, k, float32(strength)}, .999, []float32{.3420201, .9396926}, []float32{190.0 / 255, 228.0 / 255, 1, float32(mix(.48, .68, g.themeShade()))}, .62, 0)
		return
	}
	g.nodeToolbarSurface(dst, r, r.h/2, hover, mix(.08, .16, hover))
}

// The connected-node gradient is an accent layer on the card. Scale its fill
// with the same global card-shade setting as ordinary node cards, while its
// border remains visible as the connection-state indicator.
func nodeInUseGradientAlpha(shade, hover float64) (white, blue float32) {
	shade = clamp(shade, 0, 1)
	hover = clamp(hover, 0, 1)
	strength := mix(shade, min(1, shade+.08), hover)
	return float32(.16 * strength), float32(.12 * strength)
}

func (g *Game) gradientSurface(dst *ebiten.Image, r rect, radius float64, backdrop *ebiten.Image, adjust, top, middle, bottom []float32, at float32, direction, border []float32, inset, bottomInset float32) {
	u := map[string]any{"Size": []float32{float32(r.w * g.scale), float32(r.h * g.scale)}, "Origin": []float32{float32(r.x * g.scale), float32(r.y * g.scale)}, "Radius": float32(radius * g.scale), "BorderWidth": float32(g.scale), "Border": border, "InsetHighlight": inset, "BottomInset": bottomInset, "GradientTop": top, "GradientMiddle": middle, "GradientBottom": bottom, "GradientAt": at, "GradientDirection": direction, "Adjust": adjust}
	if backdrop != nil {
		u["HasBackdrop"] = float32(1)
		u["BackdropScale"] = []float32{float32(backdrop.Bounds().Dx()) / float32(g.base.Bounds().Dx()), float32(backdrop.Bounds().Dy()) / float32(g.base.Bounds().Dy())}
	}
	g.quad(dst, r, g.sourceGlassShader, [4]*ebiten.Image{backdrop}, u)
}
func (g *Game) lens(dst *ebiten.Image, r rect, radius float64, mode bool) {
	if g.paintingModal {
		g.modalLenses = append(g.modalLenses, modalLens{r, radius, mode})
		return
	}
	top, mid, bottom, at := float32(.13), float32(.03), float32(.07), float32(.56)
	adjust := []float32{2.05, 1.06, 1.08}
	sigma := 8.0
	inset, low, border := float32(.24), float32(.08), float32(.14)
	shadow := "theme-lens-shadow"
	if g.wallpaper != nil {
		top, mid, bottom, at = .20, .035, .11, .54
		adjust = []float32{1.85, 1.05, .92}
		sigma = 18
	}
	if mode {
		top, mid, bottom, at = 18.0/255, 4.0/255, 10.0/255, .58
		adjust = []float32{1.15, 1, 1}
		sigma = 4
		inset, low, border = 51.0/255, 18.0/255, 32.0/255
		shadow = "theme-mode-shadow"
	}
	// A lens samples its painted ancestor card, not raw wallpaper. The two
	// small buffers are reused across every lens and are outside page caches.
	backdrop, origin := g.lensSource(dst, r, sigma)
	u := map[string]any{"Size": []float32{float32(r.w * g.scale), float32(r.h * g.scale)}, "Origin": origin, "Radius": float32(radius * g.scale), "BorderWidth": float32(g.scale), "HasBackdrop": float32(1), "BackdropScale": []float32{.25, .25}, "Adjust": adjust, "Border": []float32{1, 1, 1, border}, "InsetHighlight": inset, "BottomInset": low, "GradientTop": []float32{1, 1, 1, top}, "GradientMiddle": []float32{1, 1, 1, mid}, "GradientBottom": []float32{1, 1, 1, bottom}, "GradientAt": at}
	g.quad(dst, r, g.sourceGlassShader, [4]*ebiten.Image{backdrop}, u)
	g.sourceCardShadow(dst, r, shadow)
}

func (g *Game) lensSource(dst *ebiten.Image, r rect, sigma float64) (*ebiten.Image, []float32) {
	pad := int(math.Ceil(3*sigma*g.scale)) + 4
	x, y := int(math.Floor(r.x*g.scale))-pad, int(math.Floor(r.y*g.scale))-pad
	w, h := (int(math.Ceil(r.w*g.scale))+2*pad+3)/4, (int(math.Ceil(r.h*g.scale))+2*pad+3)/4
	if g.lensScratchA == nil || g.lensScratchA.Bounds().Dx() < w || g.lensScratchA.Bounds().Dy() < h {
		if g.lensScratchA != nil {
			w = max(w, g.lensScratchA.Bounds().Dx())
			h = max(h, g.lensScratchA.Bounds().Dy())
			g.lensScratchA.Dispose()
			g.lensScratchB.Dispose()
		}
		g.lensScratchA, g.lensScratchB = ebiten.NewImage(w, h), ebiten.NewImage(w, h)
	}
	a, b := g.lensScratchA, g.lensScratchB
	a.Clear()
	b.Clear()
	source := dst
	// Clipped page controls still sample the whole parent. Modal controls use
	// modalLayer; their compositor backdrop was prepared before painting them.
	if g.pagePaintTarget != nil {
		source = g.pagePaintTarget
	} else if dst.Bounds() != g.base.Bounds() {
		if g.view.Modal != "" && g.modalLayer != nil {
			source = g.modalLayer
		} else {
			source = g.base
		}
	}
	copyPart := func(src *ebiten.Image) {
		bounds := image.Rect(x, y, x+w*4, y+h*4).Intersect(src.Bounds())
		if bounds.Empty() {
			return
		}
		part := src.SubImage(bounds).(*ebiten.Image)
		op := &ebiten.DrawImageOptions{Filter: ebiten.FilterLinear}
		op.GeoM.Scale(.25, .25)
		op.GeoM.Translate(float64(bounds.Min.X-x)/4, float64(bounds.Min.Y-y)/4)
		a.DrawImage(part, op)
	}
	if source == g.transitionImage {
		copyPart(g.base)
	}
	copyPart(source)
	for range 2 {
		b.Clear()
		b.DrawRectShader(b.Bounds().Dx(), b.Bounds().Dy(), g.blurShader, &ebiten.DrawRectShaderOptions{Images: [4]*ebiten.Image{a}, Uniforms: map[string]any{"Direction": []float32{1, 0}, "Sigma": float32(sigma * g.scale / 4 / math.Sqrt2)}})
		a.Clear()
		a.DrawRectShader(a.Bounds().Dx(), a.Bounds().Dy(), g.blurShader, &ebiten.DrawRectShaderOptions{Images: [4]*ebiten.Image{b}, Uniforms: map[string]any{"Direction": []float32{0, 1}, "Sigma": float32(sigma * g.scale / 4 / math.Sqrt2)}})
	}
	return a, []float32{float32(r.x*g.scale - float64(x)), float32(r.y*g.scale - float64(y))}
}
func (g *Game) buttonSurface(dst *ebiten.Image, r rect, hover float64, primary bool) {
	if primary {
		k := float32(mix(1, 1.08, hover))
		g.gradientSurface(dst, r, r.h/2, nil, []float32{1, 1, 1}, []float32{118.0 / 255 * k, 194.0 / 255 * k, k, .88}, []float32{36.0 / 255 * k, 127.0 / 255 * k, k, .88}, []float32{36.0 / 255 * k, 127.0 / 255 * k, k, .88}, .999, []float32{.3420201, .9396926}, []float32{190.0 / 255, 228.0 / 255, 1, .68}, .62, 0)
	} else {
		g.subscriptionPanel(dst, r, r.h/2, []float32{1, 1, 1, float32(mix(.065, .14, hover))}, []float32{1, 1, 1, float32(mix(.10, .28, hover))})
	}
}
func white(a float64) color.NRGBA { return color.NRGBA{255, 255, 255, uint8(clamp(a, 0, 1) * 255)} }
