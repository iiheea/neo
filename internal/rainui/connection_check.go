package rainui

import (
	"math"
	"rain/internal/kernel"

	"github.com/hajimehoshi/ebiten/v2"
)

func (v *visualCheck) connectionSteps(g *Game) {
	// Same ordinary fixture and action used by the interactive preview. Keep
	// Check set so the window stays hidden and never accepts physical input.
	g.options.Preview = true
	if err := g.controller.PreviewState(isolatedVisualState(false)); err != nil {
		v.failures = append(v.failures, err.Error())
	}
	g.controller.Poll()
	g.view = g.controller.View()
	g.setPage(0)
	ebiten.SetWindowSize(1280, 800)
	activate := func(g *Game) {
		for _, h := range g.hits {
			if h.id == "orb" && h.action != nil {
				h.action()
				return
			}
		}
		v.failures = append(v.failures, "visible connection button has no action")
	}
	v.steps = []checkStep{
		{.6, "connection-preview-clean", nil},
		{.9, "connection-press", activate},
		{1.3, "connection-thinking", nil},
		{1.5, "connection-cancel", activate},
		{2.1, "connection-cancelled", nil},
		{2.5, "", activate},
		{3.9, "connection-failure", nil},
		{5.3, "connection-recovered", nil},
		{5.8, "", func(g *Game) { v.finish(g) }},
	}
	v.stepReady = g.clock + v.steps[0].at
}

func (v *visualCheck) checkConnectionCapture(g *Game, name string) {
	assert := func(ok bool, reason string) {
		if !ok {
			v.failures = append(v.failures, name+": "+reason)
		}
	}
	switch name {
	case "connection-preview-clean":
		assert(g.view.State.Nodes[0].Name == "东京 · 01", "stress copy leaked into interactive fixture")
		assert(g.heroWaveBaked, "settled idle wave repeatedly redrawn")
	case "connection-press":
		assert(g.orb.state == "thinking", "click did not trigger thinking")
		assert(math.Abs(orbPressScale(g.orb.clock-g.orb.pressed)-1) > .001, "click press feedback missing")
	case "connection-thinking":
		assert(g.orb.state == "thinking" && g.heroWaveOpacity.value > .95 && g.heroWaveClock > .2, "pending particles/waves not active")
		assert(!g.heroWaveBaked, "moving wave incorrectly frozen in page cache")
	case "connection-cancel":
		assert(g.orb.state == "idle" && g.connection.phase == "cancelling", "cancel feedback missing")
	case "connection-cancelled":
		assert(g.orb.state == "idle" && g.connection.previewDeadline == 0, "cancel did not settle")
		assert(g.heroWaveBaked, "settled cancelled wave did not enter static cache")
	case "connection-failure":
		assert(g.orb.state == "error", "pending failure did not reach the visible particles")
	case "connection-recovered":
		assert(g.orb.state == "idle", "failure did not recover")
	}
	if g.options.Preview {
		assert(g.view.Status.Phase == kernel.Idle && g.view.Exit.IP == "", "preview fabricated a connected state")
	}
}
