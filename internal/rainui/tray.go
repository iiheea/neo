package rainui

import (
	"github.com/hajimehoshi/ebiten/v2"
	"rain/internal/platform"
)

func (g *Game) requestWindowClose() {
	if g.tray != nil && g.view.State.Settings.CloseToTray && !g.automated() && !g.options.Preview {
		ebiten.SetWindowVisible(false)
		return
	}
	g.quit = true
}

// A tray-hidden window is not minimized. RestoreWindow panics in that state,
// and restoring a maximized window would also discard the user's chosen size.
func (g *Game) openMainWindow() {
	ebiten.SetWindowVisible(true)
	if ebiten.IsWindowMinimized() {
		ebiten.RestoreWindow()
	}
	platform.ActivateMainWindow()
	g.dirty = true
}

func (g *Game) pumpTrayEvents() {
	if g.tray == nil {
		return
	}
	for {
		select {
		case err := <-g.tray.Errors():
			if g.controller != nil {
				g.controller.LogDetail(err.Error())
			}
		case event := <-g.tray.Events():
			switch event {
			case platform.TrayExit:
				g.quit = true
			case platform.TrayOpen:
				g.openMainWindow()
			}
		default:
			return
		}
	}
}
