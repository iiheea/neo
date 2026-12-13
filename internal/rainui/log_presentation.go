package rainui

import (
	"image/color"
	"math"

	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/text/v2"
)

const logTimestampSize = 12.5

// Keep the log row in the existing Rain layout: timestamp at the left and the
// complete stored message beside it. Long messages wrap within the row.
func (g *Game) logMessageLayout(rowWidth float64) (textOffset, textWidth float64) {
	// Match the source's natural timestamp width and 10px flex gap; an
	// arbitrary 100px column pushes every message away from its timestamp.
	timestampAndGap := math.Ceil(g.weightedWidth("00:00:00", logTimestampSize, 600, true)) + 10
	textOffset = min(timestampAndGap, max(1, rowWidth-1))
	textWidth = max(1, rowWidth-textOffset)
	return
}

func (g *Game) logFirstBaseline(y, size float64) float64 {
	metrics := g.fonts.weight(size*g.scale, 600, false).Metrics()
	ascent, descent := metrics.HAscent/g.scale, metrics.HDescent/g.scale
	return y + 6 + ((size+6)-(ascent+descent))/2 + ascent
}

// Both columns share the first line's baseline, including wrapped records.
// Draw at the final DPI with the source glyph path, without a text shadow.
func (g *Game) paintLogText(dst *ebiten.Image, value string, x, baseline, size float64, mono bool, ink color.NRGBA) {
	face := g.fonts.weight(size*g.scale, 600, mono)
	op := &text.DrawOptions{}
	op.GeoM.Translate(textPixel(x*g.scale), math.Round(baseline*g.scale)-face.Metrics().HAscent)
	ink = g.themeColor(ink)
	op.ColorScale.ScaleWithColor(ink)
	g.drawSourceText(dst, value, face, fontKey{fontSizeKey(size * g.scale), 600, mono}, ink, op)
}
