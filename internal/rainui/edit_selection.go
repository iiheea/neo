package rainui

import (
	"github.com/hajimehoshi/ebiten/v2"
	"strings"
	"unicode"
	"unicode/utf8"
)

type editLine struct {
	start, end int
	text       string
}

func (f *editField) textArea() rect {
	r := f.bounds
	if !f.multi {
		return rect{r.x + 11 + f.leading, r.y + (r.h-20)/2, r.w - 22 - f.leading, 20}
	}
	return r.inset(11)
}
func (f *editField) selectRange(anchor, caret int) {
	n := len(f.field.Text())
	anchor, caret = max(0, min(n, anchor)), max(0, min(n, caret))
	f.field.SetSelection(min(anchor, caret), max(anchor, caret))
	f.anchor, f.caret = anchor, caret
}
func (f *editField) syncSelection() {
	a, b := f.field.Selection()
	if min(f.anchor, f.caret) != a || max(f.anchor, f.caret) != b {
		f.anchor, f.caret = a, b
	}
}
func (g *Game) editLines(f *editField, s string) []editLine {
	if !f.multi {
		return []editLine{{0, len(s), s}}
	}
	lines := []editLine{}
	offset := 0
	for _, paragraph := range strings.Split(s, "\n") {
		for _, line := range g.wrap(paragraph, f.size, max(1, f.textArea().w)) {
			lines = append(lines, editLine{offset, offset + len(line), line})
			offset += len(line)
		}
		offset++ // Explicit newline belongs to the preceding line, never lost on wrap.
	}
	return lines
}
func (g *Game) editPoint(f *editField, s string, pos int) (float64, float64) {
	lines := g.editLines(f, s)
	pos = clampByteIndex(s, pos)
	for i, line := range lines {
		if pos < line.end || (pos == line.end && (i == len(lines)-1 || lines[i+1].start > pos)) || i == len(lines)-1 {
			end := max(line.start, min(pos, line.end))
			return g.width(s[line.start:end], f.size), float64(i) * 20
		}
	}
	return 0, 0
}
func clampByteIndex(s string, i int) int {
	i = max(0, min(len(s), i))
	for i > 0 && i < len(s) && !utf8.RuneStart(s[i]) {
		i--
	}
	return i
}
func (g *Game) editIndexAt(f *editField, x, y float64) int {
	area := f.textArea()
	s := f.field.Text()
	lines := g.editLines(f, s)
	x -= area.x
	y -= area.y
	if f.multi {
		y += f.offset
	} else {
		x += f.offset
	}
	i := 0
	if f.multi {
		i = max(0, min(len(lines)-1, int(y/20)))
	}
	line := lines[i]
	prev := 0.0
	for at, r := range line.text {
		end := at + utf8.RuneLen(r)
		next := g.width(line.text[:end], f.size)
		if x < (prev+next)/2 {
			return line.start + at
		}
		prev = next
	}
	return line.end
}
func (g *Game) scrollEditor(f *editField) {
	area := f.textArea()
	s := f.field.TextForRendering()
	pos := f.caret
	if n := f.field.UncommittedTextLengthInBytes(); n > 0 {
		a, _ := f.field.Selection()
		pos = a + n
	}
	x, y := g.editPoint(f, s, pos)
	if !f.multi {
		if x-f.offset > area.w-2 {
			f.offset = x - area.w + 2
		}
		if x < f.offset {
			f.offset = x
		}
		f.offset = clamp(f.offset, 0, max(0, g.width(s, f.size)-area.w+2))
		return
	}
	if y-f.offset < 0 {
		f.offset = y
	}
	if y+20-f.offset > area.h {
		f.offset = y + 20 - area.h
	}
	f.offset = clamp(f.offset, 0, max(0, float64(len(g.editLines(f, s)))*20-area.h))
}
func (g *Game) dragEditor(f *editField) {
	pos := g.editIndexAt(f, g.mouseX, g.mouseY)
	if pos != f.caret {
		f.selectRange(f.anchor, pos)
		g.scrollEditor(f)
		g.dirty = true
	}
}
func (g *Game) moveEditCaret(f *editField, direction int, word, extend bool) {
	a, b := f.field.Selection()
	s := f.field.Text()
	pos := f.caret
	if !extend && a != b {
		if direction < 0 {
			pos = a
		} else {
			pos = b
		}
	} else {
		if direction < 0 && pos > 0 {
			_, n := utf8.DecodeLastRuneInString(s[:pos])
			pos -= n
		}
		if direction > 0 && pos < len(s) {
			_, n := utf8.DecodeRuneInString(s[pos:])
			pos += n
		}
		if word {
			for pos > 0 && pos < len(s) {
				prev, _ := utf8.DecodeLastRuneInString(s[:pos])
				next, n := utf8.DecodeRuneInString(s[pos:])
				if unicode.IsSpace(prev) != unicode.IsSpace(next) || unicode.IsPunct(prev) || unicode.IsPunct(next) {
					break
				}
				if direction < 0 {
					_, n = utf8.DecodeLastRuneInString(s[:pos])
					pos -= n
				} else {
					pos += n
				}
			}
		}
	}
	anchor := pos
	if extend {
		anchor = f.anchor
	}
	f.selectRange(anchor, pos)
}
func (g *Game) drawEditSelection(dst *ebiten.Image, f *editField, area rect) {
	a, b := f.field.Selection()
	s := f.field.TextForRendering()
	composition := f.field.UncommittedTextLengthInBytes()
	if composition > 0 {
		b = a
		if ca, cb, ok := f.field.CompositionSelection(); ok {
			a, b = a+ca, a+cb
		}
	}
	a, b = clampByteIndex(s, a), clampByteIndex(s, b)
	for i, line := range g.editLines(f, s) {
		y := area.y + float64(i)*20
		x := area.x
		if f.multi {
			y -= f.offset
		} else {
			x -= f.offset
		}
		if y+20 <= area.y || y >= area.y+area.h {
			continue
		}
		lo, hi := max(a, line.start), min(b, line.end)
		if hi > lo {
			start := g.width(s[line.start:lo], f.size)
			w := g.width(s[line.start:hi], f.size) - start
			g.panel(dst, rect{x + start, y, w, 20}, 0, alpha(accent, .36), 0)
		}
		if composition > 0 {
			start, _ := f.field.Selection()
			lo, hi = max(start, line.start), min(start+composition, line.end)
			if hi > lo {
				g.line(dst, x+g.width(s[line.start:lo], f.size), y+18, x+g.width(s[line.start:hi], f.size), y+18, 1, text2)
			}
		}
	}
}
