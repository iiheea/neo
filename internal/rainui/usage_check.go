package rainui

// These states are isolated fixtures, never real traffic or a connection.
import (
	"github.com/hajimehoshi/ebiten/v2"
	"rain/internal/client"
	"rain/internal/kernel"
	"rain/internal/model"
	"rain/internal/probe"
	"strings"
	"time"
)

func (v *visualCheck) usageSteps(g *Game) {
	g.setPage(2)
	usage := func(g *Game, rows []model.DailyUsage) {
		g.view.State.DailyUsage = rows
		g.view.Telemetry.UsageVersion++
		g.dirty = true
	}
	status := func(g *Game, phase kernel.Phase, exit client.ExitView) {
		g.view.Status = kernel.Status{Phase: phase, Since: time.Now().Add(-time.Minute)}
		g.view.Exit = exit
		v.usageStatus = &client.View{Status: g.view.Status, Exit: exit}
		g.dirty = true
	}
	v.steps = []checkStep{
		{.4, "usage-absent", func(g *Game) { usage(g, nil) }},
		{.8, "usage-old-only", func(g *Game) {
			usage(g, []model.DailyUsage{{Date: time.Now().AddDate(0, 0, -60).Format("2006-01-02"), Download: 200}})
		}},
		{1.2, "usage-zero", func(g *Game) { usage(g, []model.DailyUsage{{Date: time.Now().Format("2006-01-02")}}) }},
		{1.4, "usage-small-real-traffic", func(g *Game) {
			usage(g, []model.DailyUsage{{Date: time.Now().Format("2006-01-02"), Download: 8 << 20}})
		}},
		{1.6, "usage-partial", func(g *Game) {
			usage(g, []model.DailyUsage{{Date: time.Now().Format("2006-01-02"), Download: 2 << 30}, {Date: time.Now().AddDate(0, 0, -6).Format("2006-01-02"), Upload: 1 << 30}})
		}},
		{2, "wallpaper-open-mid", func(g *Game) { g.wallpaperOpen = true; g.dirty = true }},
		{2.6, "card-blur-0", nil},
		{2.9, "card-blur-50", func(g *Game) { g.appearance.CardBlur = .5; g.dirty = true }},
		{3.4, "card-blur-100", func(g *Game) { g.appearance.CardBlur = 1; g.dirty = true }},
		{3.9, "wallpaper-close-mid", func(g *Game) { g.wallpaperOpen = false; g.dirty = true }},
		{4.3, "", func(g *Game) {
			g.appearance.CardBlur = 0
			g.backgroundDirty = true
			g.setPage(0)
			status(g, kernel.Idle, client.ExitView{})
		}},
		{4.8, "hero-idle", nil},
		{5.2, "hero-connecting", func(g *Game) { status(g, kernel.Starting, client.ExitView{}) }},
		{5.8, "hero-verifying", func(g *Game) { status(g, kernel.Running, client.ExitView{Checking: true}) }},
		{6.4, "hero-connected", func(g *Game) {
			status(g, kernel.Running, client.ExitView{Exit: probe.Exit{IP: "203.0.113.123", Country: "US"}})
		}},
		{6.9, "hero-refreshing", func(g *Game) {
			status(g, kernel.Running, client.ExitView{Exit: probe.Exit{IP: "203.0.113.123", Country: "US"}, Checking: true, Previous: true})
		}},
		{7.4, "hero-refresh-failed", func(g *Game) {
			status(g, kernel.Running, client.ExitView{Exit: probe.Exit{IP: "203.0.113.123", Country: "US"}, Failed: true, Previous: true})
		}},
		{7.9, "hero-disconnecting", func(g *Game) { status(g, kernel.Stopping, client.ExitView{}) }},
		{8.4, "hero-long-ip", func(g *Game) {
			status(g, kernel.Running, client.ExitView{Exit: probe.Exit{IP: "2001:0db8:1234:5678:90ab:cdef:1234:5678", Country: "JP"}})
		}},
		{9.0, "hero-long-error", func(g *Game) {
			status(g, kernel.Idle, client.ExitView{})
			g.view.Status.Error = strings.Repeat("连接失败，原配置保留，请检查节点。", 6)
			v.usageStatus.Status.Error = g.view.Status.Error
		}},
		{9.6, "hero-small-long-error", func(g *Game) {
			// The real memory worker can publish between these two captures and
			// refresh View from the isolated controller. Reapply this synthetic
			// failure at the narrow capture instead of inheriting stale fixtures.
			status(g, kernel.Idle, client.ExitView{})
			g.view.Status.Error = strings.Repeat("连接失败，原配置保留，请检查节点。", 6)
			v.usageStatus.Status.Error = g.view.Status.Error
			ebiten.SetWindowSize(900, 600)
			g.dirty = true
		}},
		{10.2, "wallpaper-small", func(g *Game) { g.wallpaperOpen = true; g.dirty = true }},
		{10.8, "", func(g *Game) {
			g.wallpaperOpen = false
			g.view.Status = kernel.Status{}
			g.view.Exit = client.ExitView{}
			v.usageStatus = nil
			g.setPage(2)
			g.scroll[2] = 0
		}},
		{11.2, "04-subscriptions-collapsed-a", nil},
		{11.6, "05-subscriptions-collapsed-b", nil},
		{12, "", func(g *Game) { g.toggleSubscription("preview-a") }},
		{12.8, "06-subscriptions-expanded-a", nil},
		{13.2, "07-subscriptions-expanded-b", nil},
		{13.6, "usage-small-actions", func(g *Game) { g.scroll[2] = max(0, g.totalHeight-g.content.h); g.dirty = true }},
		{14.2, "usage-full-range", func(g *Game) {
			rows := []model.DailyUsage{}
			for i, value := range []uint64{24 << 20, 10 << 30, 20 << 30, 30 << 30, 40 << 30, 50 << 30, 60 << 30, 80 << 30} {
				rows = append(rows, model.DailyUsage{Date: time.Now().AddDate(0, 0, i-7).Format("2006-01-02"), Download: value})
			}
			usage(g, rows)
			g.scroll[2] = 0
		}},
		{14.8, "", func(g *Game) {
			v.feedbackFixture = map[string]client.SubscriptionResult{"preview-a": {Generation: 1, Message: "更新失败，原节点已保留", Failed: true, Until: time.Now().Add(4 * time.Second)}}
			g.view.SubscriptionResults = v.feedbackFixture
			g.scene("preview-a").to(0)
			g.scroll[2] = 70
			g.dirty = true
		}},
		{15.4, "feedback-closed", nil},
		{15.6, "", func(g *Game) { g.toggleSubscription("preview-a") }},
		{15.8, "feedback-expanding", nil},
		{16.4, "feedback-expanded", nil},
		{19.4, "feedback-expired", nil},
		{19.8, "", func(g *Game) { v.finish(g) }},
	}
	v.stepReady = g.clock + v.steps[0].at
}
func (v *visualCheck) checkUsageCapture(g *Game, name string) {
	if name == "usage-full-range" {
		v.checkUsageHeatRamp(g)
	}
	usageHits := 0
	for _, h := range g.hits {
		if strings.HasPrefix(h.id, "usageDay") {
			usageHits++
		}
	}
	if (name == "usage-absent" || name == "usage-old-only") && (g.usageWindow().known || usageHits != 0) {
		v.failures = append(v.failures, name+": nonexistent values rendered")
	}
	if name == "usage-zero" && (!g.usageWindow().known || usageHits != 1 || g.usageWindow().month != 0 || usageChartHeight(0, 0, 100) != 0) {
		v.failures = append(v.failures, name+": zero value rendered as a bar")
	}
	if name == "usage-small-real-traffic" && (!g.usageWindow().known || usageHits != 1 || !strings.Contains(g.usageSummary(), "8 MB") || !strings.Contains(g.usageChartTitle(), "60 GB / 天")) {
		v.failures = append(v.failures, name+": small measured traffic missing or incorrectly labelled")
	}
	if name == "usage-partial" && usageHits != 2 {
		v.failures = append(v.failures, name+": missing dates fabricated")
	}
	if name == "wallpaper-open-mid" || name == "wallpaper-close-mid" {
		if g.wallpaperAnim.value <= 0 || g.wallpaperAnim.value >= 1 {
			v.failures = append(v.failures, name+": intermediate frame missing")
		}
	}
	if strings.HasPrefix(name, "card-blur-") {
		v.checkCardBlur(g, name)
	}
	if name == "card-blur-100" && (g.appearance.CardBlur != 1 || g.cardBackdrop == nil) {
		v.failures = append(v.failures, name+": blur not applied")
	}
	if name == "wallpaper-small" {
		found := false
		for _, h := range g.hits {
			if h.id == "slider2" {
				found = true
				if h.r.y+h.r.h > g.h {
					v.failures = append(v.failures, "blur slider clipped")
				}
			}
		}
		if !found {
			v.failures = append(v.failures, "missing blur slider")
		}
	}
	if name == "hero-long-error" || name == "hero-small-long-error" {
		status, detail := g.heroStatusText()
		withError := g.connectionCopyLayout(g.heroBounds.w)
		savedError := g.view.Status.Error
		g.view.Status.Error = ""
		withoutError := g.connectionCopyLayout(g.heroBounds.w)
		g.view.Status.Error = savedError
		// The original disconnected status always says 已暂停. Failure text is
		// kept in logs, never inserted into the connection layout.
		if status != "未连接" || detail != "已暂停" || withError.ipHeight != withoutError.ipHeight || withError.metaHeight != withoutError.metaHeight {
			v.failures = append(v.failures, name+": verbose error expanded hero")
		}
	}
	if name == "hero-refreshing" {
		ip, detail := g.heroStatusText()
		if ip != "203.0.113.123" || detail != "刷新中 · 上次实测" {
			v.failures = append(v.failures, "current session IP discarded")
		}
	}
}
