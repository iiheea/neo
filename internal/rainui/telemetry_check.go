package rainui

import (
	"fmt"
	"github.com/hajimehoshi/ebiten/v2"
	"math"
	"rain/internal/client"
	"rain/internal/kernel"
	"strings"
	"time"
)

// Visual fixtures are created only by cmd/render's isolated self-check. These
// shapes are never substituted for data in a real client session.
func (v *visualCheck) telemetrySteps(g *Game) {
	now := time.Now()
	g.view.Status = kernel.Status{Phase: kernel.Running, Since: now.Add(-time.Minute), NodeID: g.view.State.SelectedID}
	traffic := kernel.Traffic{Known: true, RateKnown: true, Version: 1, At: now, Upload: 716288, Download: 9562388, PeakUp: 120000, PeakDown: 2400000, Up: 54800, Down: 1780000}
	for i := range 65 {
		up := float64((i*31+7)%120) * 1000
		dn := float64((i*31+7)%180) * 14000
		traffic.Points = append(traffic.Points, kernel.TrafficPoint{At: now.Add(time.Duration(i-64) * time.Second), Up: up, Down: dn, Gap: i == 0 || i == 23})
	}
	g.view.Telemetry.Traffic = traffic
	for i := range 50 {
		g.view.Logs = append(g.view.Logs, kernel.Log{ID: uint64(i + 1000), At: now, Text: "内核日志测试：" + strings.Repeat("long-text-without-whitespace-", 8)})
	}
	g.view.LogVersion = 100
	v.rememberTelemetryFixture(g.view)
	g.setPage(0)
	bottom := func(g *Game) { g.scroll[0] = max(0, g.totalHeight-g.content.h); g.dirty = true }
	v.steps = []checkStep{
		{.7, "telemetry-overview", nil},
		{1.1, "telemetry-overview-bottom", bottom},
		{1.6, "telemetry-logs", func(g *Game) { g.setPage(3) }},
		{2.1, "telemetry-logs-filter", func(g *Game) { g.setField("logSearch", "日志"); g.dirty = true }},
		{2.6, "telemetry-logs-pause", func(g *Game) { g.logsPaused = true; g.dirty = true }},
		{3.1, "telemetry-logs-new", func(g *Game) {
			g.view.Logs = append(g.view.Logs, kernel.Log{ID: 9000, At: time.Now(), Text: "new log"})
			g.view.LogVersion++
			g.dirty = true
		}},
		{3.6, "telemetry-logs-bottom", func(g *Game) { g.scroll[3] = max(0, g.totalHeight-g.content.h); g.dirty = true }},
		{4.1, "", func(g *Game) { ebiten.SetWindowSize(900, 600); g.setPage(0); g.scroll[0] = 0 }},
		{4.6, "telemetry-small-overview", nil},
		{5.1, "telemetry-small-overview-bottom", bottom},
		{5.6, "telemetry-small-logs", func(g *Game) { g.setPage(3) }},
		{7.1, "04-subscriptions-collapsed-a", func(g *Game) { g.setPage(2) }},
		{7.6, "05-subscriptions-collapsed-b", nil},
		{8.1, "", func(g *Game) { g.toggleSubscription("preview-a") }},
		{8.7, "06-subscriptions-expanded-a", nil},
		{9.2, "07-subscriptions-expanded-b", nil},
		{9.7, "", func(g *Game) {
			g.setPage(0)
			g.scroll[0] = 0
			g.view.Telemetry.Traffic.Stale = true
			g.view.Telemetry.Traffic.Version++
			g.dirty = true
		}},
		{10.2, "telemetry-stale", nil},
		{10.7, "telemetry-disconnected", func(g *Game) {
			g.view.Status = kernel.Status{}
			g.view.Telemetry.Traffic = kernel.Traffic{Version: 3}
			g.dirty = true
		}},
		{11.2, "", func(g *Game) { ebiten.SetWindowSize(1440, 1200); g.scroll[0] = 0; g.dirty = true }},
		{11.8, "telemetry-tall-overview", nil},
		{12.3, "telemetry-tall-overview-log-top", func(g *Game) { g.dashLogScroll = 0; g.dirty = true }},
		{12.8, "telemetry-tall-overview-log-bottom", func(g *Game) { g.dashLogScroll = max(0, g.dashLogHeight-g.dashLogViewport.h); g.dirty = true }},
		{13.3, "telemetry-log-baselines", func(g *Game) {
			ebiten.SetWindowSize(1280, 800)
			g.setField("logSearch", "")
			g.logsPaused = false
			g.view.Logs = []kernel.Log{
				{ID: 10000, At: now, Text: "开始连接（vless）；HTTPS 已就绪"},
				{ID: 10001, At: now, Text: "更新包已下载并校验（up-xray），暂缓安装：请先断开连接"},
				{ID: 10002, At: now, Text: strings.Repeat("网络请求已完成 HTTPS 204；长日志完整换行。", 9)},
				{ID: 10003, At: now, Text: "下载已暂停；继续下载后校验 SHA256，旧内核保持完整"},
			}
			g.view.LogVersion++
			g.scroll[3] = 0
			v.rememberTelemetryFixture(g.view)
			g.setPage(3)
		}},
		{14, "telemetry-log-baselines-narrow", func(g *Game) { ebiten.SetWindowSize(900, 600); g.scroll[3] = 0; g.dirty = true }},
		{14.7, "telemetry-maintenance-ready", func(g *Game) {
			g.setPage(4)
			g.settingsCategory = 2
			g.finishOperation("up-xray", "ready", "已下载；请先断开连接后安装")
			g.finishOperation("up-mihomo", "done", "已安装（隔离界面样例）")
		}},
		{15.4, "telemetry-add-button", func(g *Game) { g.setPage(2) }},
		{16, "telemetry-add-button-hover", func(g *Game) { g.hovered = "addSubscription" }},
		{16.6, "telemetry-add-button-press", func(g *Game) { g.pressed = "addSubscription" }},
		{17.3, "telemetry-logs-theme-clear", func(g *Game) {
			ebiten.SetWindowSize(1280, 800)
			g.setPage(3)
			g.appearance.Shade = 0
			g.appearance.CardBlur = 0
			g.dirty = true
		}},
		{18, "telemetry-logs-theme-dark", func(g *Game) { g.appearance.Shade = 1; g.dirty = true }},
		{18.7, "telemetry-logs-theme-blur", func(g *Game) {
			g.appearance.Shade = .35
			g.appearance.CardBlur = 1
			g.cardBackdropDirty = true
			g.dirty = true
		}},
		{19.4, "telemetry-logs-theme-focus", func(g *Game) { g.focused = "logSearch"; g.logsPaused = true; g.dirty = true }},
		{20.1, "telemetry-logs-theme-no-wallpaper", func(g *Game) { g.focused = ""; g.removeWallpaper(); g.dirty = true }},
		{20.8, "", func(g *Game) {
			ebiten.SetWindowSize(1280, 800)
			g.setPage(0)
			g.scroll[0] = 0
			g.view.Status.Phase = kernel.Running
			g.view.Status.Since = now.Add(-time.Minute)
			t := kernel.Traffic{Known: true, RateKnown: true, Version: 9001, At: now, Up: 1 << 40, Down: 1 << 40, PeakUp: 1 << 40, PeakDown: 1 << 40}
			for i := range 61 {
				value := 0.0
				if i == 14 || i == 35 || i == 60 {
					value = 1 << 40
				}
				t.Points = append(t.Points, kernel.TrafficPoint{At: now.Add(time.Duration(i-60) * time.Second), Up: value, Down: value, Gap: i == 0})
			}
			g.view.Telemetry.Traffic = t
			v.rememberTelemetryFixture(g.view)
			g.dirty = true
		}},
		{21.5, "telemetry-spike-wide", nil},
		{22.2, "telemetry-spike-small", func(g *Game) { ebiten.SetWindowSize(900, 600); g.dirty = true }},
		{22.9, "", func(g *Game) { v.finish(g) }},
	}
	v.stepReady = g.clock + v.steps[0].at
}

func (v *visualCheck) checkTelemetryCapture(g *Game, name string) {
	if strings.HasPrefix(name, "telemetry-spike-") {
		v.checkTrafficPaint(g, name)
		return
	}
	if g.page != 0 || !strings.HasPrefix(name, "telemetry-") {
		return
	}
	card, view := g.overview.layout.telemetry, g.dashLogViewport
	if !card.intersects(g.content) {
		return
	}
	if len(g.logCaches[0].ordered) < 50 {
		v.failures = append(v.failures, name+": 长日志测试数据丢失，不能以空画面通过检查")
	}
	v.telemetryEvidence = append(v.telemetryEvidence, map[string]any{
		"name": name, "window_width": g.w, "window_height": g.h,
		"card": geometryRect(card), "viewport": geometryRect(view),
		"rendered_log_count": len(g.logCaches[0].ordered),
		"content_height":     g.dashLogHeight, "scroll": g.dashLogScroll,
	})
	// Check the actual viewport passed to Draw, including both layers of
	// padding. Old code fails this in a tall window despite having a tall card.
	if gap := card.y + card.h - view.y - view.h; math.Abs(gap-25) > .01 {
		v.failures = append(v.failures, fmt.Sprintf("%s: 日志在卡片底部提前 %.1fpx 裁切", name, gap-25))
	}
	if g.dashLogScroll < 0 || g.dashLogScroll > max(0, g.dashLogHeight-view.h)+.01 {
		v.failures = append(v.failures, name+": 日志滚动范围越界")
	}
	if strings.HasSuffix(name, "log-bottom") {
		rows := g.logCaches[0].ordered
		if len(rows) > 0 {
			last := rows[len(rows)-1]
			lastLineBottom := g.dashLogHeight - last.height + float64(len(last.lines)-1)*17 + 16 - g.dashLogScroll
			if lastLineBottom > view.h+.01 {
				v.failures = append(v.failures, name+": 滚动到底后最后一行仍被裁切")
			}
		}
	}
}

// Read the actual GPU plot, including the round endpoint. This tests paint
// bounds independently of the layout calculations and uses no desktop input.
func (v *visualCheck) checkTrafficPaint(g *Game, name string) {
	for i, cache := range g.trafficPlots {
		if cache.image == nil {
			v.failures = append(v.failures, name+": missing rendered traffic plot")
			continue
		}
		w, h := cache.image.Bounds().Dx(), cache.image.Bounds().Dy()
		pixels := make([]byte, 4*w*h)
		cache.image.ReadPixels(pixels)
		topClear := true
		for x := range w {
			if pixels[x*4+3] != 0 {
				topClear = false
			}
		}
		box := g.overview.layout.speed[i]
		t := g.view.Telemetry.Traffic
		peak := t.PeakUp
		if i == 1 {
			peak = t.PeakDown
		}
		pn, pu := splitBytes(peak)
		extra := float64(len(g.wrap("峰值 "+pn+" "+pu+"/s", 11, box.w-112))-1) * 14
		r := trafficPlotRect(box, extra)
		points := sparkPoints(t.Points, i, r.w, r.h)
		last := points[len(points)-1]
		x := int((last.x + trafficPaintMargin) * g.scale)
		markerComplete := true
		for _, dy := range []float64{-2, 0, 2} {
			y := int((last.y + trafficPaintMargin + dy) * g.scale)
			if x < 0 || x >= w || y < 0 || y >= h || pixels[(y*w+x)*4+3] == 0 {
				markerComplete = false
			}
		}
		cardContainsMarker := r.y+last.y-4 >= box.y && r.y+last.y+4 <= box.y+box.h && r.x+last.x+4 <= box.x+box.w
		passed := topClear && markerComplete && cardContainsMarker
		v.telemetryEvidence = append(v.telemetryEvidence, map[string]any{"name": name, "curve": i, "scale": g.scale, "plot": geometryRect(r), "top_paint_margin_clear": topClear, "round_endpoint_complete": markerComplete, "card_contains_endpoint": cardContainsMarker, "passed": passed})
		if !passed {
			v.failures = append(v.failures, fmt.Sprintf("%s curve%d: paint boundary failed top=%v marker=%v card=%v", name, i, topClear, markerComplete, cardContainsMarker))
		}
	}
}

// Only --telemetry uses these isolated values. Ordinary memory publications
// still flow through the controller and must not erase the test's long logs.
func (v *visualCheck) rememberTelemetryFixture(view client.View) {
	v.telemetryFixture = &client.View{Status: view.Status, Logs: view.Logs, LogVersion: view.LogVersion, Telemetry: view.Telemetry}
}

func (v *visualCheck) applyTelemetryFixture(next *client.View) {
	if fixture := v.telemetryFixture; fixture != nil {
		next.Status, next.Logs, next.LogVersion, next.Telemetry = fixture.Status, fixture.Logs, fixture.LogVersion, fixture.Telemetry
	}
}
