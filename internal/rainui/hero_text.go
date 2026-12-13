package rainui

import (
	"image/color"
	"math"
	"unicode"

	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/text/v2"
)

// The production .ip-value inherits -.02em spacing. Measure exact system
// advances before Blink's final 1/64px rounding; rounding each glyph first
// changes the IP width and wrapping.
func (g *Game) heroRuneAdvance(r rune, size float64) float64 {
	if unicode.Is(unicode.Han, r) && g.fonts.systemMono != nil {
		key := cjkKey(fontSizeKey(size), 700, true)
		g.fonts.weight(size, 700, true)
		face := g.fonts.cjkFaces[key].(*text.GoXFace).UnsafeInternal().(*dwMonoFace)
		return face.glyph(r).exactAdvance
	}
	return text.Advance(string(r), g.fonts.weight(size, 700, true))
}

func (g *Game) heroStatusWidth(s string, size float64) float64 {
	width := 0.0
	for _, r := range s {
		width += g.heroRuneAdvance(r, size) - .02*size
	}
	return math.Ceil(width*64) / 64
}

// Build one source-spaced alpha run for the inherited shadow. The glyph
// cache stays shared, and no frame-sized text texture is introduced.
func (g *Game) paintHeroStatus(dst *ebiten.Image, s string, x, y, size float64, c color.NRGBA) {
	face := g.fonts.weight(size*g.scale, 700, true)
	op := &text.DrawOptions{}
	op.GeoM.Translate(x*g.scale, y*g.scale)
	c = g.themeColor(c)
	op.ColorScale.ScaleWithColor(c)
	paint := func(target *ebiten.Image, draw *text.DrawOptions) {
		advance := 0.0
		for _, r := range s {
			runeDraw := *draw
			var shift ebiten.GeoM
			shift.Translate(cssFloor(advance)*g.scale, 0)
			shift.Concat(draw.GeoM)
			runeDraw.GeoM = shift
			text.Draw(target, string(r), face, &runeDraw)
			advance += g.heroRuneAdvance(r, size) - .02*size
		}
	}
	g.drawTextShadowPaint(dst, s, face, fontKey{fontSizeKey(size * g.scale), 700, true}, op, c.A, -int(math.Round(.02*size*g.scale*256)), paint)
	g.drawSourceTextTracking(dst, s, face, fontKey{fontSizeKey(size * g.scale), 700, true}, c, op, -.02*size*g.scale)
}
