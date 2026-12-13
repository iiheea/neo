package rainui

import (
	"fmt"
	"github.com/hajimehoshi/ebiten/v2"
	"rain/internal/model"
	"strings"
	"time"
)

func (v *visualCheck) shellFixtures(g *Game) {
	s := g.view.State
	now := time.Now()
	counter := func(n int64) *int64 { return &n }
	s.Subscriptions = append([]model.Subscription(nil), s.Subscriptions...)
	s.Subscriptions[1].Name = "Rain · Seattle · " + strings.Repeat("用于确认来源分组完整换行long-source-", 3)
	s.Subscriptions[0].Quota = model.SubscriptionQuota{Upload: counter(0), Download: counter(33772535808), Total: counter(107374182400), Expire: counter(1893456000)}
	s.SubscriptionRecords = []model.SubscriptionRecord{
		{ID: "fixture-failure", SubscriptionID: "preview-b", Name: "Rain · Seattle 更新失败的长名称用于确认所有文字都保留", Start: now.Add(-time.Hour), End: now.Add(-time.Hour + time.Second), Trigger: "手动更新", Result: "失败", HTTP: 503, ElapsedMS: 1034, Host: "example.invalid", Error: "订阅服务器暂时不可用，旧节点保留。" + strings.Repeat("长错误信息和没有空格的server-response-verification-failure-", 6), ParseError: "—"},
		{ID: "fixture-success", SubscriptionID: "preview-a", Name: "Rain · Tokyo", Start: now.Add(-2 * time.Hour), End: now.Add(-2*time.Hour + 900*time.Millisecond), Trigger: "定时更新", Result: "成功", HTTP: 200, NodeCount: 4, ElapsedMS: 900, Host: "example.invalid"},
	}
	for i := range 30 {
		s.DailyUsage = append(s.DailyUsage, model.DailyUsage{Date: now.AddDate(0, 0, i-29).Format("2006-01-02"), Upload: uint64(i) * 31415926, Download: uint64((i*7+13)%19) * 567891234})
	}
	if err := g.controller.PreviewState(s); err != nil {
		v.failures = append(v.failures, err.Error())
	}
	g.controller.Poll()
	g.view = g.controller.View()
	g.dirty = true
}

func (v *visualCheck) shellSteps(g *Game) {
	v.shellFixtures(g)
	g.setPage(2)
	v.steps = []checkStep{
		{.7, "04-subscriptions-collapsed-a", nil},
		{1.1, "05-subscriptions-collapsed-b", nil},
		{1.3, "", func(g *Game) { g.toggleSubscription("preview-a") }},
		{2, "06-subscriptions-expanded-a", nil},
		{2.5, "07-subscriptions-expanded-b", nil},
		{2.8, "", func(g *Game) { g.records["fixture-failure"].toggle(); g.dirty = true }},
		{3.4, "shell-history-expanded", nil},
		{3.7, "", func(g *Game) { g.recordScroll = max(0, g.recordHeight-g.recordViewport.h); g.dirty = true }},
		{4, "shell-history-bottom", nil},
		{4.2, "", func(g *Game) { g.records["fixture-failure"].toggle(); g.dirty = true }},
		{4.35, "", func(g *Game) { g.records["fixture-failure"].toggle(); g.dirty = true }},
		{4.9, "shell-history-reversed", nil},
		{5.2, "shell-node-inspector", func(g *Game) { g.setPage(1) }},
		{5.8, "shell-node-switch-mid", func(g *Game) {
			g.controller.Select(g.view.State.Nodes[4].ID)
			g.controller.Poll()
			g.view = g.controller.View()
			g.dirty = true
		}},
		{5.9, "shell-node-switch", nil},
		{6.1, "shell-node-actions", func(g *Game) { g.detailScroll = max(0, g.detailHeight-g.detailViewport.h); g.dirty = true }},
		{6.5, "", func(g *Game) { ebiten.SetWindowSize(900, 600); g.nodeInspectorOpen = true; g.dirty = true }},
		{7.1, "shell-small-inspector", nil},
		{7.15, "shell-small-inspector-bottom", func(g *Game) { g.detailScroll = max(0, g.detailHeight-g.detailViewport.h); g.dirty = true }},
		{7.2, "shell-empty-filter-inspector", func(g *Game) { g.setField("nodeSearch", "no-such-node"); g.dirty = true }},
		{7.3, "", func(g *Game) { g.setField("nodeSearch", ""); g.dirty = true }},
		{7.5, "", func(g *Game) { g.nodeInspectorOpen = false; g.setPage(2); g.scroll[2] = 0; g.recordScroll = 0 }},
		{8.1, "shell-small-subscriptions", nil},
		{8.4, "", func(g *Game) { g.scroll[2] = max(0, g.totalHeight-g.content.h); g.dirty = true }},
		{9, "shell-small-history", nil},
		{9.3, "", func(g *Game) { g.recordScroll = max(0, g.recordHeight-g.recordViewport.h); g.dirty = true }},
		{9.9, "shell-small-history-bottom", nil},
		{10.2, "shell-interval-dialog", func(g *Game) { g.openModal("subscriptionInterval", ""); g.setField("interval", "720") }},
		{10.8, "", func(g *Game) { g.controller.CloseModal(); g.setPage(4) }},
		{11.2, "", func(g *Game) { g.setPage(2); g.scroll[2] = 0 }},
		{11.8, "shell-resumed", nil},
		{12.2, "", func(g *Game) { g.check.finish(g) }},
	}
	v.stepReady = g.clock + v.steps[0].at
}

func (v *visualCheck) checkShellCapture(g *Game, name string) {
	if strings.HasPrefix(name, "shell-history") {
		m := g.records["fixture-failure"]
		if m == nil || m.value != 1 {
			v.failures = append(v.failures, name+": record disclosure not settled")
		}
	}
	if name == "shell-history-bottom" || name == "shell-small-history-bottom" {
		if g.recordScroll < g.recordHeight-g.recordViewport.h-1 {
			v.failures = append(v.failures, name+": record bottom not reachable")
		}
	}
	if name == "shell-node-switch-mid" && (g.detailChanged <= 0 || g.detailChanged >= .19 || g.inspectorLayer == nil) {
		v.failures = append(v.failures, name+": inspector transition not captured")
	}
	if name == "shell-node-actions" || name == "shell-small-inspector-bottom" || name == "shell-empty-filter-inspector" {
		found := map[string]bool{}
		for _, h := range g.hits {
			found[h.id] = true
			if (h.id == "inspectorProbe" || h.id == "inspectorUse") && h.r.h < 33 {
				v.failures = append(v.failures, name+": node action only partially visible")
			}
			if h.r.w < 0 || h.r.h < 0 {
				v.failures = append(v.failures, fmt.Sprintf("%s: negative hit bounds", name))
			}
		}
		if !found["inspectorProbe"] || !found["inspectorUse"] {
			v.failures = append(v.failures, name+": node actions not reachable")
		}
	}
}
