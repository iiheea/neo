package rainui

import (
	"context"
	"rain/internal/kernel"
	"rain/internal/probe"
	"strings"
	"testing"
	"time"
)

func runningDiagnosticFixture() *Game {
	g := &Game{}
	g.view.Status = kernel.Status{Phase: kernel.Running, NodeID: "test", Since: time.Unix(1000, 0)}
	g.pollDiagnostics()
	g.diagnostic.active = true
	g.diagnostic.completed = make([]bool, len(g.diagnosticRows))
	g.operation("diagnostics").phase = "working"
	return g
}

func TestDiagnosticProgressDuplicateAndPercentageEligibility(t *testing.T) {
	for _, kind := range []string{"complete", "partial", "error", "stop"} {
		t.Run(kind, func(t *testing.T) {
			g := runningDiagnosticFixture()
			d := g.diagnostic
			count := len(g.diagnosticRows)
			if kind != "complete" {
				count = 2
			}
			d.events <- diagnosticEvent{generation: d.generation, result: probe.DiagnosticResult{Index: 0, Started: true}}
			g.pollDiagnostics()
			if g.diagnosticRows[0].status != "testing" || g.diagnosticScore != "—" {
				t.Fatal("start is presented as result")
			}
			for i := 0; i < count; i++ {
				result := probe.DiagnosticResult{Index: i, Label: "可达", Passed: true, Elapsed: 125 * time.Millisecond, Code: 204}
				if i%2 == 1 {
					result.Passed = false
					result.Label = "站点限制"
					result.Code = 403
				}
				event := diagnosticEvent{generation: d.generation, result: result}
				d.events <- event
				d.events <- event
			}
			g.pollDiagnostics()
			if d.finished != count || d.passed != (count+1)/2 || strings.Contains(g.diagnosticScore, "%") {
				t.Fatal("duplicated results counted or premature percentage", d.finished, d.passed, g.diagnosticScore)
			}
			if kind == "stop" {
				g.stopDiagnostics()
			} else {
				var err error
				if kind == "error" {
					err = context.DeadlineExceeded
				}
				d.events <- diagnosticEvent{generation: d.generation, finished: true, err: err}
				g.pollDiagnostics()
			}
			want := "—"
			if kind == "complete" {
				want = "50%"
			}
			if g.diagnosticScore != want || d.active {
				t.Fatal("incomplete round represented as complete", g.diagnosticScore)
			}
			g.dirty = false
			d.events <- diagnosticEvent{generation: d.generation, result: probe.DiagnosticResult{Index: 0, Label: "失败"}}
			g.pollDiagnostics()
			if g.dirty || g.diagnosticRows[0].status != "ok" {
				t.Fatal("late result changed completed evidence")
			}
		})
	}
}

func TestDiagnosticSessionChangesAndDisconnectClearEvidence(t *testing.T) {
	for _, kind := range []string{"disconnect", "busy", "node", "since", "route", "dns", "port", "tun", "bypass"} {
		t.Run(kind, func(t *testing.T) {
			g := runningDiagnosticFixture()
			d := g.diagnostic
			ctx, cancel := context.WithCancel(context.Background())
			d.cancel = cancel
			g.diagnosticRows[0].status = "ok"
			g.diagnosticScore = "100%"
			d.events <- diagnosticEvent{generation: d.generation, result: probe.DiagnosticResult{Index: 0, Passed: true}}
			switch kind {
			case "disconnect":
				g.view.Status.Phase = kernel.Idle
			case "busy":
				g.view.Network.Busy = true
			case "node":
				g.view.Status.NodeID = "next"
			case "since":
				g.view.Status.Since = g.view.Status.Since.Add(time.Second)
			case "route":
				g.view.State.Settings.RoutingMode = "direct"
			case "dns":
				g.view.State.Settings.DNS = "1.1.1.1"
			case "port":
				g.view.State.Settings.HTTPPort++
			case "tun":
				g.view.Network.TUN = true
			case "bypass":
				g.view.State.Settings.BypassChina = true
			}
			g.pollDiagnostics()
			if ctx.Err() == nil || d.active || strings.Contains(g.diagnosticScore, "%") {
				t.Fatal("stale session survived")
			}
			if kind == "disconnect" {
				assertOfflineDiagnosticCatalog(t, g)
			} else if len(g.diagnosticRows) != len(probe.DiagnosticTargets()) || g.diagnosticRows[0].status != "pending" {
				t.Fatal("new session not reset")
			}
		})
	}
}

func TestDiagnosticIdlePollingDoesNotAllocateOrRequestRedraw(t *testing.T) {
	g := runningDiagnosticFixture()
	g.diagnostic.active = false
	g.dirty = false
	allocs := testing.AllocsPerRun(200, func() { g.pollDiagnostics() })
	if allocs != 0 || g.dirty {
		t.Fatal("idle diagnostic loop allocates or redraws", allocs)
	}
}

func TestDiagnosticResultsSurviveNavigationAndBusyWaitsForReady(t *testing.T) {
	g := runningDiagnosticFixture()
	d := g.diagnostic
	d.active = false
	g.diagnosticRows[0].status, g.diagnosticRows[0].ms = "ok", 123
	g.diagnosticScore = "100%"
	g.setPage(2)
	g.setPage(0)
	g.pollDiagnostics()
	if g.diagnosticRows[0].status != "ok" || g.diagnosticRows[0].ms != 123 || g.diagnosticScore != "100%" {
		t.Fatal("navigation discarded completed evidence")
	}
	g.view.Network.Busy = true
	g.pollDiagnostics()
	if len(g.diagnosticRows) != len(probe.DiagnosticTargets()) || g.diagnosticRows[0].label != "等待就绪" || d.active || !d.autoPending {
		t.Fatal("busy connection did not retain all services in waiting state")
	}
	generation := d.generation
	d.events <- diagnosticEvent{generation: generation - 1, result: probe.DiagnosticResult{Index: 0, Passed: true}}
	g.pollDiagnostics()
	if g.diagnosticRows[0].status != "pending" {
		t.Fatal("late evidence entered waiting session")
	}
	g.view.Network.Busy = false
	g.pollDiagnostics()
	if g.diagnosticRows[0].label != "未检测" || !d.autoPending || d.active {
		t.Fatal("ready connection did not arm one automatic round")
	}
}

func TestServiceSummaryFitsNamesAndValuesAtSupportedWidths(t *testing.T) {
	f, err := loadFonts()
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	g := runningDiagnosticFixture()
	g.fonts = f
	for _, scale := range []float64{1, 1.25, 1.5, 2} {
		g.scale = scale
		for _, width := range []float64{172, 215, 260, 400} {
			g.diagnosticRows[0].status = "ok"
			g.diagnosticRows[0].ms = 10000
			g.diagnosticRows[1].label = "检测中"
			area := rect{17, 23, width, 0}
			layouts, h := g.serviceSummaryLayout(area)
			if len(layouts) != len(probe.DiagnosticTargets()) || len(layouts) < 10 {
				t.Fatal("summary must retain every mainstream service")
			}
			for _, l := range layouts {
				if l.box.x < area.x || l.box.x+l.box.w > area.x+area.w+.01 || l.box.y+l.box.h > area.y+h+.01 {
					t.Fatal("chip outside card", l)
				}
				if l.valueX < l.box.x+9 || l.valueX+g.weightedWidth(l.value, 12.5, 650, false) > l.box.x+l.box.w-8.99 || l.valueY+18 > l.box.y+l.box.h-6.99 {
					t.Fatal("value clipped", l)
				}
				for _, line := range l.name {
					if g.weightedWidth(line, 13, 600, false) > l.box.w-30+.01 {
						t.Fatal("name clipped", l)
					}
				}
			}
		}
	}
}
