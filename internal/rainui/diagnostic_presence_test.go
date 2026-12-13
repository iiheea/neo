package rainui

import (
	"context"
	"strings"
	"testing"
	"time"

	"rain/internal/kernel"
	"rain/internal/probe"
)

func assertOfflineDiagnosticCatalog(t *testing.T, g *Game) {
	t.Helper()
	targets := probe.DiagnosticTargets()
	if len(g.diagnosticRows) != len(targets) || len(targets) < 10 {
		t.Fatalf("offline catalog has %d services; want all %d canonical services", len(g.diagnosticRows), len(targets))
	}
	for i, row := range g.diagnosticRows {
		if row.name != targets[i].Name || row.label != "未连接" || row.status != "disconnected" || row.ms != 0 {
			t.Fatalf("offline service %d lost its name or retained connection evidence: %+v", i, row)
		}
	}
	if strings.Contains(g.diagnosticScore, "%") {
		t.Fatal("offline catalog retains a success percentage")
	}
}

func TestDiagnosticOfflineCatalogExistsWithoutProbeWork(t *testing.T) {
	g := &Game{}
	g.pollDiagnostics()
	assertOfflineDiagnosticCatalog(t, g)
	if g.diagnostic != nil {
		t.Fatal("offline presentation created probe state or an event channel")
	}
	first := &g.diagnosticRows[0]
	g.dirty = false
	if allocations := testing.AllocsPerRun(500, func() { g.pollDiagnostics() }); allocations != 0 || g.dirty || first != &g.diagnosticRows[0] {
		t.Fatal("unchanged offline polling allocates, redraws, or replaces the catalog", allocations)
	}
}

func TestDiagnosticDisconnectKeepsCatalogAndRejectsLateEvidence(t *testing.T) {
	g := runningDiagnosticFixture()
	d := g.diagnostic
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d.cancel = cancel
	oldGeneration := d.generation
	g.diagnosticRows[0].status, g.diagnosticRows[0].label, g.diagnosticRows[0].ms = "ok", "可达", 125
	g.diagnosticScore = "100%"
	g.view.Status.Phase = kernel.Idle
	d.events <- diagnosticEvent{generation: oldGeneration, result: probe.DiagnosticResult{Index: 0, Passed: true}}
	g.pollDiagnostics()
	assertOfflineDiagnosticCatalog(t, g)
	if ctx.Err() == nil || d.active || d.autoPending {
		t.Fatal("disconnect failed to cancel and disarm probing")
	}
	g.dirty = false
	d.events <- diagnosticEvent{generation: oldGeneration, result: probe.DiagnosticResult{Index: 0, Passed: true}}
	g.pollDiagnostics()
	assertOfflineDiagnosticCatalog(t, g)
	if g.dirty {
		t.Fatal("late disconnected evidence requested a redraw")
	}
}

func TestServiceSummaryOfflineCatalogIsVisibleAndCached(t *testing.T) {
	f, err := loadFonts()
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	g := &Game{fonts: f, scale: 1}
	g.pollDiagnostics()
	for _, scale := range []float64{1, 1.25, 1.5, 2} {
		g.scale = scale
		for _, width := range []float64{202, 245, 430} {
			card := rect{17, 23, width, 144}
			view := serviceSummaryViewport(card)
			layouts, height := g.serviceSummaryLayout(rect{w: view.w - serviceScrollGutter})
			if len(layouts) != len(probe.DiagnosticTargets()) {
				t.Fatalf("offline summary hides its services at scale %.2f, width %.0f", scale, width)
			}
			for _, l := range layouts {
				if l.value != "未连接" || l.box.x+l.box.w > view.w-serviceScrollGutter+.01 || l.valueX < l.box.x+8.99 || l.valueX+g.weightedWidth(l.value, 12.5, 650, false) > l.box.x+l.box.w-8.99 {
					t.Fatal("offline label is stale or does not fit its chip", l)
				}
			}
			g.serviceViewport, g.serviceHeight, g.serviceScroll = view, height, 0
			seen := make([]bool, len(layouts))
			for range 20 {
				first, end, dy := serviceSummaryVisibleRange(layouts, view.h, g.serviceScroll)
				if first == end {
					t.Fatal("offline card has no complete visible service row")
				}
				for i := first; i < end; i++ {
					b := layouts[i].box
					if b.y+dy < -.01 || b.y+b.h+dy > view.h+.01 {
						t.Fatal("offline card clips a service row")
					}
					seen[i] = true
				}
				if !g.scrollServiceSummary(-.25) {
					break
				}
			}
			for i, visible := range seen {
				if !visible {
					t.Fatalf("offline service %d cannot be scrolled into view", i)
				}
			}
			if g.scrollServiceSummary(-1) {
				t.Fatal("offline bottom overscroll moved the list")
			}
		}
	}
	area := rect{w: 185}
	first, _ := g.serviceSummaryLayout(area)
	builds := g.serviceLayout.builds
	if allocations := testing.AllocsPerRun(500, func() { g.serviceSummaryLayout(area) }); allocations != 0 || builds != g.serviceLayout.builds {
		t.Fatal("unchanged offline summary allocates or rebuilds", allocations)
	}
	second, _ := g.serviceSummaryLayout(area)
	if &first[0] != &second[0] {
		t.Fatal("offline summary does not reuse its layout")
	}
}

func TestServiceSummaryReconnectReplacesOfflineLabels(t *testing.T) {
	f, err := loadFonts()
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	g := &Game{fonts: f, scale: 1}
	g.pollDiagnostics()
	area := rect{w: 185}
	offline, _ := g.serviceSummaryLayout(area)
	if len(offline) == 0 || offline[0].value != "未连接" {
		t.Fatal("initial offline services are hidden")
	}
	g.view.Status = kernel.Status{Phase: kernel.Running, NodeID: "test", Since: time.Unix(1000, 0)}
	g.pollDiagnostics()
	online, _ := g.serviceSummaryLayout(area)
	if len(online) != len(offline) || online[0].value != "未检测" {
		t.Fatal("connection did not replace offline labels")
	}
	g.diagnosticRows[0].status, g.diagnosticRows[0].ms = "ok", 123
	complete, _ := g.serviceSummaryLayout(area)
	if complete[0].value != "123 ms" {
		t.Fatal("current result was not displayed")
	}
	g.view.Status.Phase = kernel.Idle
	g.pollDiagnostics()
	reset, _ := g.serviceSummaryLayout(area)
	if len(reset) != len(offline) || reset[0].value != "未连接" {
		t.Fatal("disconnect retained a cached latency or hid the catalog")
	}
}
