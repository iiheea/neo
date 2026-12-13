package rainui

import (
	"image"
	"image/color"
	"math"
	"unicode/utf8"

	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/text/v2"
)

// .floating-glass-bar keeps the source's flex padding, gaps and the natural
// width of its wallpaper label. Drawing and pointer input use the same boxes.
type chromeLayout struct {
	header, title, tools, wallpaper, wallpaperIcon, wallpaperLabel, separator rect
	buttons, icons                                                            [3]rect
	titleBaseline, wallpaperBaseline                                          float64
}

func (g *Game) layoutChrome(mainX float64, title string) chromeLayout {
	const size, spacing = 17.0, -.02 * 17
	titleWidth := math.Ceil((g.fonts.cssTextWidth(title, size, 700, false)+float64(utf8.RuneCountInString(title))*spacing)*64) / 64
	labelWidth := math.Ceil(g.fonts.cssTextWidth("壁纸", 11.5, 560, false)*64) / 64
	buttonWidth := 20 + 13 + 5 + labelWidth
	toolsWidth := 12 + buttonWidth + 5 + 3*28 + 4*4
	l := chromeLayout{
		header: rect{mainX, 10, g.w - mainX - 10, 38},
		title:  rect{mainX + 2, 18, titleWidth, 22}, titleBaseline: 36,
		tools: rect{g.w - 12 - toolsWidth, 11, toolsWidth, 36},
	}
	l.wallpaper = rect{l.tools.x + 6, l.tools.y + 5, buttonWidth, 26}
	l.wallpaperIcon = rect{l.wallpaper.x + 10, l.wallpaper.y + 6.5, 13, 13}
	l.wallpaperLabel = rect{l.wallpaperIcon.x + 18, l.wallpaper.y + 5.5, labelWidth, 15}
	l.wallpaperBaseline = l.wallpaperLabel.y + 12
	l.separator = rect{l.wallpaper.x + buttonWidth + 6, l.tools.y + 11, 1, 14}
	for i, size := range [3]float64{11, 10, 10} {
		l.buttons[i] = rect{l.separator.x + 7 + float64(i)*32, l.tools.y + 6, 28, 24}
		r := l.buttons[i]
		l.icons[i] = rect{r.x + (r.w-size)/2, r.y + (r.h-size)/2, size, size}
	}
	return l
}

// Preserve the source's inline baseline and horizontal glyph phases. Integer
// top-left rounding loses the half-pixel label placement at fractional DPRs.
func (g *Game) paintChromeText(dst *ebiten.Image, value string, x, baseline, size float64, weight int, tracking float64, ink color.NRGBA) {
	g.paintChromeTextOffset(dst, value, x, baseline, size, weight, tracking, ink, image.Point{})
}

func (g *Game) paintChromeTextOffset(dst *ebiten.Image, value string, x, baseline, size float64, weight int, tracking float64, ink color.NRGBA, offset image.Point) {
	face := g.fonts.weight(size*g.scale, weight, false)
	font := fontKey{fontSizeKey(size * g.scale), weight, false}
	ink = g.themeColor(ink)
	op := &text.DrawOptions{}
	ascent := float64(int(face.Metrics().HAscent*64)) / 64
	// Original inline text snaps the logical baseline before applying device
	// scale; keep a diagnostic tile translation outside that source rounding.
	op.GeoM.Translate(float64(offset.X)+x*g.scale, float64(offset.Y)+math.Floor(baseline+.5)*g.scale-ascent)
	op.ColorScale.ScaleWithColor(ink)
	paint := func(target *ebiten.Image, draw *text.DrawOptions) {
		if tracking == 0 {
			text.Draw(target, value, face, draw)
			return
		}
		advance := 0.0
		for _, r := range value {
			d := *draw
			var shift ebiten.GeoM
			shift.Translate(cssFloor(advance)*g.scale, 0)
			shift.Concat(draw.GeoM)
			d.GeoM = shift
			text.Draw(target, string(r), face, &d)
			advance += g.fonts.cssTextWidth(string(r), size, weight, false) + tracking
		}
	}
	g.drawTextShadowPaint(dst, value, face, font, op, ink.A, int(math.Round(tracking*g.scale*256)), paint)
	g.drawSourceTextTracking(dst, value, face, font, ink, op, tracking*g.scale)
}

func (g *Game) recordChromeGeometry(l chromeLayout) {
	if g.check == nil {
		return
	}
	for _, entry := range []struct {
		selector string
		box      rect
	}{
		{".stage-header", l.header}, {".page-crumb", l.title}, {".floating-glass-bar", l.tools},
		{"#btn-wallpaper", l.wallpaper}, {"#btn-wallpaper>svg", l.wallpaperIcon}, {"#wallpaper-label", l.wallpaperLabel}, {".bar-sep", l.separator},
		{"#win-min", l.buttons[0]}, {"#win-min>svg", l.icons[0]}, {"#win-max", l.buttons[1]}, {"#win-max>svg", l.icons[1]}, {"#win-close", l.buttons[2]}, {"#win-close>svg", l.icons[2]},
	} {
		g.check.recordGeometry(entry.selector, entry.box)
	}
}
