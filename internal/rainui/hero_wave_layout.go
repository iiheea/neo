package rainui

import (
	"math"

	"github.com/hajimehoshi/ebiten/v2"
)

// Blink resolves percentage lengths to its 1/64px LayoutUnit before applying
// compositor transforms. Negative top/right percentages truncate toward zero.
// Keep this in logical CSS pixels, then apply the device scale once.
func heroWaveLayout(width, height float64) (stage, wave rect) {
	unit := func(v float64) float64 { return math.Trunc(v*64) / 64 }
	stage.w, stage.h = unit(width*.68), height
	stage.x = width - stage.w
	wave.w, wave.h = unit(stage.w*1.18), unit(height*1.16)
	wave.x = width - wave.w - unit(-stage.w*.04)
	wave.y = unit(-height * .08)
	return
}

func heroWaveUniforms(width, height, scale, clock, opacity float64) map[string]any {
	stage, wave := heroWaveLayout(width, height)
	return map[string]any{
		"MaskStage":    []float32{float32(math.Round(stage.x) * scale), float32((math.Round(width) - math.Round(stage.x)) * scale)},
		"MaskVertical": []float32{0, float32(math.Round(height) * scale)},
		"DeviceOrigin": []float32{0, 0},
		"WaveOrigin":   []float32{float32(math.Floor(wave.x+.5) * scale), float32(math.Floor(wave.y+.5) * scale)},
		"WaveSpan":     []float32{float32(wave.w * scale), float32(wave.h * scale)},
		"Radius":       float32(16 * scale), "Scale": float32(scale), "LayerOpacity": []float32{float32(opacity), float32(opacity)},
		"BackTransform":  heroWaveTransform(clock, 7.5, [3]float64{0, -4, 1}, [3]float64{-14, 5, 1.03}, [3]float64{8, -3, .98}),
		"FrontTransform": heroWaveTransform(clock, 5.8, [3]float64{-6, 4, 1}, [3]float64{12, -6, .97}, [3]float64{-8, 5, 1.03}),
	}
}

// Pixel snapping is applied to absolute left/right edges separately. A .5px
// card end can change the snapped width even when the stage width is the same.
func heroWavePositionedUniforms(r rect, scale, clock, opacity float64) map[string]any {
	return heroWaveRasterUniforms(r, rect{}, false, scale, clock, opacity)
}

// A composited scroll contents layer snaps its device origin before rasterizing
// the mask in local CSS coordinates. An ordinary paint chunk uses document
// coordinates. This is a layer rule, independent of window width or DPR.
func heroWaveRasterUniforms(r, origin rect, composited bool, scale, clock, opacity float64) map[string]any {
	u := heroWaveUniforms(r.w, r.h, scale, clock, opacity)
	stage, wave := heroWaveLayout(r.w, r.h)
	x, y := r.x*scale, r.y*scale
	ox, oy := 0.0, 0.0
	if composited {
		ox, oy = math.Round(origin.x*scale), math.Round(origin.y*scale)
	} else {
		origin = rect{}
	}
	left, right := ox+math.Round(r.x+stage.x-origin.x)*scale, ox+math.Round(r.x+r.w-origin.x)*scale
	top, bottom := oy+math.Round(r.y-origin.y)*scale, oy+math.Round(r.y+r.h-origin.y)*scale
	u["MaskStage"] = []float32{float32(left - x), float32(right - left)}
	u["MaskVertical"] = []float32{float32(top - y), float32(bottom - top)}
	// The animated SVG is a separate composited layer. Its integer CSS paint
	// origin follows the document transform, not the mask's snapped scroll
	// backing. LayerTree captures include both scrolled and unscrolled pages.
	u["WaveOrigin"] = []float32{float32(math.Floor(r.x+wave.x+.5)*scale - x), float32(math.Floor(r.y+wave.y+.5)*scale - y)}
	return u
}

func heroWaveViewportUniforms(u map[string]any, r, viewport rect, scale float64, composited bool) {
	left, top := viewport.x*scale, viewport.y*scale
	right, bottom := (viewport.x+viewport.w)*scale, (viewport.y+viewport.h)*scale
	if composited {
		left, top, right, bottom = math.Round(left), math.Round(top), math.Round(right), math.Round(bottom)
	}
	u["ClipViewport"] = float32(1)
	u["ViewClip"] = []float32{float32(left - r.x*scale), float32(top - r.y*scale), float32(right - r.x*scale), float32(bottom - r.y*scale)}
}

func (g *Game) paintHeroWave(dst *ebiten.Image, r rect, u map[string]any) {
	viewport, origin := g.content, rect{g.content.x, g.content.y - g.scroll[0], 0, 0}
	composited := viewport.w > 0 && g.totalHeight > viewport.h
	g.paintHeroWaveScene(dst, r, viewport, origin, composited, u)
}

func (g *Game) paintHeroWaveScene(dst *ebiten.Image, r, viewport, origin rect, composited bool, u map[string]any) {
	back, front := u["BackTransform"].([]float32), u["FrontTransform"].([]float32)
	transforms := [2][3]float32{{back[0], back[1], back[2]}, {front[0], front[1], front[2]}}
	opacity := u["LayerOpacity"].([]float32)
	g.paintHeroWaveNative(dst, r, viewport, origin, composited, transforms, [2]float32{opacity[0], opacity[1]})
}

func (g *Game) paintHeroWaveNative(dst *ebiten.Image, r, viewport, origin rect, composited bool, transforms [2][3]float32, opacity [2]float32) {
	if g.heroNativeErr != nil {
		return
	}
	if g.heroNative == nil {
		g.heroNative, g.heroNativeErr = newNativeHeroWaves()
		if g.heroNativeErr != nil {
			return
		}
	}
	key := nativeWaveScene(r, viewport, origin, composited, g.scale, [2][2]float32{})
	g.heroNativeErr = g.heroNative.draw(dst, key, transforms, opacity)
}
