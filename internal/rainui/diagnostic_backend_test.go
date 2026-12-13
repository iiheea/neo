package rainui

import (
	"context"
	"strings"
	"testing"
	"time"

	"rain/internal/kernel"
	"rain/internal/probe"
)

func TestDiagnosticResultsInvalidateOnSessionChangeAndIgnoreStaleDelivery(t *testing.T) {
	g := &Game{operations: map[string]*operationState{"diagnostics": {phase: "working"}}}
	g.view.Status = kernel.Status{Phase: kernel.Running, NodeID: "node", Since: time.Now()}
	ctx, cancel := context.WithCancel(context.Background())
	d := &diagnosticUI{cancel: cancel, generation: 1, active: true, events: make(chan diagnosticEvent, 4)}
	g.diagnostic = d
	d.session = g.diagnosticSession()
	g.diagnosticRows = []diagnosticRow{{name: "old"}}
	g.view.Status.Since = g.view.Status.Since.Add(time.Second)
	d.events <- diagnosticEvent{generation: 1, result: probe.DiagnosticResult{Index: 0, Label: "可达", Passed: true}}
	g.pollDiagnostics()
	if ctx.Err() == nil || d.active || len(g.diagnosticRows) != len(probe.DiagnosticTargets()) || g.diagnosticRows[0].name == "old" || g.diagnosticRows[0].status != "pending" || g.operation("diagnostics").busy() {
		t.Fatal("old session data survived")
	}
}

func TestDiagnosticStopPreservesOnlyCompletedEvidenceAndWaitsForCleanup(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	d := &diagnosticUI{cancel: cancel, generation: 1, active: true, events: make(chan diagnosticEvent, 4), runDone: make(chan struct{})}
	g := &Game{diagnostic: d, operations: map[string]*operationState{"diagnostics": {phase: "working"}}, diagnosticRows: []diagnosticRow{{name: "done", status: "ok", label: "可达"}, {name: "pending", status: "pending"}}}
	g.stopDiagnostics()
	if ctx.Err() == nil || g.diagnosticRows[0].label != "可达" || g.diagnosticRows[1].label != "已停止" || d.active || g.diagnosticScore != "—" {
		t.Fatal("stop lost evidence or failed cancellation")
	}
	g.startDiagnostics()
	if !strings.Contains(g.operation("diagnostics").message, "正在清理") {
		t.Fatal("second worker launched before cleanup")
	}
}

func TestProxySwitchUsesActualRunningNetworkAndSavedIdlePreference(t *testing.T) {
	g := &Game{}
	g.view.State.Settings.SystemProxy = true
	g.view.State.Settings.TUN = true
	if !g.proxyEnabled("系统代理") || !g.proxyEnabled("TUN 虚拟网卡") {
		t.Fatal("idle intent lost")
	}
	g.view.Status.Phase = kernel.Running
	if g.proxyEnabled("系统代理") || g.proxyEnabled("TUN 虚拟网卡") {
		t.Fatal("saved intent shown as actual running state")
	}
	g.view.Network.SystemProxy = true
	if !g.proxyEnabled("系统代理") || g.proxyEnabled("TUN 虚拟网卡") {
		t.Fatal("actual ingress state ignored")
	}
}
