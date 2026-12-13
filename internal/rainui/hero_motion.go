package rainui

import (
	"math"
	"rain/internal/kernel"
)

// liquid-glass.css: opacity .35s ease; keyframe easing is ease-in-out.
func (g *Game) heroWaveStatic() bool {
	return !g.connectionWavesRunning() && g.heroWaveInitialized && g.heroWaveOpacity.value == g.heroWaveOpacity.target
}

func (g *Game) stepHeroWave(dt float64) {
	target := float64(float32(.48))
	if g.connectionWavesRunning() {
		target = 1
	}
	if !g.heroWaveInitialized {
		g.heroWaveOpacity.value, g.heroWaveOpacity.target = target, target
		g.heroWaveInitialized = true
	} else if target != g.heroWaveOpacity.target {
		g.heroWaveOpacity.to(target, .35)
	}
	g.heroWaveOpacity.advance(dt)
}

// CSS transitions shorten a reversal, rather than restarting a full-duration
// fade. Mirrors Blink CSSAnimations' reversing-adjusted start value/factor;
// ordinary motion uses no timers, allocations or retained frames.
type sourceOpacityTween struct {
	calmTween
	reversingStart, shortening float64
}

func (m *sourceOpacityTween) to(target, duration float64) {
	// Blink's before/after-change computed styles store opacity as float.
	// A retargeted transition begins at that stored style, not the preceding
	// interpolation's unrounded double value.
	target, m.value = float64(float32(target)), float64(float32(m.value))
	factor, start := 1.0, m.value
	if m.value != m.target && m.duration > 0 && target == m.reversingStart {
		progress := cssBezier(m.elapsed/m.duration, .25, .1, .25, 1)
		factor = clamp(progress*m.shortening+(1-m.shortening), 0, 1)
		start = m.target
	}
	m.reversingStart, m.shortening = start, factor
	m.calmTween.to(target, duration*factor)
}

func (m *sourceOpacityTween) advance(dt float64) {
	if m.value != m.target {
		m.elapsed += dt
		if m.elapsed >= m.duration || m.duration <= 0 {
			m.value = m.target
		} else {
			m.value = mix(m.from, m.target, cssBezier(m.elapsed/m.duration, .25, .1, .25, 1))
		}
	}
}

// CSS transform interpolation remains double precision through the timing
// function and keyframe interpolation, then the compositor stores float32.
func heroWaveTransform(clock, duration float64, a, b, c [3]float64) []float32 {
	v := heroWaveTransformValue(clock, duration, a, b, c)
	return v[:]
}

func heroWaveTransformValue(clock, duration float64, a, b, c [3]float64) [3]float32 {
	t := math.Mod(clock/duration, 2)
	if t > 1 {
		t = 2 - t
	}
	start, end := a, b
	if t < .5 {
		t *= 2
	} else {
		t = t*2 - 1
		start, end = b, c
	}
	e := cssBezier(t, .42, 0, .58, 1)
	return [3]float32{float32(start[0] + (end[0]-start[0])*e), float32(start[1] + (end[1]-start[1])*e), float32(start[2] + (end[2]-start[2])*e)}
}

// Adapted from Chromium ui/gfx/geometry/cubic_bezier.cc, Copyright 2014 The
// Chromium Authors, BSD-3-Clause. See licenses/Chromium-BSD-3-Clause.txt.
// This is the original solver, including its 11-sample initial guess and
// 1e-7 stopping criterion. Used by wave keyframes, opacity and orb press.
func cssBezier(x, x1, y1, x2, y2 float64) float64 {
	if x <= 0 {
		return 0
	}
	if x >= 1 {
		return 1
	}
	cx := 3 * x1
	bx := 3*(x2-x1) - cx
	ax := 1 - cx - bx
	cy := 3 * y1
	by := 3*(y2-y1) - cy
	ay := 1 - cy - by
	sample := func(t float64) float64 { return ((ax*t+bx)*t + cx) * t }
	value := func(t float64) float64 { return ((ay*t+by)*t + cy) * t }
	lo, hi, t := 0.0, 1.0, x
	for i := 1; i < 11; i++ {
		hi = float64(i) * .1
		if x <= sample(hi) {
			lo = hi - .1
			t = lo + (hi-lo)*(x-sample(lo))/(sample(hi)-sample(lo))
			break
		}
	}
	for range 4 {
		err := sample(t) - x
		if math.Abs(err) < 1e-7 {
			return value(t)
		}
		d := (3*ax*t+2*bx)*t + cx
		if math.Abs(d) < 1e-7 {
			break
		}
		t -= err / d
	}
	for lo < hi {
		err := sample(t) - x
		if math.Abs(err) < 1e-7 {
			break
		}
		if err < 0 {
			lo = t
		} else {
			hi = t
		}
		next := (lo + hi) * .5
		if next == t {
			break
		}
		t = next
	}
	return value(t)
}

// Source paintHero: keep the previous current-session IP while refreshing,
// label it explicitly, and show no guessed addresses.
func (g *Game) heroStatusText() (string, string) {
	if g.options.Preview && g.connection.previewDeadline != 0 {
		return "未连接", "已暂停"
	}
	switch g.view.Status.Phase {
	case kernel.Starting:
		return "未连接", "已暂停"
	case kernel.Stopping:
		return "未连接", "已暂停"
	case kernel.Running:
		e := g.view.Exit
		if e.IP != "" {
			if e.Checking {
				return e.IP, "刷新中 · 上次实测"
			}
			if e.Previous {
				return e.IP, "上次实测 · 刷新未成功"
			}
			return e.IP, "当前出口实测"
		}
		if e.Checking {
			return "待检测", "正在检测出口"
		}
		return "待检测", "出口未确认"
	}
	return "未连接", "已暂停"
}

// connection-orb.js WAAPI: four equally spaced keyframes, global ease-out.
func orbPressScale(elapsed float64) float64 {
	if elapsed < 0 || elapsed >= .38 {
		return 1
	}
	t := cssBezier(elapsed/.38, 0, 0, .58, 1) * 3
	frames := [4]float64{1, .92, 1.025, 1}
	i := min(2, int(t))
	return mix(frames[i], frames[i+1], t-float64(i))
}
