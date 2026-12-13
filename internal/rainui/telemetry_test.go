package rainui

import (
	"rain/internal/client"
	"rain/internal/kernel"
	"rain/internal/model"
	"strings"
	"testing"
	"time"
)

func TestTelemetryDoesNotInvalidateUnrelatedPages(t *testing.T) {
	a := client.View{}
	b := a
	b.Telemetry.Traffic.Version = 1
	for _, page := range []int{1, 2, 3, 4} {
		if viewChangedOnPage(a, b, page) {
			t.Fatalf("traffic invalidated page %d", page)
		}
	}
	if !viewChangedOnPage(a, b, 0) {
		t.Fatal("missed traffic sample")
	}
	b = a
	b.LogVersion = 1
	for _, page := range []int{0, 3} {
		if !viewChangedOnPage(a, b, page) {
			t.Fatalf("missed new log on %d", page)
		}
	}
	for _, page := range []int{1, 2, 4} {
		if viewChangedOnPage(a, b, page) {
			t.Fatalf("log invalidated page %d", page)
		}
	}

}
func TestLogLayoutReusesUnchangedRowsAndRetainsAnchor(t *testing.T) {
	f, err := loadFonts()
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	g := &Game{fonts: f, scale: 1}
	g.view.Logs = []kernel.Log{{ID: 1, Text: "first"}, {ID: 2, Text: strings.Repeat("long-data-", 18)}}
	g.view.LogVersion = 1
	var cache logListCache
	scroll := 20.0
	a, _ := g.logRows(&cache, 200, 11, &scroll)
	b, _ := g.logRows(&cache, 200, 11, &scroll)
	if &a[0] != &b[0] || scroll != 20 {
		t.Fatal("unchanged list rebuilt or scroll moved")
	}
	g.view.Logs = append(g.view.Logs, kernel.Log{ID: 3, Text: "new"})
	g.view.LogVersion++
	c, _ := g.logRows(&cache, 200, 11, &scroll)
	if &a[0].lines[0] != &c[0].lines[0] || scroll != 20 {
		t.Fatal("old row reshaped or scroll anchor lost")
	}
}
func TestLogAppendFollowsBottomAndPauseRetainsPosition(t *testing.T) {
	f, err := loadFonts()
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	g := &Game{fonts: f, scale: 1}
	g.view.LogVersion = 1
	for i := range 20 {
		g.view.Logs = append(g.view.Logs, kernel.Log{ID: uint64(i + 1), Text: "source log"})
	}
	cache := logListCache{viewport: 120}
	scroll := 0.0
	_, total := g.logRows(&cache, 300, 11, &scroll)
	if scroll != total-120 {
		t.Fatal("initial log view did not follow bottom")
	}
	g.view.Logs = append(g.view.Logs, kernel.Log{ID: 21, Text: "appended"})
	g.view.LogVersion++
	_, total = g.logRows(&cache, 300, 11, &scroll)
	if scroll != total-120 {
		t.Fatal("new entry did not stay at bottom")
	}
	g.logsPaused = true
	before := scroll
	g.view.Logs = append(g.view.Logs, kernel.Log{ID: 22, Text: "while paused"})
	g.view.LogVersion++
	g.logRows(&cache, 300, 11, &scroll)
	if scroll != before {
		t.Fatal("paused log jumped")
	}
	g.view.Logs = g.view.Logs[1:]
	g.view.LogVersion++
	g.logRows(&cache, 300, 11, &scroll)
	if scroll != before-32 {
		t.Fatal("trimmed first log displaced the visible record")
	}
}
func TestSparkMonotoneAndGaps(t *testing.T) {
	at := time.Now()
	points := []kernel.TrafficPoint{{At: at, Up: 0, Gap: true}, {At: at.Add(time.Second), Up: 100}, {At: at.Add(2 * time.Second), Up: 50}, {At: at.Add(30 * time.Second), Up: 0, Gap: true}}
	for _, index := range []int{0, 1} {
		rows := sparkPoints(points, index, 400, 80)
		if len(rows) != 4 || !rows[3].gap || rows[1].slope != 0 {
			t.Fatal("lost gaps or overshoot prevention")
		}
		for _, p := range rows {
			if p.y < 0 || p.y > 80 {
				t.Fatal("plot outside bounds")
			}
		}
	}
}

func TestLogScrollAnchorSurvivesEarlierRowRemoval(t *testing.T) {
	before := []logLayout{{id: 3, height: 44}, {id: 2, height: 70}, {id: 1, height: 44}}
	metrics := func(r logLayout) (uint64, float64) { return r.id, r.height }
	anchor := readAnchor(before, 60, false, metrics)
	if got := restoreAnchor(before[1:], 60, false, anchor, metrics); got != 16 {
		t.Fatalf("trimmed log shifted visible record: %v", got)
	}
}

func TestLogLongMessagesRemainCompleteAcrossResize(t *testing.T) {
	f, err := loadFonts()
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	message := `壁纸读取失败：open C:\Users\guest\AppData\Roaming\Rain\wallpapers\wallpaper-1234567890abcdef.jpg: The system cannot find the path specified.`
	for _, scale := range []float64{1, 1.25, 1.5, 2} {
		g := &Game{fonts: f, scale: scale}
		g.view.Logs = []kernel.Log{{ID: 1, Text: message}, {ID: 2, Text: "详细信息第一行\n第二行（完整）\n最后一行"}}
		g.view.LogVersion = 1
		cache := logListCache{viewport: 500}
		scroll := 0.0
		for _, width := range []float64{650, 180, 400} {
			rows, total := g.logRows(&cache, width, 11, &scroll)
			if strings.Join(rows[0].lines, "") != message {
				t.Fatal("long path lost content")
			}
			if strings.Join(rows[1].lines, "") != strings.ReplaceAll(g.view.Logs[1].Text, "\n", "") {
				t.Fatal("explicit line breaks lost content")
			}
			for _, row := range rows {
				for _, line := range row.lines {
					if g.width(line, 11) > width+.01 {
						t.Fatalf("scale %v: line extends beyond log column: %q", scale, line)
					}
				}
				if row.height < float64(len(row.lines))*17+12 {
					t.Fatal("row height clips wrapped lines")
				}
			}
			// An unchanged poll must reuse the same ordered rows, not rewrap
			// hundreds of characters whenever the connection orb advances.
			again, sameTotal := g.logRows(&cache, width, 11, &scroll)
			if &again[0] != &rows[0] || sameTotal != total {
				t.Fatal("unchanged log layout rebuilt")
			}
		}
	}
}

func TestTelemetryFixtureSurvivesUnrelatedPublication(t *testing.T) {
	v := &visualCheck{}
	v.rememberTelemetryFixture(client.View{Status: kernel.Status{Phase: kernel.Running}, Logs: []kernel.Log{{ID: 1000, Text: "long test log"}}, LogVersion: 100})
	next := client.View{State: model.Default(), PresentationRevision: 42}
	v.applyTelemetryFixture(&next)
	if next.Status.Phase != kernel.Running || len(next.Logs) != 1 || next.LogVersion != 100 {
		t.Fatal("controller publication erased the telemetry scenario")
	}
	if next.PresentationRevision != 42 || next.State.Settings.HTTPPort != model.Default().Settings.HTTPPort {
		t.Fatal("fixture replaced unrelated controller fields")
	}
}
