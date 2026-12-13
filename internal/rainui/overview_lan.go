package rainui

import (
	"math"

	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/text/v2"
)

// Original .card-head-l is a 16px normal line with its baseline 13px below
// the top. Its parent centers it beside a 24px action or 20px count chip.
// Draw from that baseline instead of using a guessed text-top offset.
func overviewHeadingBaseline(row rect) float64 { return row.y + (row.h-16)/2 + 13 }

func (g *Game) drawOverviewHeading(dst *ebiten.Image, title, icon string, row rect) {
	g.icon(dst, icon, row.x, row.y+(row.h-14)/2, 14, accent)
	g.weightedBaselineLabel(dst, title, row.x+21, overviewHeadingBaseline(row), 12, 600, text2)
}

// .lan-ip-big is Cascadia Mono Bold 18px with -.02em tracking. Keep its
// inherited text shadow on the same spaced glyph run, as for the hero IP.
func (g *Game) paintLANAddress(dst *ebiten.Image, s string, x, y float64) {
	const size = 18.0
	face := g.fonts.weight(size*g.scale, 700, true)
	logicalFace := g.fonts.weight(size, 700, true)
	op := &text.DrawOptions{}
	op.GeoM.Translate(x*g.scale, y*g.scale)
	c := g.themeColor(fg)
	op.ColorScale.ScaleWithColor(c)
	paint := func(target *ebiten.Image, draw *text.DrawOptions) {
		advance := 0.0
		for _, r := range s {
			d := *draw
			var shift ebiten.GeoM
			shift.Translate(cssFloor(advance)*g.scale, 0)
			shift.Concat(draw.GeoM)
			d.GeoM = shift
			text.Draw(target, string(r), face, &d)
			advance += text.Advance(string(r), logicalFace) - .02*size
		}
	}
	g.drawTextShadowPaint(dst, s, face, fontKey{fontSizeKey(size * g.scale), 700, true}, op, c.A, -int(math.Round(.02*size*g.scale*256)), paint)
	g.drawSourceTextTracking(dst, s, face, fontKey{fontSizeKey(size * g.scale), 700, true}, c, op, -.02*size*g.scale)
}
