package rainui

import (
	"context"
	"fmt"
	"rain/internal/kernel"
	"rain/internal/probe"
	"sync"
	"time"
)

type diagnosticEvent struct {
	generation uint64
	result     probe.DiagnosticResult
	finished   bool
	err        error
}

// Comparable identity avoids allocating a formatted string on every UI tick.
type diagnosticSessionKey struct {
	node, route, dns  string
	since             time.Time
	httpPort          int
	bypass, tun, busy bool
}

type diagnosticUI struct {
	cancel           context.CancelFunc
	jobs             sync.WaitGroup
	events           chan diagnosticEvent
	generation       uint64
	session          diagnosticSessionKey
	active           bool
	autoPending      bool
	runDone          chan struct{}
	completed        []bool
	finished, passed int
}

func (g *Game) diagnosticSession() diagnosticSessionKey {
	if g.view.Status.Phase != kernel.Running {
		return diagnosticSessionKey{}
	}
	s := g.view.State.Settings
	return diagnosticSessionKey{node: g.view.Status.NodeID, since: g.view.Status.Since, route: s.Route(), dns: s.DNSServer(), httpPort: s.HTTPPort, bypass: s.BypassChina, tun: g.view.Network.TUN, busy: g.view.Network.Busy}
}

// The original Pending()/Empty() keeps the service catalog present before a
// connection exists. Presentation placeholders do not arm a probe or retain
// evidence from a previous connection.
func (g *Game) initialDiagnosticRows() []diagnosticRow {
	connected := g.diagnosticSession() != (diagnosticSessionKey{})
	targets := probe.DiagnosticTargets()
	rows := make([]diagnosticRow, len(targets))
	for i, t := range targets {
		rows[i] = diagnosticRow{name: t.Name, route: "未确认", detail: "等待检测", label: "未检测", response: "—", status: "pending"}
		if !connected {
			rows[i].route, rows[i].detail = "未连接", "连接后检测"
			rows[i].label, rows[i].status = "未连接", "disconnected"
		} else if g.view.Network.Busy {
			rows[i].label = "等待就绪"
			rows[i].detail = "正在调整网络，连接就绪后自动检测"
		}
	}
	return rows
}

func (g *Game) prepareDiagnosticRows() {
	g.diagnosticRows, g.diagnosticScore = g.initialDiagnosticRows(), "—"
}

func (g *Game) clearDiagnostics() {
	g.serviceScroll = 0
	if d := g.diagnostic; d != nil {
		if d.active && g.controller != nil {
			g.controller.LogDetail("服务连通性检测因连接会话改变取消")
		}
		if d.cancel != nil {
			d.cancel()
			d.cancel = nil
		}
		d.generation++
		d.session = g.diagnosticSession()
		d.active, d.finished, d.passed, d.completed = false, 0, 0, nil
	}
	g.prepareDiagnosticRows()
	if d := g.diagnostic; d != nil {
		d.autoPending = g.diagnosticSession() != (diagnosticSessionKey{})
	}
	if s := g.operations["diagnostics"]; s != nil {
		s.phase, s.message, s.previewDeadline = "idle", "", 0
	}
	g.dirty = true
}

func (g *Game) closeDiagnostics() {
	if d := g.diagnostic; d != nil {
		if d.active && g.controller != nil {
			g.controller.LogDetail("服务连通性检测因软件退出取消")
		}
		if d.cancel != nil {
			d.cancel()
		}
		d.jobs.Wait()
	}
}

func (g *Game) stopDiagnostics() {
	d := g.diagnostic
	if d == nil || !d.active {
		return
	}
	if d.cancel != nil {
		d.cancel()
		d.cancel = nil
	}
	d.generation++
	d.active = false
	if g.controller != nil {
		g.controller.LogDetail(fmt.Sprintf("服务连通性检测已取消 · %d / %d 已完成", d.finished, len(g.diagnosticRows)))
	}
	g.diagnosticScore = "—"
	for i := range g.diagnosticRows {
		row := &g.diagnosticRows[i]
		if row.status == "pending" || row.status == "testing" {
			row.label, row.detail, row.status = "已停止", "用户已停止本轮检测", "cancelled"
		}
	}
	g.finishOperation("diagnostics", "done", "检测已停止")
}

func (g *Game) startDiagnostics() {
	if d := g.diagnostic; d != nil && d.runDone != nil {
		select {
		case <-d.runDone:
		default:
			g.finishOperation("diagnostics", "error", "上次检测正在清理，请稍候")
			return
		}
	}
	session := g.diagnosticSession()
	if session == (diagnosticSessionKey{}) {
		g.finishOperation("diagnostics", "error", "未连接")
		return
	}
	if session.busy {
		g.finishOperation("diagnostics", "error", "连接调整中，请稍候")
		return
	}
	node, found := g.view.ConnectionNode()
	if !found {
		g.finishOperation("diagnostics", "error", "当前节点已不存在")
		return
	}
	live, fixed := kernel.DiagnosticRouteContext{}, g.diagnosticMode == 0
	if !fixed {
		var ok bool
		live, ok = g.controller.DiagnosticRoute()
		if !ok {
			g.finishOperation("diagnostics", "error", "当前内核入口尚未就绪")
			return
		}
	}
	if g.diagnostic == nil {
		g.diagnostic = &diagnosticUI{events: make(chan diagnosticEvent, 64)}
	}
	d := g.diagnostic
	if d.cancel != nil {
		d.cancel()
	}
	d.generation++
	generation := d.generation
	d.session, d.active, d.finished, d.passed = session, true, 0, 0
	if g.controller != nil {
		g.controller.LogDetail("开始服务连通性检测")
	}
	g.prepareDiagnosticRows()
	d.completed = make([]bool, len(g.diagnosticRows))
	ctx, cancel := context.WithCancel(context.Background())
	d.cancel = cancel
	settings, dir := g.view.State.Settings.Copy(), g.dir
	d.jobs.Add(1)
	done := make(chan struct{})
	d.runDone = done
	go func() {
		defer d.jobs.Done()
		defer close(done)
		defer cancel()
		err := probe.Diagnostics(ctx, node, settings, dir, fixed, live, func(result probe.DiagnosticResult) {
			select {
			case d.events <- diagnosticEvent{generation: generation, result: result}:
			case <-ctx.Done():
			}
		})
		select {
		case d.events <- diagnosticEvent{generation: generation, finished: true, err: err}:
		case <-ctx.Done():
		}
	}()
	g.dirty = true
}

func (g *Game) pollDiagnostics() {
	session := g.diagnosticSession()
	d := g.diagnostic
	if d == nil {
		if session == (diagnosticSessionKey{}) {
			if len(g.diagnosticRows) == 0 {
				g.prepareDiagnosticRows()
				g.dirty = true
			}
			return
		}
		d = &diagnosticUI{session: session, autoPending: true, events: make(chan diagnosticEvent, 64)}
		g.diagnostic = d
		g.prepareDiagnosticRows()
		g.dirty = true
	} else if d.session != session {
		g.clearDiagnostics()
	}
	if d.autoPending && !session.busy && !d.active && g.controller != nil && !g.automated() && !g.options.Preview {
		ready := d.runDone == nil
		if !ready {
			select {
			case <-d.runDone:
				ready = true
			default:
			}
		}
		if ready {
			d.autoPending = false
			g.diagnosticMode = 1 // Reuse the live ingress; do not launch a duplicate core.
			g.startDiagnostics()
		}
	}
	for {
		select {
		case event := <-d.events:
			if event.generation != d.generation || !d.active {
				continue
			}
			if event.finished {
				d.active, d.cancel = false, nil
				g.diagnosticScore = "—"
				if event.err == nil && d.finished == len(g.diagnosticRows) && d.finished > 0 {
					g.diagnosticScore = fmt.Sprintf("%.0f%%", float64(d.passed)*100/float64(d.finished))
					if g.controller != nil {
						g.controller.LogDetail(fmt.Sprintf("服务连通性检测完成 · %d / %d 通过", d.passed, d.finished))
					}
					g.finishOperation("diagnostics", "done", fmt.Sprintf("%d / %d 通过", d.passed, d.finished))
				} else {
					if event.err != nil && g.controller != nil {
						g.controller.LogDetail("服务连通性检测未完成：" + event.err.Error())
					}
					g.finishOperation("diagnostics", "error", "检测未完成，请查看日志")
					for i := range g.diagnosticRows {
						row := &g.diagnosticRows[i]
						if row.status == "pending" || row.status == "testing" {
							row.status, row.label, row.detail = "incomplete", "未完成", "本轮检测未完成"
						}
					}
				}
				continue
			}
			r := event.result
			if r.Index < 0 || r.Index >= len(g.diagnosticRows) || r.Index >= len(d.completed) || d.completed[r.Index] {
				continue
			}
			row := &g.diagnosticRows[r.Index]
			if r.Started {
				if row.status != "testing" {
					row.status, row.label, row.detail = "testing", "检测中", "正在请求该网址"
					g.dirty = true
				}
				continue
			}
			d.completed[r.Index] = true
			d.finished++
			if r.Passed {
				d.passed++
			}
			row.detail, row.label, row.status = r.Detail, diagnosticDisplayLabel(r.Label), "fail"
			if r.Passed {
				row.status = "ok"
			} else if r.Label == "站点限制" {
				row.status = "restricted"
			}
			row.route = r.Route.Path
			if row.route == "" {
				row.route = "未确认"
			}
			if r.Route.Outbound != "" && r.Route.Outbound != "—" {
				row.route += " / " + r.Route.Outbound
			}
			if r.Route.Source != "" {
				row.detail += "；" + r.Route.Source
			}
			row.ms = r.Elapsed.Milliseconds()
			row.response = fmt.Sprintf("%d ms · HTTP %d", row.ms, r.Code)
			if r.Code == 0 {
				row.response = fmt.Sprintf("%d ms · HTTP —", row.ms)
			}
			if g.controller != nil && (r.Err != nil || len(r.Attempts) > 1) {
				for index, attempt := range r.Attempts {
					message := fmt.Sprintf("连通性（%s）第 %d 次：%s · HTTP %d · %d ms · %s", r.Target.Name, index+1, attempt.Label, attempt.Code, attempt.Elapsed.Milliseconds(), attempt.Detail)
					if attempt.Err != nil {
						message += " · " + attempt.Err.Error()
					}
					g.controller.LogDetail(message)
				}
			}
			g.dirty = true
		default:
			return
		}
	}
}

func diagnosticDisplayLabel(label string) string {
	switch label {
	case "可达":
		return "通过"
	case "检测失败", "失败":
		return "失败"
	case "站点限制":
		return "受限"
	case "检测异常":
		return "异常"
	default:
		return label
	}
}
