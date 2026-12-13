package rainui

// liquid-glass.css inherits 0 1px 4px #000a6 through the wallpaper
// rail/header/view. subscription-cards.css resets that inheritance and gives
// its information labels their own 0 1px 3px #000b / #0009 shadows.
import (
	"math"

	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/text/v2"
)

type textShadowMode uint8

const (
	textShadowInherited textShadowMode = iota
	textShadowNone
	textShadowSubLabel
	textShadowSubValue
)

const textShadowBudget = 8 << 20
const textShadowEntries = 256

type textShadowKey struct {
	text           string
	font           fontKey
	spacing, sigma int
	letterSpacing  int
	tabular        bool
}

type textShadowImage struct {
	image *ebiten.Image
	pad   int
	bytes int
	used  uint64
}

func (g *Game) textShadowStyle() (blur, opacity float64) {
	switch g.textShadowMode {
	case textShadowNone:
		return 0, 0
	case textShadowSubLabel:
		return 3, 11.0 / 15
	case textShadowSubValue:
		return 3, 9.0 / 15
	default:
		if g.wallpaper != nil {
			return 4, .65
		}
		return 0, 0
	}
}

// Cache only the blurred glyph alpha. Position, foreground color and reveal
// alpha remain independent, so changing values cannot grow a forever cache.
// No wallpaper pixel is blurred and no full-window text buffer is allocated.
func (g *Game) drawTextShadow(dst *ebiten.Image, s string, face text.Face, font fontKey, op *text.DrawOptions, alpha uint8) {
	g.drawTextShadowPaint(dst, s, face, font, op, alpha, 0, func(target *ebiten.Image, draw *text.DrawOptions) { text.Draw(target, s, face, draw) })
}

func (g *Game) drawTextShadowPaint(dst *ebiten.Image, s string, face text.Face, font fontKey, op *text.DrawOptions, alpha uint8, letterSpacing int, paint func(*ebiten.Image, *text.DrawOptions)) {
	blur, opacity := g.textShadowStyle()
	if s == "" || opacity == 0 || alpha == 0 {
		return
	}
	sigma := blur * g.scale / 2 // CSS shadow blur radius -> Gaussian sigma.
	key := textShadowKey{text: s, font: font, spacing: int(math.Round(op.LineSpacing * 256)), sigma: int(math.Round(sigma * 256)), letterSpacing: letterSpacing}
	if g.fonts != nil {
		key.tabular = face == g.fonts.tabularFaces[font]
	}
	if g.textShadows == nil {
		g.textShadows = make(map[textShadowKey]*textShadowImage)
	}
	g.cacheClock++
	shadow := g.textShadows[key]
	if shadow == nil {
		pad := int(math.Ceil(3*sigma)) + 2
		w, h := text.Measure(s, face, op.LineSpacing)
		width, height := max(1, int(math.Ceil(w))+2*pad), max(1, int(math.Ceil(h))+2*pad)
		bytes := width * height * 4
		// Oversized user content is wrapped by layout. Never let a malformed
		// string create a texture larger than the entire shadow budget.
		if bytes > textShadowBudget {
			return
		}
		g.cacheBudgetDirty = true
		mask, scratch := ebiten.NewImage(width, height), ebiten.NewImage(width, height)
		img := ebiten.NewImage(width, height)
		draw := &text.DrawOptions{}
		draw.LineSpacing = op.LineSpacing
		draw.GeoM.Translate(float64(pad), float64(pad))
		paint(mask, draw)
		scratch.DrawRectShader(width, height, g.blurShader, &ebiten.DrawRectShaderOptions{Images: [4]*ebiten.Image{mask}, Uniforms: map[string]any{"Direction": []float32{1, 0}, "Sigma": float32(sigma)}})
		img.DrawRectShader(width, height, g.blurShader, &ebiten.DrawRectShaderOptions{Images: [4]*ebiten.Image{scratch}, Uniforms: map[string]any{"Direction": []float32{0, 1}, "Sigma": float32(sigma)}})
		mask.Dispose()
		scratch.Dispose()
		shadow = &textShadowImage{image: img, pad: pad, bytes: bytes}
		g.textShadows[key] = shadow
		g.textShadowBytes += bytes
		g.textShadowBuilds++
	}
	shadow.used = g.cacheClock
	draw := &ebiten.DrawImageOptions{}
	draw.GeoM.Translate(-float64(shadow.pad), -float64(shadow.pad)+g.scale)
	draw.GeoM.Concat(op.GeoM)
	draw.ColorScale.Scale(0, 0, 0, float32(opacity*float64(alpha)/255))
	dst.DrawImage(shadow.image, draw)
}

func (g *Game) releaseTextShadows() {
	for key, img := range g.textShadows {
		img.image.Dispose()
		delete(g.textShadows, key)
	}
	g.textShadowBytes = 0
}
