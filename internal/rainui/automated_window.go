package rainui

import "github.com/hajimehoshi/ebiten/v2"

// Hidden before creation, no taskbar entry, and no input. GPU buffers still
// render for automated checks; none of this changes the interactive preview.
func hideAutomatedWindow() { ebiten.SetWindowVisible(false) }
func (g *Game) automated() bool {
	return g.options.Check || g.options.Measure || g.options.StabilityCheck || g.options.StartupCheck
}

// Hidden tests exercise the suspend/resume path without asking Windows to
// restore a visible window. This is not native taskbar-minimize acceptance.
func (g *Game) minimizeWindow() {
	if g.automated() {
		g.testSuspended = true
		return
	}
	ebiten.MinimizeWindow()
}
func (g *Game) restoreWindow() {
	if g.automated() {
		g.testSuspended = false
		g.dirty = true
		return
	}
	if ebiten.IsWindowMinimized() || ebiten.IsWindowMaximized() {
		ebiten.RestoreWindow()
	}
}
