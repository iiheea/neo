package rainui

import (
	"math"
	"rain/internal/client"
	"rain/internal/kernel"
	"rain/internal/model"
	"rain/internal/probe"
	"strings"
	"testing"
	"time"

	"github.com/hajimehoshi/ebiten/v2/text/v2"
)

func TestWrappingKeepsOrdinaryWordsBeforeEmergencyBreaking(t *testing.T) {
	measure := func(s string) float64 { return float64(len([]rune(s))) }
	for _, sample := range []struct {
		s     string
		width float64
		first string
	}{
		{"abc defgh", 6, "abc "}, {"long-source-thing", 11, "long-"},
		{"abcdefghijk", 5, "abcde"}, {"中文longword", 7, "中文"},
	} {
		lines := wrapText(sample.s, sample.width, measure)
		if lines[0] != sample.first || strings.Join(lines, "") != sample.s {
			t.Fatalf("%q: %q", sample.s, lines)
		}
	}
}

func TestWrappedNamesFitTheirPaintedSemiboldFace(t *testing.T) {
	f, err := loadFonts()
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	for _, scale := range []float64{1, 1.25, 1.5, 2} {
		g := &Game{fonts: f, scale: scale}
		for _, name := range []string{"东京-这是一个完整保留的长节点名称-very-long-subscription-name", "WWWWMMMMiiiillll-客户端名称及详情"} {
			for _, width := range []float64{78, 152, 204} {
				lines := g.wrapStrong(name, 17, width)
				if strings.Join(lines, "") != name {
					t.Fatal("wrapping lost part of the name")
				}
				for _, line := range lines {
					actual := text.Advance(line, f.bold(17*scale)) / scale
					if actual > width+.01 {
						t.Fatalf("scale %.2f: line %q painted width %.2f exceeds %.2f", scale, line, actual, width)
					}
				}
			}
		}
		// Real exit addresses use the bold monospace face; subscription and
		// node labels use their own source weights. Keep all of their text.
		for _, sample := range []struct {
			value  string
			size   float64
			weight int
			mono   bool
		}{
			{"2001:db8:1234:5678:9abc:def0:1234:5678", 26, 700, true},
			{"203.0.113.123", 26, 700, true},
			{"东京-这是一个完整保留的长节点名称-WWWMMMM", 12.5, 620, false},
			{"订阅名称-WWWMMMM-完整保留", 14, 660, false},
			{"节点详情-WWWMMMM-完整长名称", 15, 700, false},
		} {
			for _, width := range []float64{78, 152, 204} {
				lines := g.wrapWeighted(sample.value, sample.size, width, sample.weight, sample.mono)
				if strings.Join(lines, "") != sample.value {
					t.Fatal("weighted wrapping lost text")
				}
				for _, line := range lines {
					actual := text.Advance(line, f.weight(sample.size*scale, sample.weight, sample.mono)) / scale
					if actual > width+.01 {
						t.Fatalf("scale %.2f: %q painted width %.2f exceeds %.2f", scale, line, actual, width)
					}
				}
			}
		}
	}
}

func TestScrollThumbCanRepresentFirstAndLastRows(t *testing.T) {
	view := rect{20, 50, 300, 180}
	for _, height := range []float64{181, 600, 8000} {
		first, visible := scrollThumb(view, height, 0)
		last, _ := scrollThumb(view, height, height-view.h)
		if !visible || math.Abs(first.y-view.y) > .01 || math.Abs(last.y+last.h-view.y-view.h) > .01 {
			t.Fatal("scrollbar does not reach both ends")
		}
		if first.w <= 0 || first.h <= 0 || first.h > view.h || first.x+first.w > view.x+view.w {
			t.Fatal("scrollbar escapes its viewport")
		}
	}
	if _, visible := scrollThumb(view, 90, 0); visible {
		t.Fatal("short lists should not show a scrollbar")
	}
}

func TestConnectionCopyFitsItsActualColumns(t *testing.T) {
	f, err := loadFonts()
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	for _, scale := range []float64{1, 1.25, 1.5, 2} {
		for _, width := range []float64{432, 464, 502, 626, 960} {
			g := &Game{fonts: f, scale: scale}
			g.view.State.Nodes = []model.Node{{ID: "long", Name: "东京-这是需要完整保留的节点-WWWMMMM-很长的名称", Protocol: "vless"}}
			g.view.State.SelectedID = "long"
			g.view.Status = kernel.Status{Phase: kernel.Running, Since: time.Now().Add(-400 * time.Hour)}
			g.view.Exit = client.ExitView{Exit: probe.Exit{IP: "2001:db8:1234:5678:abcd:ef01:2345:6789", Country: "New Zealand / 新西兰"}, Previous: true, Checking: true}
			l := g.connectionCopyLayout(width)
			if l.statusWidth != l.blockWidth || l.mainWidth < l.statusWidth+cssFloor(clamp(g.w*.016, 4, 16))+58-.01 {
				t.Fatal("IP does not fit the available block beside the flag")
			}
			for _, line := range l.statusLines {
				if g.heroStatusWidth(line, l.statusSize) > l.statusWidth+.01 {
					t.Fatalf("IP overflow: %q", line)
				}
			}
			for _, line := range l.detailLines {
				if g.weightedWidth(line, 10.5, 600, false)+18 > l.blockWidth+.01 {
					t.Fatalf("status chip overflow: %q", line)
				}
			}
			for i, lines := range l.values {
				for _, line := range lines {
					if g.weightedWidth(line, 12, 620, i == 1) > l.widths[i]+.01 {
						t.Fatalf("column %d overflow: %q", i, line)
					}
				}
			}
			if strings.Join(l.values[0], "") != g.view.State.Nodes[0].Name {
				t.Fatal("node name discarded")
			}
			if l.widths[0]+l.widths[1]+l.widths[2]+46 > l.mainWidth+.01 {
				t.Fatal("metadata columns exceed footer")
			}
		}
	}
}
func TestLongSettingValuesStayInsideNaturalRows(t *testing.T) {
	f, err := loadFonts()
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	for _, scale := range []float64{1, 1.25, 1.5, 2} {
		g := &Game{fonts: f, scale: scale}
		for _, width := range []float64{294, 402, 626} {
			for _, kind := range []string{"text", "select", "sw"} {
				item := settingItem{Type: kind, Title: strings.Repeat("完整名称", 5), Desc: strings.Repeat("需要自然换行的说明和IP2001:db8::1", 4), Value: strings.Repeat("长选项-WWWMMMM", 20)}
				l := g.settingLayout(item, rect{10, 20, width, 800}, 40)
				if l.control.x < l.box.x+14 || l.control.x+l.control.w > l.box.x+l.box.w-14 || l.control.y+l.control.h > l.box.y+l.box.h-12 {
					t.Fatalf("%s control escapes row: %+v", kind, l)
				}
				if kind == "text" {
					for _, line := range l.valueLines {
						if text.Advance(line, f.tabular(12.5*scale, 600))/scale > l.control.w-16+.01 {
							t.Fatal("long value escapes")
						}
					}
				}
				if kind == "select" {
					lines := g.wrapWeighted(item.Value.(string), 13, l.control.w-38, 600, false)
					if float64(len(lines))*18+8 > l.control.h+.01 {
						t.Fatal("choice vertically escapes")
					}
				}
			}
		}
	}
}
func TestLargeSubscriptionUsageKeepsUnitAndMetadataInsideCard(t *testing.T) {
	f, err := loadFonts()
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	upload, download, total, expiry := int64(1<<62), int64(1<<61), int64(1<<63-1), int64(4102444800)
	s := model.Subscription{ID: "a", Quota: model.SubscriptionQuota{Upload: &upload, Download: &download, Total: &total, Expire: &expiry}}
	for _, scale := range []float64{1, 1.25, 1.5, 2} {
		g := &Game{fonts: f, scale: scale}
		g.view.Revision = 1
		for _, width := range []float64{280, 300, 326} {
			b := g.subscriptionSummary(s, width)
			if g.strongWidth(b.amount, b.size)*1.045+g.width("GB", 14)+5 > width-42+.01 {
				t.Fatal("usage amount or unit escapes")
			}
			for _, line := range append(b.total, b.metadata...) {
				if g.width(line, 11) > width-42+.01 {
					t.Fatal("subscription metadata escapes")
				}
			}
		}
	}
}
