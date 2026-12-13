package rainui

// Synthetic responses are confined to cmd/render --connectivity. They are
// labelled as layout fixtures in the evidence and never make network requests.
import (
	"fmt"
	"github.com/hajimehoshi/ebiten/v2"
	"rain/internal/client"
	"rain/internal/kernel"
	"rain/internal/probe"
	"strings"
	"time"
)

func (v *visualCheck) connectivitySteps(g *Game) {
	setSession := func(g *Game, running bool) {
		status := kernel.Status{}
		if running {
			status = kernel.Status{Phase: kernel.Running, NodeID: g.view.State.SelectedID, Since: time.Unix(1796900000, 0)}
		}
		g.view.Status = status
		g.view.Network.Busy = false
		v.usageStatus = &client.View{Status: status, Exit: g.view.Exit}
		g.pollDiagnostics()
		g.dirty = true
	}
	setSession(g, false)
	g.setPage(0)
	complete := func(g *Game) {
		d := g.diagnostic
		d.active = true
		d.completed = make([]bool, len(g.diagnosticRows))
		d.finished, d.passed = 0, 0
		for i, target := range probe.DiagnosticTargets() {
			label, detail, passed := probe.ClassifyDiagnostic(target.Requires204, 204)
			code := 204
			if i == 1 {
				code = 403
				label, detail, passed = probe.ClassifyDiagnostic(false, code)
			}
			if i == 2 {
				code = 0
				label, detail, passed = "失败", "隔离布局样例：请求超时", false
			}
			d.events <- diagnosticEvent{generation: d.generation, result: probe.DiagnosticResult{Index: i, Target: target, Code: code, Label: label, Detail: detail, Passed: passed, Elapsed: time.Duration(120+i*31) * time.Millisecond, Route: kernel.RouteEvidence{Path: "代理", Outbound: "proxy", Source: "隔离布局样例"}}}
		}
		d.events <- diagnosticEvent{generation: d.generation, finished: true}
		g.pollDiagnostics()
	}
	v.geometryWidth = 1280
	v.steps = []checkStep{
		{.6, "connectivity-disconnected", nil},
		{1.1, "connectivity-pending", func(g *Game) { setSession(g, true); g.appearance.Shade = 0; g.backgroundDirty = true }},
		{1.8, "connectivity-running", func(g *Game) {
			d := g.diagnostic
			d.active = true
			d.completed = make([]bool, len(g.diagnosticRows))
			g.operation("diagnostics").phase = "working"
			for i := range 3 {
				d.events <- diagnosticEvent{generation: d.generation, result: probe.DiagnosticResult{Index: i, Started: true}}
			}
			g.pollDiagnostics()
			g.openModal("diagnostics", "")
		}},
		{2.5, "connectivity-complete", func(g *Game) { complete(g); g.closeModal() }},
		{3, "connectivity-summary-bottom", func(g *Game) { g.scrollServiceSummary(-1000); g.dirty = true }},
		{3.4, "connectivity-summary-bottom-boundary", func(g *Game) {
			if g.scrollServiceSummary(-1) {
				v.failures = append(v.failures, "bottom overscroll changed the summary")
			}
		}},
		{3.8, "connectivity-summary-top", func(g *Game) { g.scrollServiceSummary(1000); g.dirty = true }},
		{4.2, "connectivity-narrow-drawer", func(g *Game) {
			v.geometryWidth = 900
			ebiten.SetWindowSize(900, 800)
			g.openModal("diagnostics", "")
			g.diagnosticRows[4].detail = strings.Repeat("隔离布局检查：较长的错误说明与证据完整换行。", 5)
			g.dirty = true
		}},
		{5, "connectivity-narrow-bottom", func(g *Game) { g.popupScroll = 100000; g.dirty = true }},
		{5.8, "connectivity-no-wallpaper", func(g *Game) {
			g.closeModal()
			g.scroll[0] = max(0, g.overview.layout.info[2].y-g.content.y-20)
			g.scrollServiceSummary(-1000)
			g.removeWallpaper()
			g.appearance.Shade = 0
			g.backgroundDirty = true
			g.dirty = true
		}},
		{6.6, "connectivity-disconnected-drawer", func(g *Game) { setSession(g, false); g.openModal("diagnostics", "") }},
		{7.3, "", func(g *Game) { v.finish(g) }},
	}
	v.stepReady = g.clock + v.steps[0].at
}

func (v *visualCheck) checkConnectivityCapture(g *Game, name string) {
	if !g.options.ConnectivityCheck {
		return
	}
	if v.connectivityLayouts == nil {
		v.connectivityLayouts = map[float64]dashboardLayout{}
	}
	d := g.overview.layout
	if old, ok := v.connectivityLayouts[g.w]; ok {
		for i := range d.info {
			if d.info[i].h != old.info[i].h {
				v.failures = append(v.failures, name+": connectivity changed outer information-card height")
			}
		}
		if d.telemetry.y-d.info[0].y != old.telemetry.y-old.info[0].y {
			v.failures = append(v.failures, name+": connectivity moved the log/group row")
		}
	} else {
		v.connectivityLayouts[g.w] = d
	}
	if name == "connectivity-narrow-bottom" {
		last := v.geometryRects["#diagnostic-last-row"]
		if len(last) != 1 || last[0].Y < 125 || last[0].Y+last[0].H > g.h-40+.01 {
			v.failures = append(v.failures, name+": last service was not completely visible")
		}
	}
	if g.diagnosticSession() == (diagnosticSessionKey{}) {
		if len(g.diagnosticRows) != len(probe.DiagnosticTargets()) {
			v.failures = append(v.failures, name+": disconnected service catalog was hidden")
		}
		for _, row := range g.diagnosticRows {
			if row.status != "disconnected" || row.label != "未连接" || row.ms != 0 {
				v.failures = append(v.failures, name+": disconnected service retained stale connection evidence")
			}
		}
		for _, h := range g.hits {
			if h.id == "diagnosticRun" {
				v.failures = append(v.failures, name+": disconnected run button remained")
			}
		}
	}
	if len(g.diagnosticRows) != len(probe.DiagnosticTargets()) {
		v.failures = append(v.failures, name+": missing canonical targets")
	}
	if len(v.geometryRects[".service-chip"]) == 0 || len(v.geometryRects["#dash-service-viewport"]) != 1 {
		v.failures = append(v.failures, name+": overview did not actually paint the persistent service catalog")
	}
	view := serviceSummaryViewport(d.info[2])
	layouts, height := g.serviceSummaryLayout(rect{w: view.w - serviceScrollGutter})
	if len(layouts) != len(probe.DiagnosticTargets()) || g.serviceScroll < 0 || g.serviceScroll > max(0, height-view.h)+.01 {
		v.failures = append(v.failures, fmt.Sprintf("%s: missing targets or invalid scroll", name))
	}
	if thumb, ok := scrollThumb(view, height, g.serviceScroll); ok {
		for _, l := range layouts {
			if l.box.x+l.box.w+view.x > thumb.x-3+.01 {
				v.failures = append(v.failures, name+": scrollbar overlaps service text/card")
			}
		}
	}
	if name == "connectivity-summary-bottom" || name == "connectivity-summary-bottom-boundary" {
		_, end, dy := serviceSummaryVisibleRange(layouts, view.h, g.serviceScroll)
		last := layouts[len(layouts)-1].box
		top := view.y + last.y + dy
		if end != len(layouts) || top < view.y-.01 || top+last.h > view.y+view.h+.01 {
			v.failures = append(v.failures, name+": last service row cannot be fully viewed")
		}
	}
	for _, b := range v.geometryRects[".service-chip"] {
		if b.Y < view.y-.01 || b.Y+b.H > view.y+view.h+.01 {
			v.failures = append(v.failures, name+": a partially clipped service row was displayed")
		}
	}
}
