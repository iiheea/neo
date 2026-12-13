package rainui

import (
	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/exp/textinput"
	"github.com/hajimehoshi/ebiten/v2/inpututil"
	"image"
	"rain/internal/platform"
	"strings"
	"unicode/utf8"
)

type editField struct {
	field         textinput.Field
	bounds        rect
	multi         bool
	maxBytes      int
	offset        float64
	size          float64
	leading       float64
	anchor, caret int
}

func (g *Game) field(id string) *editField {
	f := g.fields[id]
	if f == nil {
		f = &editField{maxBytes: 4 << 20}
		g.fields[id] = f
	}
	return f
}
func (g *Game) setField(id, s string) {
	f := g.field(id)
	f.field.SetTextAndSelection(s, len(s), len(s))
	f.anchor, f.caret = len(s), len(s)
	f.offset = 0
	g.dirty = true
}
func (g *Game) fieldText(id string) string { return g.field(id).field.Text() }
func (g *Game) blur() {
	if f := g.fields[g.focused]; f != nil {
		f.field.Blur()
	}
	g.focused = ""
}
func (g *Game) editor(dst *ebiten.Image, id, placeholder string, r rect, multi bool, limit int) {
	g.editorFont(dst, id, placeholder, r, multi, limit, 14)
}
func (g *Game) formEditor(dst *ebiten.Image, id, placeholder string, r rect, multi bool, limit int) {
	g.editorFont(dst, id, placeholder, r, multi, limit, 14)
}
func (g *Game) editorFont(dst *ebiten.Image, id, placeholder string, r rect, multi bool, limit int, size float64) {
	f := g.field(id)
	f.bounds, f.multi, f.maxBytes = r, multi, limit
	f.size = size
	f.leading = 0
	if id == "nodeSearch" || id == "logSearch" {
		border := .10
		if g.focused == id {
			border = .45
		}
		g.nodeToolbarSurface(dst, r, r.h/2, 0, border)
		g.searchIcon(dst, r.x+12, r.y+(r.h-13)/2, 13, text3)
		f.leading = 20
	} else {
		g.panel(dst, r, 10, white(.06), .1)
	}
	area := f.textArea()
	clipped := g.clip(dst, area)
	s := f.field.TextForRendering()
	f.syncSelection()
	if g.focused == id {
		g.scrollEditor(f)
		g.drawEditSelection(clipped, f, area)
	}
	if s == "" {
		g.label(clipped, placeholder, area.x, area.y, size, text3)
	} else if multi {
		lines := g.wrap(s, size, area.w)
		y := area.y - f.offset
		for _, line := range lines {
			if y+20 > area.y && y < area.y+area.h {
				g.label(clipped, line, area.x, y, size, text2)
			}
			y += 20
		}
	} else {
		g.label(clipped, s, area.x-f.offset, area.y, size, text2)
	}
	if g.focused == id && int(g.clock*2)%2 == 0 {
		pos := f.caret
		if n := f.field.UncommittedTextLengthInBytes(); n > 0 {
			a, _ := f.field.Selection()
			pos = a + n
		}
		x, y := g.editPoint(f, s, pos)
		x, y = x+area.x, y+area.y
		if multi {
			y -= f.offset
		} else {
			x -= f.offset
		}
		g.line(clipped, x, y+1, x, y+16, 1, fg)
	}
	g.addHit("field"+id, r, func() {
		if g.focused != id {
			g.blur()
		}
		g.focused = id
		f.field.Focus()
		idx := g.editIndexAt(f, g.mouseX, g.mouseY)
		anchor := idx
		if ebiten.IsKeyPressed(ebiten.KeyShift) {
			anchor = f.anchor
		}
		f.selectRange(anchor, idx)
		g.dirty = true
	})
}
func (g *Game) updateEditor() {
	f := g.field(g.focused)
	before := f.field.TextForRendering()
	a, b := f.field.Selection()
	r := f.bounds
	handled, err := f.field.HandleInputWithBounds(image.Rect(int(r.x), int(r.y), int(r.x+r.w), int(r.y+r.h)))
	if err != nil {
		g.controller.Notice("输入法暂时不可用："+err.Error(), true)
	}
	replace := func(s string) {
		txt := f.field.Text()
		a, b := f.field.Selection()
		if !f.multi {
			s = strings.ReplaceAll(strings.ReplaceAll(s, "\r", ""), "\n", "")
		}
		if len(txt)-(b-a)+len(s) > f.maxBytes {
			g.controller.Notice("输入内容过长", true)
			return
		}
		txt = txt[:a] + s + txt[b:]
		f.field.SetTextAndSelection(txt, a+len(s), a+len(s))
		f.anchor, f.caret = a+len(s), a+len(s)
	}
	if !handled {
		if chars := ebiten.AppendInputChars(nil); len(chars) > 0 {
			replace(string(chars))
		}
		ctrl := ebiten.IsKeyPressed(ebiten.KeyControl)
		f.syncSelection()
		if ctrl && inpututil.IsKeyJustPressed(ebiten.KeyA) {
			f.selectRange(0, len(f.field.Text()))
		}
		if ctrl && (inpututil.IsKeyJustPressed(ebiten.KeyC) || inpututil.IsKeyJustPressed(ebiten.KeyX)) {
			a, b := f.field.Selection()
			if a != b {
				if err := platform.CopyText(f.field.Text()[a:b]); err != nil {
					g.controller.Notice(err.Error(), true)
				} else if inpututil.IsKeyJustPressed(ebiten.KeyX) {
					replace("")
				}
			}
		}
		if ctrl && inpututil.IsKeyJustPressed(ebiten.KeyV) {
			replace(platform.ClipboardText())
		}
		repeat := func(key ebiten.Key) bool {
			d := inpututil.KeyPressDuration(key)
			return d == 1 || (d > 25 && (d-25)%3 == 0)
		}
		if repeat(ebiten.KeyBackspace) {
			a, b := f.field.Selection()
			if a == b && a > 0 {
				_, n := utf8.DecodeLastRuneInString(f.field.Text()[:a])
				f.field.SetSelection(a-n, b)
			}
			replace("")
		}
		if repeat(ebiten.KeyDelete) {
			a, b := f.field.Selection()
			if a == b && b < len(f.field.Text()) {
				_, n := utf8.DecodeRuneInString(f.field.Text()[b:])
				f.field.SetSelection(a, b+n)
			}
			replace("")
		}
		if repeat(ebiten.KeyArrowLeft) {
			g.moveEditCaret(f, -1, ctrl, ebiten.IsKeyPressed(ebiten.KeyShift))
		}
		if repeat(ebiten.KeyArrowRight) {
			g.moveEditCaret(f, 1, ctrl, ebiten.IsKeyPressed(ebiten.KeyShift))
		}
		if repeat(ebiten.KeyHome) || repeat(ebiten.KeyEnd) {
			pos := 0
			if repeat(ebiten.KeyEnd) {
				pos = len(f.field.Text())
			}
			if f.multi && !ctrl {
				for _, line := range g.editLines(f, f.field.Text()) {
					if f.caret >= line.start && f.caret <= line.end {
						pos = line.start
						if repeat(ebiten.KeyEnd) {
							pos = line.end
						}
						break
					}
				}
			}
			anchor := pos
			if ebiten.IsKeyPressed(ebiten.KeyShift) {
				anchor = f.anchor
			}
			f.selectRange(anchor, pos)
		}
		if f.multi && (repeat(ebiten.KeyArrowUp) || repeat(ebiten.KeyArrowDown)) {
			x, y := g.editPoint(f, f.field.Text(), f.caret)
			if repeat(ebiten.KeyArrowUp) {
				y -= 20
			} else {
				y += 20
			}
			area := f.textArea()
			pos := g.editIndexAt(f, area.x+x, area.y+y-f.offset)
			anchor := pos
			if ebiten.IsKeyPressed(ebiten.KeyShift) {
				anchor = f.anchor
			}
			f.selectRange(anchor, pos)
		}
		if inpututil.IsKeyJustPressed(ebiten.KeyEnter) && f.multi {
			replace("\n")
		}
	}
	if len(f.field.Text()) > f.maxBytes {
		f.field.SetTextAndSelection(before, min(a, len(before)), min(b, len(before)))
		g.controller.Notice("输入内容过长", true)
	}
	afterA, afterB := f.field.Selection()
	if before != f.field.TextForRendering() || a != afterA || b != afterB {
		g.dirty = true
		if g.focused == "nodeSearch" {
			g.scroll[1] = 0
		}
		f.syncSelection()
		g.scrollEditor(f)
	}
}
