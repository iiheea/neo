package rainui

import "testing"

func TestWallpaperSliderEndpointsClearLabelsAndPercentagesAtFourDPI(t *testing.T) {
	f, err := loadFonts()
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	g := &Game{w: 1280, fonts: f}
	for _, scale := range []float64{1, 1.25, 1.5, 2} {
		g.scale = scale
		r := wallpaperGeometry(g.w)
		for i, title := range []string{"背景暗度", "卡片遮光", "卡片模糊"} {
			track := g.wallpaperSlider(i)
			labelEnd := r.x + 14 + g.width(title, 13)
			valueStart := r.x + r.w - 14 - g.weightedWidth("100%", 13, 400, true)
			if track.x-6 < labelEnd+6 || track.x+track.w+6 > valueStart-5 || track.w < 100 {
				t.Fatalf("DPI %g row %d thumb overlaps label/value: %+v label=%g percent=%g", scale, i, track, labelEnd, valueStart)
			}
		}
	}
}
