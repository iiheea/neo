// Copyright Jakub Antalik (metal-fx), MIT. Source: bi, Xe, Ea, fn in 2.0.11.
package rainui

import (
	"image"
	"math"
	"math/rand/v2"

	"github.com/hajimehoshi/ebiten/v2"
	"golang.org/x/image/vector"
)

type metalGlow struct {
	index, next                                   int
	appeared, last, clock, opacity, envelope      float64
	wander, wanderTarget, wanderTime              float64
	tweenStart, tweenDuration, tweenFrom, tweenTo float64
	tween                                         bool
	tweenDone                                     bool
	tintFrom, tintTarget                          [3]float64
	tintStart, tintHold                           float64
	hasTint                                       bool
	point, extra                                  metalPoint
	angle                                         float64
	tint                                          [3]float32
	random                                        func() float64
}

func (s *metalGlow) step(now, w, h, r float64, sample func(float64, float64) [3]float64) {
	perimeter := metalPerimeter(w, h, r)
	best, index, current := -1.0, s.index, 0.0
	for k := range 16 {
		p := metalArc(float64(k)/16*perimeter, w, h, r, 1.5, 0)
		c := sample(p.x, p.y)
		lum := .2126*c[0] + .7152*c[1] + .0722*c[2]
		if lum > best {
			best, index = lum, k
		}
		if k == s.index {
			current = lum
		}
	}
	level := .34 + (.85-.34)*smooth((current-.08)/(.32-.08))
	dt := 1.0 / 15
	if s.last > 0 {
		dt = clamp(now-s.last, .0005, .2)
	}
	s.last = now
	s.clock += min(dt, .034)
	begin := func() {
		s.appeared = now
		s.wander, s.wanderTarget, s.wanderTime = 0, 0, 0
		s.tween = true
		s.tweenDone = false
		s.tweenFrom, s.tweenTo, s.tweenDuration, s.tweenStart = 0, 1, .3, s.clock
	}
	if s.tween && s.tweenDone && s.tweenTo == 0 {
		s.index = s.next
		p := metalArc(float64(s.index)/16*perimeter, w, h, r, 1.5, 0)
		c := sample(p.x, p.y)
		s.opacity = .34 + (.85-.34)*smooth((.2126*c[0]+.7152*c[1]+.0722*c[2]-.08)/(.32-.08))
		begin()
	}
	if !s.tween || s.tweenDone {
		if s.appeared == 0 {
			s.index = index
			s.opacity = level
			begin()
		} else if now-s.appeared >= 1.5 && best-current > .05 {
			s.next = index
			s.tween = true
			s.tweenDone = false
			s.tweenFrom, s.tweenTo, s.tweenDuration, s.tweenStart = 1, 0, .45, s.clock
		}
	}
	s.opacity += (level - s.opacity) * (1 - math.Pow(1-.00875, dt/(1.0/15)))
	s.opacity = clamp(s.opacity, 0, 1)
	s.envelope = 1
	if s.tween {
		s.envelope = mix(s.tweenFrom, s.tweenTo, smooth((s.clock-s.tweenStart)/s.tweenDuration))
		if s.clock-s.tweenStart >= s.tweenDuration {
			s.tweenDone = true
		}
	}
	factor := perimeter / metalPerimeter(140, 40, 20)
	s.wanderTime += dt
	if s.wanderTime >= 8 {
		rng := s.random
		if rng == nil {
			rng = rand.Float64
		}
		s.wanderTarget = (rng()*2 - 1) * 15 * factor
		s.wanderTime = 0
	}
	s.wander += (s.wanderTarget - s.wander) * (1 - math.Pow(1-.0075, dt/(1.0/15)))
	arc := float64(s.index)/16*perimeter + s.wander
	s.point = metalArc(arc, w, h, r, 1.5, 0)
	s.extra = metalArc(arc, w, h, r, 1.5, factor)
	a, b := metalArc(arc-.1, w, h, r, 1.5, 0), metalArc(arc+.1, w, h, r, 1.5, 0)
	s.angle = math.Atan2(b.y-a.y, b.x-a.x)
	c := sample(s.point.x, s.point.y)
	if !s.hasTint {
		s.tintFrom, s.tintTarget = c, c
		s.tintStart = now
		s.tintHold = now + 2
		s.hasTint = true
	} else if now-s.tintStart >= .4 && now >= s.tintHold {
		s.tintFrom = s.tintTarget
		s.tintTarget = c
		s.tintStart = now
		s.tintHold = now + 2
	}
	t := clamp((now-s.tintStart)/.4, 0, 1)
	rgb := [3]float64{}
	for i := range 3 {
		rgb[i] = mix(s.tintFrom[i], s.tintTarget[i], t)
	}
	peak := max(rgb[0], rgb[1], rgb[2])
	if peak == 0 {
		peak = 1
	}
	for i := range 3 {
		s.tint[i] = float32(math.Round(255*rgb[i]/peak) / 255)
	}
}

type metalSprite struct {
	used         uint64
	image        *ebiten.Image
	w, h, ax, ay float64
}
type metalSpriteKey struct {
	half, scale, dpr int
	extra            bool
}

// Same three box-blur passes and clamped edge handling as Jr/ti/ei/fn.
func metalBoxBlur(data, tmp []float64, w, h int, sigma float64) {
	if sigma <= .05 {
		return
	}
	base := int(math.Floor(math.Sqrt(4*sigma*sigma + 1)))
	if base%2 == 0 {
		base--
	}
	upper := base + 2
	m := int(math.Round((12*sigma*sigma - 3*float64(base*base) - 12*float64(base) - 9) / (-4*float64(base) - 4)))
	for pass := range 3 {
		box := upper
		if pass < m {
			box = base
		}
		radius := (box - 1) / 2
		weight := 1 / float64(2*radius+1)
		for y := range h {
			sum := 0.0
			for x := -radius; x <= radius; x++ {
				sum += data[y*w+max(0, min(w-1, x))]
			}
			for x := range w {
				tmp[y*w+x] = sum * weight
				sum += data[y*w+min(w-1, x+radius+1)] - data[y*w+max(0, x-radius)]
			}
		}
		for x := range w {
			sum := 0.0
			for y := -radius; y <= radius; y++ {
				sum += tmp[max(0, min(h-1, y))*w+x]
			}
			for y := range h {
				data[y*w+x] = sum * weight
				sum += tmp[min(h-1, y+radius+1)*w+x] - tmp[max(0, y-radius)*w+x]
			}
		}
	}
}

func (g *Game) metalSprite(half, scale float64, extra bool) metalSprite {
	dpr := min(3, g.scale)
	key := metalSpriteKey{int(math.Round(half * 100)), int(math.Round(scale * 100)), int(math.Round(dpr * 100)), extra}
	if s, ok := g.metalSprites[key]; ok {
		g.cacheClock++
		s.used = g.cacheClock
		g.metalSprites[key] = s
		return s
	}
	img, w, h, margin := bakeMetalSprite(half, scale, dpr, extra)
	g.cacheClock++
	s := metalSprite{image: ebiten.NewImageFromImage(img), w: w, h: h, ax: margin, ay: margin, used: g.cacheClock}
	g.cacheBudgetDirty = true
	g.metalSprites[key] = s
	return s
}

func bakeMetalSprite(half, scale, dpr float64, extra bool) (*image.RGBA, float64, float64, float64) {
	layers := [][3]float64{{26.4, 8.4, .385}, {15.6, 4.8, .595}, {7.2, 2.1, .7}, {3, .9, .7}}
	if extra {
		layers = [][3]float64{{4.0 / 3, 2.0 / 3, .85}, {2.0 / 3, 1.35 / 3, 1}}
	}
	margin := 0.0
	for _, l := range layers {
		margin = max(margin, (l[0]/2+3*l[1])*scale)
	}
	margin = math.Ceil(margin) + 1
	w, h := 2*half+2*margin, 2*margin
	pw, ph := int(math.Ceil(w*dpr)), int(math.Ceil(h*dpr))
	data := make([]float64, pw*ph)
	// The layers run sequentially. Every blur element is overwritten from its
	// new mask, and both separable passes fully overwrite their scratch output.
	// Share these temporary arrays within this bake, without retaining them in
	// the cache or changing any floating-point operation or rendered pixel.
	blur := make([]float64, pw*ph)
	tmp := make([]float64, pw*ph)
	mask := image.NewAlpha(image.Rect(0, 0, pw, ph))
	var v vector.Rasterizer
	for i, l := range layers {
		// Reset clears the rasterizer, but its destination still contains
		// the previous glow layer and draw.Over would accumulate it.
		if i != 0 {
			clear(mask.Pix)
		}
		v.Reset(pw, ph)
		r := l[0] * scale / 2
		left, right, cy := (margin-half)*dpr, (margin+half)*dpr, margin*dpr
		rr := r * dpr
		const k = .5522847498307936
		v.MoveTo(float32(left), float32(cy-rr))
		v.LineTo(float32(right), float32(cy-rr))
		v.CubeTo(float32(right+k*rr), float32(cy-rr), float32(right+rr), float32(cy-k*rr), float32(right+rr), float32(cy))
		v.CubeTo(float32(right+rr), float32(cy+k*rr), float32(right+k*rr), float32(cy+rr), float32(right), float32(cy+rr))
		v.LineTo(float32(left), float32(cy+rr))
		v.CubeTo(float32(left-k*rr), float32(cy+rr), float32(left-rr), float32(cy+k*rr), float32(left-rr), float32(cy))
		v.CubeTo(float32(left-rr), float32(cy-k*rr), float32(left-k*rr), float32(cy-rr), float32(left), float32(cy-rr))
		v.ClosePath()
		v.Draw(mask, mask.Bounds(), image.White, image.Point{})
		for i, a := range mask.Pix {
			blur[i] = float64(a) / 255
		}
		metalBoxBlur(blur, tmp, pw, ph, l[1]*scale*dpr)
		for i, a := range blur {
			a *= l[2]
			data[i] += a * (1 - data[i])
		}
	}
	img := image.NewRGBA(image.Rect(0, 0, pw, ph))
	for y := range ph {
		for x := range pw {
			a := data[y*pw+x]
			if extra {
				d := math.Hypot(float64(x)+.5-margin*dpr, float64(y)+.5-margin*dpr) / (13.0 / 3 * scale * dpr)
				fade := 0.0
				if d <= .3 {
					fade = 1
				} else if d <= .65 {
					fade = 1 - (d-.3)/.35*.75
				} else if d < 1 {
					fade = .25 * (1 - (d-.65)/.35)
				}
				a *= fade
			}
			i := (y*pw + x) * 4
			value := uint8(math.Round(clamp(a, 0, 1) * 255))
			img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = value, value, value, value
		}
	}
	return img, w, h, margin
}
