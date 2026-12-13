package rainui

import (
	"math"
	"os"
	"path/filepath"
	"rain/internal/kernel"
	"rain/internal/model"
	"strings"
	"testing"
	"time"
)

func TestUsageWindowDistinguishesMissingZeroAndExpired(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.Local)
	for _, records := range [][]model.DailyUsage{nil, {{Date: "2026-10-01", Download: 500}}, {{Date: "2026-12-04", Upload: 1}}, {{Date: "2026-11-31", Upload: 1}}} {
		if realUsageWindow(records, now).known {
			t.Fatal("fabricated known data")
		}
	}
	w := realUsageWindow([]model.DailyUsage{{Date: "2026-12-03"}, {Date: "2026-12-01", Upload: 2, Download: 3}, {Date: "2026-11-10", Download: 7}}, now)
	if !w.known || !w.present[29] || w.present[28] || w.days[29].Download != 0 || w.month != 12 || w.week != 5 || w.peak != 7 {
		t.Fatalf("incorrect presence/totals: %+v", w)
	}
}

func TestUsageChartPreservesSmallRealTrafficAndExactProportions(t *testing.T) {
	const gib = float64(1 << 30)
	for _, tc := range []struct {
		name       string
		value, max float64
		want       float64
	}{
		{name: "exact zero", value: 0, max: 0, want: 0},
		{name: "small real traffic", value: 8 << 20, max: 8 << 20, want: 76 * float64(8<<20) / usageChartMaximum},
		{name: "single measured byte", value: 1, max: 1, want: 76 / usageChartMaximum},
		{name: "actual byte ratio", value: .12 * gib, max: .49 * gib, want: 76 * .12 / 60},
		{name: "visible peak", value: gib, max: gib, want: 76.0 / 60},
		{name: "saturates within plot", value: 60 * gib, max: gib, want: 76},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := usageChartHeight(tc.value, tc.max, 76)
			if math.Abs(got-tc.want) > 1e-9 {
				t.Fatalf("height = %v, want %v", got, tc.want)
			}
		})
	}
	for _, tc := range []struct {
		value float64
		want  string
	}{
		{0, "0 B"}, {1, "1 B"}, {1024, "1 KB"}, {8 << 20, "8 MB"},
		{318651 + 24506051, "23.67 MB"}, {1.25 * gib, "1.25 GB"}, {1 << 40, "1 TB"},
	} {
		if got := formatUsage(tc.value); got != tc.want {
			t.Errorf("formatUsage(%g)=%q want %q", tc.value, got, tc.want)
		}
	}
	// Changing chart labels must not alter provider quota formatting.
	if got := formatGB(gib); got != "1 GB" {
		t.Fatalf("quota format changed: %q", got)
	}
}

func TestAppearanceCardBlurDefaultsClampsAndPersists(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "appearance.json")
	for _, tc := range []struct {
		json string
		want float64
	}{{`{"dim":0.4,"shade":0}`, 0}, {`{"cardBlur":-1}`, 0}, {`{"cardBlur":3}`, 1}, {`{"cardBlur":0.5}`, 0.5}} {
		if err := os.WriteFile(path, []byte(tc.json), 0600); err != nil {
			t.Fatal(err)
		}
		a, err := loadAppearance(dir)
		if err != nil || a.CardBlur != tc.want {
			t.Fatalf("blur decode %+v %v", a, err)
		}
		if err = saveAppearance(dir, a); err != nil {
			t.Fatal(err)
		}
		b, err := loadAppearance(dir)
		if err != nil || a != b {
			t.Fatal("blur did not survive reload")
		}
	}
}
func TestWallpaperTransitionReversesAndSettles(t *testing.T) {
	g := &Game{wallpaperOpen: true}
	for range 6 {
		g.stepWallpaper(1.0 / 60)
	}
	before := g.wallpaperAnim.value
	if before <= 0 || before >= 1 {
		t.Fatal("missing open intermediate")
	}
	g.wallpaperOpen = false
	g.stepWallpaper(1.0 / 600)
	if abs(g.wallpaperAnim.value-before) > .02 {
		t.Fatal("closing jumped")
	}
	for range 200 {
		g.stepWallpaper(1.0 / 60)
	}
	if g.wallpaperAnim.value != 0 {
		t.Fatal("close did not settle")
	}
}
func TestVisibleMotionKeepsRealEffectsAndStopsEmptyOffscreenPages(t *testing.T) {
	g := &Game{page: 2, pageElapsed: 1, content: rect{0, 0, 900, 600}}
	if g.hasVisibleAnimation() {
		t.Fatal("empty page animates")
	}
	g.subscriptionCards = []subscriptionPlacement{{box: rect{0, 700, 300, 220}}}
	if g.hasVisibleAnimation() {
		t.Fatal("offscreen card animates")
	}
	g.subscriptionCards[0].box.y = 300
	if !g.hasVisibleAnimation() {
		t.Fatal("visible metal paused")
	}
	g.page = 0
	g.orbRect = rect{100, 100, 74, 74}
	if !g.hasVisibleAnimation() {
		t.Fatal("visible orb paused")
	}
	g.orbRect.y = 800
	g.heroBounds = rect{0, 800, 500, 200}
	g.view.Status.Phase = kernel.Running
	if g.hasVisibleAnimation() {
		t.Fatal("hidden hero animates")
	}
}
func TestCalmExactEndpointsAvoidRepeatedIdleSearch(t *testing.T) {
	if calm(0) != 0 || calm(1) != 1 || calm(100) != 1 {
		t.Fatal("settled morph should be exact")
	}
}

func TestRainAndDisclosureKeepOriginalTiming(t *testing.T) {
	s := subScene{r: rect{0, 0, 326, 218}}
	s.to(1)
	for range 60 {
		s.advanceMotion(1.0/60, rect{0, 0, 900, 600})
	}
	if s.value != 1 || abs(s.rainTime-1) > 1e-9 {
		t.Fatal("ambient slowing affected disclosure or rain")
	}
}

func TestErrorsKeepShortInputHintsAndHideTechnicalParagraphs(t *testing.T) {
	if errorSummary("端口须为 1–65535") != "端口须为 1–65535" {
		t.Fatal("lost useful input hint")
	}
	for _, detail := range []string{strings.Repeat("long-error-", 200), "first line\nsecond line"} {
		g := &Game{modalUIError: detail}
		if g.modalError() != "操作失败，请查看日志" {
			t.Fatal("technical paragraph leaked into dialog")
		}
	}
}
