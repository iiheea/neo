package rainui

import (
	"reflect"
	"strings"
	"testing"
)

func TestServiceSummarySourceCenteringAndLongResultBounds(t *testing.T) {
	f, err := loadFonts()
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	g := runningDiagnosticFixture()
	g.fonts = f
	g.diagnosticRows[0].name = "Google"
	g.diagnosticRows[0].label = "未连接"
	g.diagnosticRows[0].status = "pending"
	g.diagnosticRows[1].label = "HTTP 503 暂不可用"
	g.diagnosticRows[1].status = "restricted"
	for _, scale := range []float64{1, 1.25, 1.5, 2} {
		g.scale = scale
		for _, width := range []float64{172, 215, 260, 400} {
			layouts, _ := g.serviceSummaryLayout(rect{w: width})
			for _, l := range layouts {
				if strings.ReplaceAll(strings.Join(l.values, ""), " ", "") != strings.ReplaceAll(l.value, " ", "") {
					t.Fatal("result lost during wrapping")
				}
				if l.nameY < l.box.y+6.99 || l.nameY+float64(len(l.name))*18 > l.box.y+l.box.h-6.99 || l.valueY+float64(len(l.values))*18 > l.box.y+l.box.h-6.99 {
					t.Fatal("text line escaped its chip", l)
				}
				for _, line := range l.values {
					if l.valueX+g.weightedWidth(line, 12.5, 650, false) > l.box.x+l.box.w-8.99 {
						t.Fatal("long result overflowed", l)
					}
				}
				if len(l.name) == 1 && len(l.values) == 1 && l.nameY == l.valueY {
					if l.box.x+21+g.weightedWidth(l.name[0], 13, 600, false)+6 > l.valueX+.01 {
						t.Fatal("name and result overlap")
					}
					if (l.nameY-l.box.y)*2+18 != l.box.h {
						t.Fatal("single-line content does not follow source flex centering")
					}
				}
			}
		}
	}
}

func TestServiceSummaryReusesLayoutUntilVisibleDataChanges(t *testing.T) {
	f, err := loadFonts()
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	g := runningDiagnosticFixture()
	g.fonts, g.scale = f, 1
	area := rect{w: 185}
	first, h := g.serviceSummaryLayout(area)
	builds := g.serviceLayout.builds
	if n := testing.AllocsPerRun(500, func() { g.serviceSummaryLayout(area) }); n != 0 {
		t.Fatalf("unchanged summary allocates %.1f objects", n)
	}
	g.diagnosticRows[0].detail = "new diagnostic evidence, same visible summary"
	second, h2 := g.serviceSummaryLayout(area)
	if h != h2 || &first[0] != &second[0] || g.serviceLayout.builds != builds {
		t.Fatal("unchanged visible data rebuilt its layout")
	}
	for _, change := range []func(){
		func() { g.diagnosticRows[0].status = "ok"; g.diagnosticRows[0].ms = 123 },
		func() { g.diagnosticRows[0].ms = 321 },
		func() { g.diagnosticRows[1].label = "等待就绪" },
		func() { area.w -= 10 },
		func() { g.scale = 1.25 },
	} {
		change()
		actual, ah := g.serviceSummaryLayout(area)
		want, wh := g.buildServiceSummaryLayout(area)
		builds++
		if g.serviceLayout.builds != builds || ah != wh || !reflect.DeepEqual(actual, want) {
			t.Fatal("changed summary stayed stale or differed from uncached rendering")
		}
	}
}

func TestServiceSummaryScrollStaysInsideOriginalCard(t *testing.T) {
	f, err := loadFonts()
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	g := runningDiagnosticFixture()
	g.fonts = f
	for _, scale := range []float64{1, 1.25, 1.5, 2} {
		g.scale = scale
		for _, width := range []float64{202, 245, 430} {
			card := rect{17, 23, width, 144}
			view := serviceSummaryViewport(card)
			layouts, height := g.serviceSummaryLayout(rect{w: view.w - serviceScrollGutter})
			g.serviceViewport, g.serviceHeight, g.serviceScroll = view, height, 0
			if view.y+view.h > card.y+card.h-14.99 || len(layouts) != 12 {
				t.Fatal("wrong viewport or lost targets")
			}
			if g.scrollServiceSummary(1) {
				t.Fatal("top overscroll moved content")
			}
			if !g.scrollServiceSummary(-1000) {
				t.Fatal("last targets are not reachable")
			}
			for range 200 {
				if g.scrollServiceSummary(-1) {
					t.Fatal("bottom overscroll moved content")
				}
			}
			last := layouts[len(layouts)-1].box
			_, end, dy := serviceSummaryVisibleRange(layouts, view.h, g.serviceScroll)
			if end != len(layouts) || last.y+dy < -.01 || last.y+last.h+dy > view.h+.01 {
				t.Fatal("last row clipped at bottom")
			}
			thumb, ok := scrollThumb(view, height, g.serviceScroll)
			if !ok || layouts[0].box.x+layouts[0].box.w+view.x > thumb.x-3 {
				t.Fatal("scrollbar has no gutter")
			}
			if !g.scrollServiceSummary(1) {
				t.Fatal("reverse scroll did not respond")
			}
			g.scrollServiceSummary(1000)
			if g.serviceScroll != 0 {
				t.Fatal("top is not reachable")
			}
			seen := make([]bool, len(layouts))
			for range 20 {
				first, end, dy := serviceSummaryVisibleRange(layouts, view.h, g.serviceScroll)
				if first == end {
					t.Fatal("no complete row fits the viewport")
				}
				for i := first; i < end; i++ {
					b := layouts[i].box
					if b.y+dy < -0.01 || b.y+b.h+dy > view.h+.01 {
						t.Fatal("a half row was exposed")
					}
					seen[i] = true
				}
				if !g.scrollServiceSummary(-.25) {
					break
				}
			}
			for i, visible := range seen {
				if !visible {
					t.Fatalf("service %d was skipped by scrolling", i)
				}
			}
		}
	}
}

func BenchmarkServiceSummaryLayout(b *testing.B) {
	f, err := loadFonts()
	if err != nil {
		b.Fatal(err)
	}
	defer f.close()
	g := runningDiagnosticFixture()
	g.fonts, g.scale = f, 1
	area := rect{w: 185}
	g.serviceSummaryLayout(area)
	b.Run("uncached", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			g.buildServiceSummaryLayout(area)
		}
	})
	b.Run("cached", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			g.serviceSummaryLayout(area)
		}
	})
}
