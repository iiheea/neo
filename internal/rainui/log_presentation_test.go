package rainui

import (
	"math"
	"rain/internal/kernel"
	"strings"
	"testing"
	"time"
)

func TestLogMessageLayoutKeepsTextInsideTheRow(t *testing.T) {
	f, err := loadFonts()
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	g := &Game{fonts: f, scale: 1}
	for _, width := range []float64{180, 280, 360, 700} {
		offset, textWidth := g.logMessageLayout(width)
		if offset <= 0 || textWidth <= 0 || offset+textWidth > width+.01 {
			t.Fatalf("width %.0f: log text escapes row: offset %.1f width %.1f", width, offset, textWidth)
		}
	}
}

func TestLogColumnsUseFirstLineBaselineAndNaturalGapAtEachDPI(t *testing.T) {
	f, err := loadFonts()
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	for _, scale := range []float64{1, 1.25, 1.5, 2} {
		g := &Game{fonts: f, scale: scale}
		offset, _ := g.logMessageLayout(360)
		stamp := g.weightedWidth("00:00:00", logTimestampSize, 600, true)
		if gap := offset - stamp; gap < 10 || gap >= 11 {
			t.Fatalf("DPI %g: timestamp gap=%g", scale, gap)
		}
		baseline := g.logFirstBaseline(20, 12)
		metrics := f.face(12 * scale).Metrics()
		if baseline-metrics.HAscent/scale < 26-1 || baseline+metrics.HDescent/scale > 44+1 {
			t.Fatalf("DPI %g: first line escapes its 18px line box: %g", scale, baseline)
		}
		// Moving down by one line must not accumulate rounding drift. A record's
		// height never participates in placing its timestamp.
		if math.Abs(g.logFirstBaseline(38, 12)-baseline-18) > .001 {
			t.Fatal("log baseline spacing changed")
		}
	}
}

func TestMaintenanceLogsRenderTheOriginalMessageAndWrapWithoutClipping(t *testing.T) {
	f, err := loadFonts()
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()

	raw := "维护操作失败（up-mihomo）：无法连接官方更新服务器，请检查网络后重试"
	g := &Game{fonts: f, scale: 1, page: 3, fields: make(map[string]*editField)}
	g.view.Logs = []kernel.Log{{ID: 5, At: time.Now(), Text: raw}}
	g.view.LogVersion = 1
	var cache logListCache
	for _, width := range []float64{280, 700} {
		scroll := 0.0
		rows, _ := g.logRows(&cache, width, 12, &scroll)
		if len(rows) != 1 {
			t.Fatalf("width %.0f: got %d log rows", width, len(rows))
		}
		row := rows[0]
		if row.text != raw || strings.Join(row.lines, "") != raw {
			t.Fatalf("width %.0f: displayed message changed or was clipped: %q", width, strings.Join(row.lines, ""))
		}
		_, textWidth := g.logMessageLayout(width)
		for _, line := range row.lines {
			if g.width(line, 12) > textWidth+.01 {
				t.Fatalf("width %.0f: log line exceeds available width: %q", width, line)
			}
		}
		if width == 280 && (len(row.lines) < 2 || row.height <= 32) {
			t.Fatalf("narrow row should grow to show the complete message: %+v", row)
		}
	}
}
