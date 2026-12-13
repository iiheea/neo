package rainui

import "rain/internal/kernel"

// Connection-orb.js owns the immediate press and pending presentation, rather
// than waiting for a later kernel snapshot. Both keyboard and pointer activation
// enter here. Only the explicitly isolated preview has a timed animation demo;
// it ends in failure, never a fabricated connected state, IP or resource value.
type connectionMotion struct {
	phase                      string
	lastClick, previewDeadline float64
	clicked, connected         bool
}

func (g *Game) activateConnection() {
	m := &g.connection
	if m.clicked && g.clock-m.lastClick < .23 || m.phase == "cancelling" || m.phase == "disconnecting" || g.view.Status.Phase == kernel.Stopping {
		return
	}
	m.lastClick, m.clicked = g.clock, true
	if _, ok := g.view.State.Selected(); !ok && g.view.Status.Phase == kernel.Idle {
		g.controller.Notice("请先选择节点", false)
		return
	}
	phase := "connecting"
	if m.phase == "connecting" || g.view.Status.Phase == kernel.Starting {
		phase = "cancelling"
	} else if m.connected || g.view.Status.Phase == kernel.Running {
		phase = "disconnecting"
	}
	g.orb.pressed = g.orb.clock
	g.setConnectionMotion(phase)
	if g.options.Preview {
		m.previewDeadline = g.clock + 1.2
		if phase != "connecting" {
			m.previewDeadline = g.clock + .22
		}
		return
	}
	g.controller.Connect()
	// Start/validation/cancellation already have a synchronous outcome. Observe
	// it now, including an immediate validation failure, not a stale idle frame.
	g.controller.Poll()
	next := g.controller.View()
	g.acceptView(next)
	g.view = next
	g.syncConnectionMotion(true)
}

func (g *Game) setConnectionMotion(phase string) {
	if phase == g.connection.phase {
		return
	}
	g.connection.phase = phase
	switch phase {
	case "connecting":
		g.orb.set("thinking")
	case "success":
		g.orb.set("done")
		g.effectUntil = g.clock + 1
	case "failed":
		g.orb.set("error")
		g.effectUntil = g.clock + 1.4
	default:
		g.orb.set("idle")
	}
	g.dirty = true
}

func (g *Game) stepConnectionMotion() {
	m := &g.connection
	if g.options.Preview && m.previewDeadline != 0 {
		if g.clock < m.previewDeadline {
			return
		}
		m.previewDeadline = 0
		if m.phase == "connecting" {
			g.setConnectionMotion("failed")
		} else {
			g.setConnectionMotion("idle")
		}
	}
	g.syncConnectionMotion(false)
	if g.clock >= g.effectUntil {
		if m.phase == "success" {
			g.setConnectionMotion("connected")
		} else if m.phase == "failed" {
			g.setConnectionMotion("idle")
		}
	}
}

func (g *Game) syncConnectionMotion(force bool) {
	if !force && g.lastPhase == g.view.Status.Phase {
		return
	}
	m := &g.connection
	switch g.view.Status.Phase {
	case kernel.Starting:
		m.connected = false
		g.setConnectionMotion("connecting")
	case kernel.Running:
		// Source sync follows the connection result. Exit requests cannot
		// hold, replay or fail the connection morph.
		if !m.connected {
			g.setConnectionMotion("success")
		} else if m.phase != "success" {
			g.setConnectionMotion("connected")
		}
		m.connected = true
	case kernel.Stopping:
		if m.phase == "connecting" || m.phase == "cancelling" {
			g.setConnectionMotion("cancelling")
		} else {
			g.setConnectionMotion("disconnecting")
		}
	case kernel.Idle:
		m.connected = false
		if g.view.Status.Error != "" || force && g.view.NoticeError {
			g.setConnectionMotion("failed")
		} else {
			g.setConnectionMotion("idle")
		}
	}
	g.lastPhase = g.view.Status.Phase
}

func (g *Game) connectionWavesRunning() bool {
	if g.options.Preview && g.connection.previewDeadline != 0 {
		return g.connection.phase == "connecting"
	}
	return g.view.Status.Phase == kernel.Starting || g.view.Status.Phase == kernel.Running
}
