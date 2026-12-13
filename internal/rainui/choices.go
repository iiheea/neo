package rainui

// Source: neo-controls.js and liquid-native.css .neo-choice-menu. One overlay
// outside card/list clips, dismissed by outside click, Escape, Tab or resize.
import (
	"fmt"
	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/inpututil"
	"image"
	"image/color"
	"math"
)

type choiceOption struct{ value, label string }
type choiceMenu struct {
	id              string
	anchor          rect
	options         []choiceOption
	selected        string
	index           int
	elapsed, scroll float64
	onChange        func(string)
	width, height   float64
}

func (g *Game) choiceButton(dst *ebiten.Image, id, label, value string, options []choiceOption, r rect, fn func(string)) {
	m := g.control(id)
	g.buttonSurface(dst, r.inset(m.press), m.hover, false)
	const size = 13.0 // Match settingLayout even when a choice wraps to two rows.
	lines := g.wrapWeighted(label, size, r.w-38, 600, false)
	y := r.y + (r.h-float64(len(lines))*18)/2
	for i, line := range lines {
		g.weightedLabel(dst, line, r.x+11, y+float64(i)*18, size, 600, fg, false)
	}
	g.addHit(id, r, func() {
		if g.choice != nil && g.choice.id == id {
			g.choice = nil
			g.dirty = true
			return
		}
		index := 0
		for i, o := range options {
			if o.value == value {
				index = i
			}
		}
		g.choice = &choiceMenu{id: id, anchor: r, options: options, selected: value, index: index, onChange: fn, width: g.w, height: g.h}
		g.blur()
		g.dirty = true
	})
	g.icon(dst, "chevron", r.x+r.w-20, r.y+(r.h-12)/2, 12, text3)
}
func (g *Game) choiceGeometry(c *choiceMenu) (rect, []float64) {
	w := min(g.w-24, max(190, c.anchor.w))
	heights := make([]float64, len(c.options))
	total := 12.0
	for i, o := range c.options {
		heights[i] = max(40, float64(len(g.wrap(o.label, 14, w-50)))*20+18)
		total += heights[i]
	}
	below, above := g.h-c.anchor.y-c.anchor.h-19, c.anchor.y-19
	up := below < min(total, 220) && above > below
	space := below
	if up {
		space = above
	}
	h := min(total, max(48, space))
	y := c.anchor.y + c.anchor.h + 7
	if up {
		y = c.anchor.y - 7 - h
	}
	return rect{clamp(c.anchor.x, 12, max(12, g.w-w-12)), max(12, y), w, h}, heights
}
func (g *Game) drawChoice(dst *ebiten.Image) {
	c := g.choice
	if c == nil {
		return
	}
	r, heights := g.choiceGeometry(c)
	output := dst
	bounds := image.Rect(int(math.Floor(r.x*g.scale)), int(math.Floor(r.y*g.scale)), int(math.Ceil((r.x+r.w)*g.scale)), int(math.Ceil((r.y+r.h)*g.scale)))
	if g.choiceLayer == nil || g.choiceLayer.Bounds() != bounds {
		if g.choiceLayer != nil {
			g.choiceLayer.Dispose()
		}
		g.choiceLayer = ebiten.NewImageWithOptions(bounds, nil)
	}
	dst = g.choiceLayer
	dst.Clear()
	g.hits = g.hits[:0]
	g.hitClip = rect{}
	g.addHit("choiceDismiss", rect{0, 0, g.w, g.h}, func() { g.choice = nil; g.dirty = true })
	// Original menu is intentionally near-opaque with a 20px radius.
	progress := choiceEase(c.elapsed / .15)
	g.panel(dst, r, 20, color.NRGBA{22, 26, 34, 247}, .17)
	clipR := r.inset(6)
	layer := g.clip(dst, clipR)
	g.hitClip = clipR
	total := 0.0
	for _, h := range heights {
		total += h
	}
	c.scroll = clamp(c.scroll, 0, max(0, total-clipR.h))
	y := clipR.y - c.scroll
	for i, o := range c.options {
		b := rect{clipR.x, y, clipR.w, heights[i]}
		y += b.h
		if !b.intersects(clipR) {
			continue
		}
		if i == c.index || g.hovered == fmt.Sprintf("choiceOption%d", i) {
			g.panel(layer, b, 14, color.NRGBA{127, 182, 246, 38}, 0)
		}
		ink := fg
		if o.value == c.selected {
			ink = color.NRGBA{185, 220, 255, 255}
		}
		lines := g.wrap(o.label, 14, b.w-38)
		for j, line := range lines {
			g.label(layer, line, b.x+13, b.y+9+float64(j)*20, 14, ink)
		}
		if o.value == c.selected {
			g.icon(layer, "check", b.x+b.w-24, b.y+(b.h-12)/2, 12, ink)
		}
		g.addHit(fmt.Sprintf("choiceOption%d", i), b, func() { g.choice = nil; c.onChange(o.value); g.dirty = true })
	}
	g.hitClip = rect{}
	g.scrollbar(dst, clipR, total, c.scroll)
	op := &ebiten.DrawImageOptions{Filter: ebiten.FilterLinear}
	scale := mix(.985, 1, progress)
	op.GeoM.Scale(scale, scale)
	op.GeoM.Translate(float64(bounds.Min.X)+float64(bounds.Dx())*(1-scale)/2, float64(bounds.Min.Y)+float64(bounds.Dy())*(1-scale)/2+3*(1-progress)*g.scale)
	op.ColorScale.ScaleAlpha(float32(progress))
	output.DrawImage(dst, op)
}
func choiceEase(t float64) float64 {
	if t <= 0 {
		return 0
	}
	if t >= 1 {
		return 1
	}
	lo, hi := 0.0, 1.0
	for range 18 {
		u := (lo + hi) / 2
		x := 3*(1-u)*u*u*.58 + u*u*u
		if x < t {
			lo = u
		} else {
			hi = u
		}
	}
	u := (lo + hi) / 2
	return 3*(1-u)*u*u + u*u*u
}
func (g *Game) updateChoice(dt float64) bool {
	c := g.choice
	if c == nil {
		return false
	}
	if c.width != g.w || c.height != g.h {
		g.choice = nil
		g.dirty = true
		return false
	}
	oldElapsed := c.elapsed
	c.elapsed += dt
	if oldElapsed < .15 {
		g.dirty = true
	}
	if inpututil.IsKeyJustPressed(ebiten.KeyEscape) || inpututil.IsKeyJustPressed(ebiten.KeyTab) {
		g.choice = nil
		g.dirty = true
		return true
	}
	next := c.index
	if inpututil.IsKeyJustPressed(ebiten.KeyArrowDown) {
		next++
	}
	if inpututil.IsKeyJustPressed(ebiten.KeyArrowUp) {
		next--
	}
	if inpututil.IsKeyJustPressed(ebiten.KeyHome) {
		next = 0
	}
	if inpututil.IsKeyJustPressed(ebiten.KeyEnd) {
		next = len(c.options) - 1
	}
	if next != c.index && len(c.options) > 0 {
		c.index = (next + len(c.options)) % len(c.options)
		r, hs := g.choiceGeometry(c)
		y := 0.0
		for i, h := range hs {
			if i == c.index {
				if y < c.scroll {
					c.scroll = y
				}
				if y+h > c.scroll+r.h-12 {
					c.scroll = y + h - r.h + 12
				}
				break
			}
			y += h
		}
		g.dirty = true
	}
	if (inpututil.IsKeyJustPressed(ebiten.KeyEnter) || inpututil.IsKeyJustPressed(ebiten.KeySpace)) && len(c.options) > 0 {
		g.choice = nil
		c.onChange(c.options[c.index].value)
		g.dirty = true
		return true
	}
	return false
}
