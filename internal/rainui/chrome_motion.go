package rainui

import (
	"image/color"
	"math"

	"github.com/hajimehoshi/ebiten/v2"
)

// The header uses the original CSS transitions, including shortened reversals.
// Its four controls retain scalar/color state, never a sequence of frames.
type chromeControlMotion struct {
	background, foreground chromeColorTween
	scale                  chromeScaleTween
	initialized            bool
}

type chromeColorTween struct {
	value, target                 color.NRGBA
	raw, from, reversingStart     [4]float64
	elapsed, duration, shortening float64
}

func (m *chromeColorTween) to(target color.NRGBA, duration float64) {
	if target == m.target {
		return
	}
	factor, start := 1.0, m.raw
	if m.elapsed < m.duration && chromeRawColor(target) == m.reversingStart {
		progress := cssBezier(m.elapsed/m.duration, .25, .1, .25, 1)
		factor = clamp(progress*m.shortening+(1-m.shortening), 0, 1)
		start = chromeRawColor(m.target)
	}
	m.from, m.target, m.elapsed, m.duration = m.raw, target, 0, duration*factor
	m.reversingStart, m.shortening = start, factor
}

func (m *chromeColorTween) advance(dt float64) {
	if m.elapsed >= m.duration {
		return
	}
	m.elapsed = min(m.duration, m.elapsed+dt)
	if m.elapsed == m.duration {
		m.raw = chromeRawColor(m.target)
		m.value = m.target
		return
	}
	p := cssBezier(m.elapsed/m.duration, .25, .1, .25, 1)
	m.raw = chromeInterpolateColor(m.from, chromeRawColor(m.target), p)
	m.value = color.NRGBA{uint8(math.Round(m.raw[0])), uint8(math.Round(m.raw[1])), uint8(math.Round(m.raw[2])), uint8(math.Round(m.raw[3]))}
}

func chromeRawColor(c color.NRGBA) [4]float64 {
	return [4]float64{float64(c.R), float64(c.G), float64(c.B), float64(c.A)}
}

// Legacy sRGB interpolates with premultiplied alpha. Keep the interpolated
// channels through reversals; CSS's serialized byte colors are not new inputs.
func chromeInterpolateColor(a, b [4]float64, p float64) [4]float64 {
	alpha := mix(a[3], b[3], p)
	if alpha == 0 {
		return [4]float64{}
	}
	channel := func(i int) float64 {
		return mix(a[i]*a[3], b[i]*b[3], p) / alpha
	}
	return [4]float64{channel(0), channel(1), channel(2), alpha}
}

type chromeScaleTween struct {
	value, from, target, reversingStart float64
	elapsed, duration, shortening       float64
}

func (m *chromeScaleTween) to(target, duration float64) {
	if target == m.target {
		return
	}
	factor, start := 1.0, m.value
	if m.elapsed < m.duration && target == m.reversingStart {
		progress := cssBezier(m.elapsed/m.duration, .25, .1, .25, 1)
		factor = clamp(progress*m.shortening+(1-m.shortening), 0, 1)
		start = m.target
	}
	m.from, m.target, m.elapsed, m.duration = m.value, target, 0, duration*factor
	m.reversingStart, m.shortening = start, factor
}

func (m *chromeScaleTween) advance(dt float64) {
	if m.elapsed >= m.duration {
		return
	}
	m.elapsed = min(m.duration, m.elapsed+dt)
	if m.elapsed == m.duration {
		m.value = m.target
		return
	}
	m.value = mix(m.from, m.target, cssBezier(m.elapsed/m.duration, .25, .1, .25, 1))
}

var chromeControlIDs = [4]string{"wallpaper", "minimize", "maximize", "close"}

func chromeControlIndex(id string) int {
	for i, name := range chromeControlIDs {
		if id == name {
			return i
		}
	}
	return -1
}

func (g *Game) chromeControlTargets(index int) (background, foreground color.NRGBA, scale float64) {
	// liquid-native.js::paintAppearance ties .active to an existing wallpaper,
	// independently of whether the settings popover happens to be open.
	return g.chromeControlState(index, g.hovered == chromeControlIDs[index], g.pressed == chromeControlIDs[index], g.wallpaper != nil)
}

func (g *Game) chromeControlState(index int, hover, press, active bool) (background, foreground color.NRGBA, scale float64) {
	scale = 1
	foreground = g.themeColor(text3)
	if index == 0 {
		foreground = g.themeColor(text2)
		if press {
			scale = .96
		}
	}
	if hover || index == 0 && active {
		foreground = fg
		background = color.NRGBA{255, 255, 255, 31} // CSS rgba(255,255,255,.12)
		if index == 0 && active {
			background.A = 36 // CSS rgba(255,255,255,.14)
		}
		if index == 3 {
			background = color.NRGBA{196, 43, 28, 255}
			foreground = color.NRGBA{255, 255, 255, 255}
		}
	}
	return
}

func (m *chromeControlMotion) initialize(background, foreground color.NRGBA, scale float64) {
	m.background = chromeColorTween{value: background, raw: chromeRawColor(background), from: chromeRawColor(background), target: background}
	m.foreground = chromeColorTween{value: foreground, raw: chromeRawColor(foreground), from: chromeRawColor(foreground), target: foreground}
	m.scale = chromeScaleTween{value: scale, from: scale, target: scale}
	m.initialized = true
}

func (g *Game) chromeControl(index int) *chromeControlMotion {
	m := &g.chromeControls[index]
	if !m.initialized {
		m.initialize(g.chromeControlTargets(index))
	}
	return m
}

func (g *Game) stepChromeControls(dt float64) {
	for index := range chromeControlIDs {
		m := g.chromeControl(index)
		background, foreground, scale := g.chromeControlTargets(index)
		duration := .14
		if index == 0 {
			duration = .16
		}
		m.background.to(background, duration)
		m.foreground.to(foreground, duration)
		m.scale.to(scale, .1)
		beforeBackground, beforeForeground, beforeScale := m.background.value, m.foreground.value, m.scale.value
		m.background.advance(dt)
		m.foreground.advance(dt)
		m.scale.advance(dt)
		if beforeBackground != m.background.value || beforeForeground != m.foreground.value || beforeScale != m.scale.value {
			g.dirty = true
		}
		if beforeScale != m.scale.value {
			g.pointerDirty = true
		}
	}
}

// getBoundingClientRect stores the four transformed edges as float32. Pointer
// input follows those same edges, including while a press reverses midway.
func chromeTransformedRect(r, parent rect, scale float64) rect {
	s := float32(scale)
	edges := func(origin, length, parentOrigin float64) (float64, float64) {
		half := float32(length / 2)
		product := float32(half * s)
		translation := float32(half - product)
		end := float32(float32(float32(length)*s) + translation)
		offset := float32(origin - parentOrigin)
		left := float32(offset + translation)
		right := float32(offset + end)
		return float64(float32(float32(parentOrigin) + left)), float64(float32(float32(parentOrigin) + right))
	}
	left, right := edges(r.x, r.w, parent.x)
	top, bottom := edges(r.y, r.h, parent.y)
	return rect{left, top, right - left, bottom - top}
}

func (g *Game) drawWallpaperButton(dst *ebiten.Image, l chromeLayout) {
	m := g.chromeControl(0)
	scale := float64(float32(m.scale.value))
	target := dst
	if scale != 1 {
		// Only the pressed button needs a composited layer. Preserve absolute
		// glyph phases, plus the complete original text-shadow footprint.
		bounds := pixelBounds(l.wallpaper.inset(-12), g.scale)
		if g.chromeWallpaperLayer == nil || g.chromeWallpaperLayer.Bounds() != bounds {
			g.releaseChromeWallpaperLayer()
			g.chromeWallpaperLayer = ebiten.NewImageWithOptions(bounds, nil)
		}
		target = g.chromeWallpaperLayer
		target.Clear()
	} else {
		g.releaseChromeWallpaperLayer()
	}
	if m.background.value.A > 0 {
		g.panel(target, l.wallpaper, 13, m.background.value, 0)
	}
	g.icon(target, "wallpaper", l.wallpaperIcon.x, l.wallpaperIcon.y, l.wallpaperIcon.w, m.foreground.value)
	g.paintChromeText(target, "壁纸", l.wallpaperLabel.x, l.wallpaperBaseline, 11.5, 560, 0, m.foreground.value)
	if target != dst {
		b := target.Bounds()
		cx, cy := (l.wallpaper.x+l.wallpaper.w/2)*g.scale, (l.wallpaper.y+l.wallpaper.h/2)*g.scale
		op := &ebiten.DrawImageOptions{Filter: ebiten.FilterLinear}
		op.GeoM.Translate(float64(b.Min.X)-cx, float64(b.Min.Y)-cy)
		op.GeoM.Scale(scale, scale)
		op.GeoM.Translate(cx, cy)
		dst.DrawImage(target, op)
	}
	g.addHit("wallpaper", chromeTransformedRect(l.wallpaper, l.tools, scale), func() { g.wallpaperOpen = !g.wallpaperOpen; g.blur(); g.dirty = true })
}

func (g *Game) releaseChromeWallpaperLayer() {
	if g.chromeWallpaperLayer != nil {
		g.chromeWallpaperLayer.Dispose()
		g.chromeWallpaperLayer = nil
	}
}
