package rainui

func (g *Game) sliderValue(id string) (float64, bool) {
	if index, ok := wallpaperSliderIndex(id); g.wallpaperOpen && ok {
		return *g.wallpaperValue(index), true
	}
	return 0, false
}

func (g *Game) setSliderValue(id string, value float64) {
	value = clamp(value, 0, 1)
	if index, ok := wallpaperSliderIndex(id); g.wallpaperOpen && ok {
		if *g.wallpaperValue(index) != value {
			*g.wallpaperValue(index) = value
			if index == 0 {
				g.backgroundDirty = true
			}
			g.saveAppearance()
		}
	}
}
