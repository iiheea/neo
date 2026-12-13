package rainui

// liquid-app.js moveSlider: vertical spring 420/30/.65, horizontal 410/29/.62.
// navigateTo: 280ms opacity and translateY(10px -> 0), cubic-bezier(.22,1,.36,1).
import (
	"github.com/hajimehoshi/ebiten/v2"
	"math"
)

func abs(v float64) float64 { return math.Abs(v) }
func stepVerticalSlider(x, v *float64, target float64, elapsed *float64, dt float64) bool {
	old := *x
	if *x == target && *v == 0 {
		if *elapsed < .3 {
			*elapsed = min(.3, *elapsed+dt)
			return true
		}
		return false
	}
	*elapsed += dt
	*x, *v = springStep(*x, *v, target, 420, 30, .65, dt)
	if abs(*x-target) < .00005 && abs(*v) < .001 {
		*x, *v = target, 0
	}
	return old != *x
}
func sliderScale(elapsed float64, vertical bool) (float64, float64) {
	// Executing the bundled Motion.spring shows that for these property arrays
	// the spring uses the first and last values. Do not invent a middle bulge.
	if elapsed >= .25 {
		return 1, 1
	}
	k, c, mass := 410.0, 29.0, .62
	if vertical {
		k, c, mass = 420, 30, .65
	}
	scale := func(start float64) float64 {
		x, v := springStep(start, 0, 1, k, c, mass, max(0, elapsed))
		if abs(x-1) <= .005 && abs(v) <= .01 {
			return 1
		}
		return x
	}
	if vertical {
		return scale(1.03), scale(.92)
	}
	return scale(.94), scale(1.04)
}
func scaleRect(r rect, sx, sy float64) rect {
	return rect{r.x + r.w*(1-sx)/2, r.y + r.h*(1-sy)/2, r.w * sx, r.h * sy}
}
func pageEase(t float64) float64 {
	if t <= 0 {
		return 0
	}
	if t >= 1 {
		return 1
	}
	lo, hi := 0.0, 1.0
	for range 20 {
		u := (lo + hi) / 2
		x := 3*(1-u)*(1-u)*u*.22 + 3*(1-u)*u*u*.36 + u*u*u
		if x < t {
			lo = u
		} else {
			hi = u
		}
	}
	u := (lo + hi) / 2
	return 3*(1-u)*(1-u)*u + 3*(1-u)*u*u + u*u*u
}
func (g *Game) drawPageEntry(screen *ebiten.Image) {
	if g.transitionImage == nil {
		return
	}
	progress := pageEase(g.pageElapsed / .28)
	op := &ebiten.DrawImageOptions{Filter: ebiten.FilterLinear}
	offset := 10 * (1 - progress)
	op.GeoM.Translate(0, offset*g.scale)
	op.ColorScale.ScaleAlpha(float32(progress))
	g.clip(screen, g.content).DrawImage(g.transitionImage, op)
	for i := range g.hits {
		h := &g.hits[i]
		if h.r.intersects(g.content) && h.r.y >= g.content.y {
			h.r.y += offset
			h.r.h = min(h.r.h, max(0, g.content.y+g.content.h-h.r.y))
		}
	}
}
