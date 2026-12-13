package rainui

import (
	"rain/internal/platform"
	"time"
)

func (g *Game) reducedMotion() bool {
	return !g.visualCheckedAt.IsZero() && !g.visualPreferences.Animations
}
func (g *Game) reducedTransparency() bool {
	return !g.visualCheckedAt.IsZero() && !g.visualPreferences.Transparency
}

func (g *Game) pollVisualPreferences(now time.Time) {
	if g.automated() || now.Sub(g.visualCheckedAt) < time.Second {
		return
	}
	next := platform.SystemVisualPreferences()
	if g.visualCheckedAt.IsZero() || next.Animations != g.visualPreferences.Animations {
		if err := platform.ConfigureMainWindowTransitions(next.Animations); err != nil {
			if g.controller != nil {
				g.controller.LogDetail("Windows " + err.Error())
			}
		}
	}
	g.applyVisualPreferences(next, now)
}

func (g *Game) applyVisualPreferences(next platform.VisualPreferences, now time.Time) {
	if g.visualCheckedAt.IsZero() || next != g.visualPreferences {
		if !next.Animations {
			g.motionStillTime = g.clock
		}
		g.visualPreferences = next
		g.dirty, g.pointerDirty, g.glassBackdropDirty = true, true, true
		g.cardBackdropDirty = true
		g.releaseModalBackdrop()
	}
	g.visualCheckedAt = now
}

func (g *Game) decorativeTime() float64 {
	if g.reducedMotion() {
		return g.motionStillTime
	}
	return g.clock
}

func (g *Game) themeShade() float64 {
	if g.reducedTransparency() {
		return 1
	}
	return g.appearance.Shade
}

// Finish finite interface transitions in their real final state. Business
// progress and operation completion remain driven by the actual task.
func (g *Game) settleReducedMotion() {
	changed := false
	snap := func(value *float64, target float64) {
		if *value != target {
			*value = target
			changed = true
		}
	}
	snap(&g.modalAnim.value, g.modalAnim.target)
	g.modalAnim.velocity = 0
	g.modalAnim.elapsed = 1
	snap(&g.wallpaperAnim.value, g.wallpaperAnim.target)
	g.wallpaperAnim.velocity = 0
	g.wallpaperAnim.elapsed = 1
	snap(&g.rail.value, g.rail.target)
	g.rail.elapsed = 1
	snap(&g.navAt, g.navTarget)
	g.navVelocity, g.navElapsed = 0, 1
	snap(&g.settingsPosition, g.settingsTarget)
	g.settingsVelocity, g.settingsElapsed = 0, 1
	for _, s := range g.segments {
		snap(&s.position, s.target)
		s.velocity, s.elapsed = 0, 1
	}
	for _, s := range g.switches {
		snap(&s.value, s.target)
		s.elapsed = 1
	}
	for _, s := range g.scenes {
		snap(&s.value, s.target)
		snap(&s.feedback.value, s.feedback.target)
		s.elapsed = 1
		s.feedback.elapsed = 1
		s.bend = metalBend{}
	}
	for _, r := range g.records {
		snap(&r.value, r.target)
		r.elapsed = 1
	}
	if g.pageElapsed < .28 {
		g.pageElapsed = .28
		changed = true
	}
	if g.detailChanged < .27 {
		g.detailChanged = .27
		changed = true
	}
	if g.choice != nil {
		g.choice.elapsed = 1
	}
	for id, c := range g.controls {
		h, p := 0.0, 0.0
		if g.hovered == id {
			h = 1
		}
		if g.pressed == id {
			p = 1
		}
		snap(&c.hover, h)
		snap(&c.press, p)
	}
	if changed {
		g.dirty = true
		g.pointerDirty = true
	}
}
