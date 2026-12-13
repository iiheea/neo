package rainui

import (
	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/inpututil"
	"github.com/hajimehoshi/ebiten/v2/vector"
	"image/color"
	"sort"
	"strings"
)

// Modal focus is trapped in the current overlay, as in liquid-app.js. Draw
// order is not tab order: the footer is painted before the scrollable body.
func (g *Game) keyboardTargets() []hit {
	items := []hit{}
	for _, h := range g.hits {
		if g.wallpaperOpen && h.id == "wallpaper" {
			continue
		}
		if h.action == nil || strings.Contains(h.id, "Dismiss") || h.id == "drag" || h.id == "modalDismiss" || h.id == "wallpaperDismiss" {
			continue
		}
		items = append(items, h)
	}
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.r.y == b.r.y {
			return a.r.x < b.r.x
		}
		return a.r.y < b.r.y
	})
	return items
}
func (g *Game) focusTarget(h hit) {
	g.blur()
	g.keyboardFocus = h.id
	if strings.HasPrefix(h.id, "field") {
		id := strings.TrimPrefix(h.id, "field")
		g.focused = id
		g.field(id).field.Focus()
	}
	g.dirty = true
}
func (g *Game) updateKeyboard() {
	items := g.keyboardTargets()
	if inpututil.IsKeyJustPressed(ebiten.KeyTab) && len(items) > 0 {
		index := -1
		for i, h := range items {
			if h.id == g.keyboardFocus || h.id == "field"+g.focused {
				index = i
				break
			}
		}
		delta := 1
		if ebiten.IsKeyPressed(ebiten.KeyShift) {
			delta = -1
			if index < 0 {
				index = 0
			}
		}
		index = (index + delta + len(items)) % len(items)
		g.focusTarget(items[index])
		return
	}
	if g.focused != "" {
		return
	}
	if value, ok := g.sliderValue(g.keyboardFocus); ok {
		delta := 0.0
		if inpututil.IsKeyJustPressed(ebiten.KeyArrowLeft) || inpututil.IsKeyJustPressed(ebiten.KeyArrowDown) {
			delta = -.01
		}
		if inpututil.IsKeyJustPressed(ebiten.KeyArrowRight) || inpututil.IsKeyJustPressed(ebiten.KeyArrowUp) {
			delta = .01
		}
		next := clamp(value+delta, 0, 1)
		if inpututil.IsKeyJustPressed(ebiten.KeyHome) {
			next = 0
		}
		if inpututil.IsKeyJustPressed(ebiten.KeyEnd) {
			next = 1
		}
		if next != value {
			g.setSliderValue(g.keyboardFocus, next)
		}
		return
	}
	if inpututil.IsKeyJustPressed(ebiten.KeyEnter) || inpututil.IsKeyJustPressed(ebiten.KeySpace) {
		for _, h := range items {
			if h.id == g.keyboardFocus {
				h.action()
				g.dirty = true
				return
			}
		}
	}
}
func (g *Game) drawKeyboardFocus(dst *ebiten.Image) {
	if g.keyboardFocus == "" || strings.HasPrefix(g.keyboardFocus, "field") {
		return
	}
	for _, h := range g.hits {
		if h.id == g.keyboardFocus {
			ink, offset := accent, 3.0
			if strings.HasPrefix(h.id, "operation") {
				ink = color.NRGBA{226, 232, 240, 184}
			}
			if g.switches[h.id] != nil {
				ink, offset = color.NRGBA{238, 241, 245, 191}, 5
			}
			r := h.r.inset(-offset)
			var p vector.Path
			x, y, w, hh := float32(r.x*g.scale), float32(r.y*g.scale), float32(r.w*g.scale), float32(r.h*g.scale)
			rad := float32(min(16, r.h/2) * g.scale)
			p.MoveTo(x+rad, y)
			p.LineTo(x+w-rad, y)
			p.QuadTo(x+w, y, x+w, y+rad)
			p.LineTo(x+w, y+hh-rad)
			p.QuadTo(x+w, y+hh, x+w-rad, y+hh)
			p.LineTo(x+rad, y+hh)
			p.QuadTo(x, y+hh, x, y+hh-rad)
			p.LineTo(x, y+rad)
			p.QuadTo(x, y, x+rad, y)
			p.Close()
			var scale ebiten.ColorScale
			scale.ScaleWithColor(g.themeColor(ink))
			vector.StrokePath(dst, &p, &vector.StrokeOptions{Width: float32(2 * g.scale)}, &vector.DrawPathOptions{ColorScale: scale, AntiAlias: true})
			return
		}
	}
}
