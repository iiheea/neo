package rainui

import (
	"encoding/json"
	"github.com/hajimehoshi/ebiten/v2"
	"os"
	"path/filepath"
)

func (v *visualCheck) themeSteps(g *Game) {
	ebiten.SetWindowSize(1913, 986)
	s := g.view.State
	s.Nodes = append(s.Nodes[:0:0], s.Nodes...)
	s.Nodes[0].Name = "日本 · 东京"
	if err := g.controller.PreviewState(s); err != nil {
		v.failures = append(v.failures, err.Error())
	}
	g.controller.Poll()
	g.view = g.controller.View()
	// This fixture lets the complete original DOM render identical content,
	// viewport and appearance. It contains example.invalid nodes only.
	if g.options.CaptureDir != "" {
		b, err := json.MarshalIndent(map[string]any{"state": g.view.State, "appearance": g.appearance, "width": 1913, "height": 986}, "", "  ")
		if err == nil {
			err = os.MkdirAll(g.options.CaptureDir, 0700)
		}
		if err == nil {
			err = os.WriteFile(filepath.Join(g.options.CaptureDir, "fixture.json"), b, 0600)
		}
		if err != nil {
			v.failures = append(v.failures, err.Error())
		}
	}
	g.setPage(0)
	v.steps = []checkStep{
		{.8, "overview-sharp-wallpaper", nil},
		{1.2, "settings-sharp-wallpaper", func(g *Game) { g.setPage(4) }},
		{1.8, "nodes-source-layout", func(g *Game) { g.setPage(1) }},
		{2.4, "subscriptions-sharp-parent", func(g *Game) { g.setPage(2) }},
		{2.8, "", func(g *Game) { g.toggleSubscription("preview-a") }},
		{3.6, "subscriptions-expanded", nil},
		{4.1, "logs-source-layout", func(g *Game) { g.setPage(3) }},
		{4.6, "source-dialog", func(g *Game) { g.openModal("backups", "") }},
		{5.2, "", func(g *Game) { g.closeModal(); ebiten.SetWindowSize(900, 600); g.setPage(0) }},
		{5.8, "overview-small", nil},
		{6.4, "settings-small", func(g *Game) { g.setPage(4) }},
		{7, "", func(g *Game) { v.finish(g) }},
	}
	v.stepReady = g.clock + v.steps[0].at
}

func (v *visualCheck) controlsSteps(g *Game) {
	v.shellFixtures(g)
	g.setPage(2)
	v.steps = []checkStep{
		{.6, "04-subscriptions-collapsed-a", nil},
		{1, "05-subscriptions-collapsed-b", nil},
		{1.1, "", func(g *Game) { g.toggleSubscription("preview-a") }},
		{1.8, "06-subscriptions-expanded-a", nil},
		{2.2, "07-subscriptions-expanded-b", nil},
		{2.4, "theme-overview", func(g *Game) { g.setPage(0) }},
		{3, "theme-nodes", func(g *Game) { g.setPage(1) }},
		{3.6, "theme-settings", func(g *Game) { g.setPage(4) }},
		{4.2, "theme-dialog", func(g *Game) { g.openModal("backups", "") }},
		{4.8, "theme-drawer", func(g *Game) { g.closeModal(); g.openModal("diagnostics", "") }},
		{5.4, "theme-sheet", func(g *Game) { g.closeModal(); g.openModal("nodeSheet", "") }},
		{6, "theme-transparent-settings", func(g *Game) { g.closeModal(); g.setPage(4); g.appearance.Shade = 0; g.saveAppearance() }},
		{6.6, "theme-without-wallpaper", func(g *Game) { g.removeWallpaper(); g.appearance.Shade = .56; g.saveAppearance() }},
		{7.2, "theme-without-wallpaper-nodes", func(g *Game) { g.setPage(1) }},
		{7.8, "", func(g *Game) { ebiten.SetWindowSize(900, 600); g.setPage(4) }},
		{8.4, "theme-small-settings", nil},
		{8.8, "", func(g *Game) { v.finish(g) }},
	}
	v.stepReady = g.clock + v.steps[0].at
}
