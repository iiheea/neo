package rainui

import (
	"github.com/hajimehoshi/ebiten/v2"
)

func (v *visualCheck) glassControlSteps(g *Game) {
	g.setPage(0)
	g.appearance.Shade, g.appearance.CardBlur = 0, 0
	g.wallpaperOpen = true
	v.steps = []checkStep{
		{.6, "glass-wallpaper-zero", nil},
		{1.1, "glass-wallpaper-full", func(g *Game) { g.appearance.Shade, g.appearance.CardBlur = 1, 1 }},
		{1.7, "glass-wallpaper-clear", func(g *Game) { g.appearance.Shade, g.appearance.CardBlur = 0, 1 }},
		{2.3, "glass-wallpaper-narrow", func(g *Game) { ebiten.SetWindowSize(900, 600) }},
		{2.9, "glass-settings-general", func(g *Game) { g.wallpaperOpen = false; g.setPage(4); g.settingsCategory = 0 }},
		{3.5, "", func(g *Game) { v.finish(g) }},
	}
	v.stepReady = g.clock + v.steps[0].at
}

func (v *visualCheck) checkGlassControlCapture(g *Game, name string) {
	if name == "glass-settings-general" {
		return
	}
	if !g.wallpaperOpen {
		v.failures = append(v.failures, name+": wallpaper controls not open")
		return
	}
	count := 0
	for _, hit := range g.hits {
		if _, ok := wallpaperSliderIndex(hit.id); ok {
			count++
			if hit.r.x < 0 || hit.r.y < 0 || hit.r.x+hit.r.w > g.w || hit.r.y+hit.r.h > g.h {
				v.failures = append(v.failures, name+": slider outside viewport")
			}
		}
	}
	if count != 3 {
		v.failures = append(v.failures, name+": all wallpaper sliders must be reachable")
	}
}
