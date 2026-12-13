package rainui

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestEditorKeepsUTF8SelectionAndCaretVisible(t *testing.T) {
	fonts, err := loadFonts()
	if err != nil {
		t.Fatal(err)
	}
	defer fonts.close()
	g := &Game{fonts: fonts, scale: 1, fields: map[string]*editField{}}
	g.setField("input", "Rain · 东京")
	f := g.field("input")
	f.size = 13.333333
	f.bounds = rect{20, 30, 80, 39}
	end := len(f.field.Text())
	g.moveEditCaret(f, -1, false, true)
	a, b := f.field.Selection()
	if f.field.Text()[a:b] != "京" || f.caret != end-len("京") {
		t.Fatal("shift left must select a whole Chinese character", a, b, f.caret)
	}
	g.moveEditCaret(f, -1, false, false)
	a, b = f.field.Selection()
	if a != b || a != end-len("京") {
		t.Fatal("left must collapse selection without skipping a character")
	}
	f.selectRange(0, end)
	g.moveEditCaret(f, 1, false, false)
	if f.caret != end {
		t.Fatal("right must collapse selection to its end")
	}
	g.scrollEditor(f)
	x, _ := g.editPoint(f, f.field.Text(), f.caret)
	if x-f.offset > f.textArea().w+.01 || f.offset <= 0 {
		t.Fatal("end caret not visible", x, f.offset)
	}
	f.selectRange(0, 0)
	g.scrollEditor(f)
	if f.offset != 0 {
		t.Fatal("home caret left offscreen")
	}
	for i := range end + 1 {
		pos := clampByteIndex(f.field.Text(), i)
		if !utf8.ValidString(f.field.Text()[:pos]) {
			t.Fatal("invalid UTF8 boundary", i, pos)
		}
	}
}

func TestMultilineEditorRetainsNewlinesAndMapsMouseToBytes(t *testing.T) {
	fonts, err := loadFonts()
	if err != nil {
		t.Fatal(err)
	}
	defer fonts.close()
	g := &Game{fonts: fonts, scale: 1, fields: map[string]*editField{}}
	value := "第一行完整保留\n\n" + strings.Repeat("long-node-东京-", 15) + "\n尾部"
	g.setField("input", value)
	f := g.field("input")
	f.size = 13.333333
	f.bounds = rect{20, 30, 150, 92}
	f.multi = true
	lines := g.editLines(f, value)
	prev := 0
	for _, line := range lines {
		if line.start < prev || value[line.start:line.end] != line.text {
			t.Fatal("wrapped line lost source bytes", line)
		}
		if line.start > prev && value[prev:line.start] != "\n" {
			t.Fatal("non-newline content omitted")
		}
		prev = line.end
	}
	if prev != len(value) {
		t.Fatal("tail was lost")
	}
	f.selectRange(len(value), len(value))
	g.scrollEditor(f)
	_, y := g.editPoint(f, value, len(value))
	if y-f.offset < 0 || y+20-f.offset > f.textArea().h+.01 {
		t.Fatal("last line not visible")
	}
	for i, line := range lines {
		f.offset = 0
		area := f.textArea()
		index := g.editIndexAt(f, area.x, area.y+float64(i)*20+1)
		if index != line.start {
			t.Fatal("mouse mapped to another visual line", i, index, line.start)
		}
	}
}
