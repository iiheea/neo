// Copyright Jakub Antalik (metal-fx), MIT. Native port of Bs/useMetalBend
// and Ce in metal-fx 2.0.11. Keep source constants and integration order.
package rainui

import "math"

type metalPoint struct{ x, y float64 }

type metalBend struct {
	px, py, lastX, lastY, velocityX, velocityY float64
	targetX, targetY, x, y, vx, vy             float64
	liquidTarget, liquid, liquidV, fade        float64
	nt, u, radial                              float64
	inside, hasPointer, pressed                bool
	pointerElapsed                             float64
}

func (b *metalBend) step(dt float64, bounds rect, px, py float64, active, pressed bool) {
	dt = clamp(dt, .001, .032)
	if b.hasPointer {
		b.pointerElapsed += dt
	}
	if active {
		if b.hasPointer && (px != b.lastX || py != b.lastY) {
			elapsed := max(.004, b.pointerElapsed)
			a := 1 - math.Exp(-elapsed/.04)
			b.velocityX += ((px-b.lastX)/elapsed - b.velocityX) * a
			b.velocityY += ((py-b.lastY)/elapsed - b.velocityY) * a
		}
		if !b.hasPointer || px != b.lastX || py != b.lastY {
			b.pointerElapsed = 0
		}
		b.lastX, b.lastY = px, py
	}
	b.hasPointer = active
	fx, fy, liquidWeight := 0.0, 0.0, 0.0
	wasInside := b.inside
	b.inside = false
	if active {
		x, y := px-bounds.x, py-bounds.y
		dx, dy := x-bounds.w/2, y-bounds.h/2
		distance := math.Hypot(dx, dy)
		core, reach := min(bounds.w, bounds.h)/2, max(bounds.w, bounds.h)/2+36
		b.inside = distance < reach
		liquidWeight = smooth(max(0, 1-math.Abs(distance-core)/8))
		if b.inside {
			if !wasInside {
				b.px, b.py = x, y
			}
			a := 1 - math.Pow(1-.32, dt*60)
			b.px += (x - b.px) * a
			b.py += (y - b.py) * a
			falloff := 1 - max(0, (distance-(reach-36))/36)
			fx, fy = b.velocityX*.006*falloff, b.velocityY*.006*falloff
			nx, ny := 0.0, 0.0
			if distance > 1e-3 {
				nx, ny = dx/distance, dy/distance
			}
			if depth := core - distance; depth > 0 {
				fx -= nx * depth * .55
				fy -= ny * depth * .55
			} else {
				edge := max(0, 1-(-depth)/36)
				pull := (-depth) * .49 * smooth(edge)
				fx += nx * pull
				fy += ny * pull
			}
			if length := math.Hypot(fx, fy); length > 9 {
				fx *= 9 / length
				fy *= 9 / length
			}
		}
	}
	b.velocityX *= math.Exp(-dt * 12)
	b.velocityY *= math.Exp(-dt * 12)
	a := 1 - math.Exp(-dt/.14)
	b.targetX += (fx - b.targetX) * a
	b.targetY += (fy - b.targetY) * a
	b.vx += (-260*(b.x-b.targetX) - 13*b.vx) * dt
	b.vy += (-260*(b.y-b.targetY) - 13*b.vy) * dt
	b.x += b.vx * dt
	b.y += b.vy * dt
	press, liquid := 0.0, 0.0
	if b.inside {
		liquid = 7.5 * liquidWeight
		if pressed {
			press = 5
			liquid += 7.5 * .5
		}
	}
	b.liquidTarget += (liquid - b.liquidTarget) * a
	b.liquidV += (-53*(b.liquid-b.liquidTarget) - 9*b.liquidV) * dt
	b.liquid += b.liquidV * dt
	to, tau := 0.0, .35/3
	if b.inside {
		to, tau = 1, .2/3
	}
	b.fade += (to - b.fade) * (1 - math.Exp(-dt/tau))
	if !b.inside && b.fade < .002 {
		b.fade = 0
	}
	if !b.inside && b.fade == 0 && math.Hypot(b.x, b.y) < .05 && math.Hypot(b.vx, b.vy) < 1 && math.Abs(b.liquid) < .05 {
		b.x, b.y, b.vx, b.vy, b.liquid, b.liquidV, b.targetX, b.targetY, b.liquidTarget = 0, 0, 0, 0, 0, 0, 0, 0, 0
	}
	nx, ny := bounds.w/2-b.px, bounds.h/2-b.py
	d := math.Hypot(nx, ny)
	if d == 0 {
		d = 1
	}
	weight := .74 * b.fade
	b.nt = (b.x + nx/d*press) * weight
	b.u = (b.y + ny/d*press) * weight
	b.radial = b.liquid / 10 * weight
}

func (b *metalBend) point(x, y float64) metalPoint {
	dx, dy := x-b.px, y-b.py
	d2 := dx*dx + dy*dy
	a, c := math.Exp(-d2/(2*13*13)), math.Exp(-d2/(2*10*10))
	return metalPoint{x + b.nt*a + dx*b.radial*c, y + b.u*a + dy*b.radial*c}
}

// Ce: straight segments every 1.5 CSS px and exactly 14 samples per corner.
func metalOutline(x, y, w, h, r float64) []metalPoint {
	r = clamp(r, 0, min(w, h)/2)
	points := make([]metalPoint, 0, int(2*(w+h)/1.5)+68)
	line := func(ax, ay, bx, by float64) {
		n := max(1, int(math.Ceil(math.Hypot(bx-ax, by-ay)/1.5)))
		for i := range n {
			t := float64(i) / float64(n)
			points = append(points, metalPoint{mix(ax, bx, t), mix(ay, by, t)})
		}
	}
	arc := func(cx, cy, a, b float64) {
		for i := 0; i <= 14; i++ {
			t := mix(a, b, float64(i)/14)
			points = append(points, metalPoint{cx + r*math.Cos(t), cy + r*math.Sin(t)})
		}
	}
	line(x+r, y, x+w-r, y)
	arc(x+w-r, y+r, -math.Pi/2, 0)
	line(x+w, y+r, x+w, y+h-r)
	arc(x+w-r, y+h-r, 0, math.Pi/2)
	line(x+w-r, y+h, x+r, y+h)
	arc(x+r, y+h-r, math.Pi/2, math.Pi)
	line(x, y+h-r, x, y+r)
	arc(x+r, y+r, math.Pi, 1.5*math.Pi)
	return points
}

func metalPerimeter(w, h, r float64) float64 { return 2*max(0, w-2*r) + 2*max(0, h-2*r) + 2*math.Pi*r }

// Xe in the original engine. Arc positions use the OUTER perimeter while the
// selected point is moved inward/outward; do not rescale the arc per inset.
func metalArc(arc, w, h, r, inset, outward float64) metalPoint {
	r = clamp(r, 0, min(w, h)/2)
	horizontal, vertical := max(0, w-2*r), max(0, h-2*r)
	quarter := math.Pi * r / 2
	total := 2*(horizontal+vertical) + 4*quarter
	arc = math.Mod(math.Mod(arc, total)+total, total)
	radius := max(0, r-inset+outward)
	if arc < horizontal {
		return metalPoint{r + arc, inset - outward}
	}
	arc -= horizontal
	if arc < quarter {
		a := -math.Pi/2 + arc/quarter*math.Pi/2
		return metalPoint{w - r + radius*math.Cos(a), r + radius*math.Sin(a)}
	}
	arc -= quarter
	if arc < vertical {
		return metalPoint{w - inset + outward, r + arc}
	}
	arc -= vertical
	if arc < quarter {
		a := arc / quarter * math.Pi / 2
		return metalPoint{w - r + radius*math.Cos(a), h - r + radius*math.Sin(a)}
	}
	arc -= quarter
	if arc < horizontal {
		return metalPoint{w - r - arc, h - inset + outward}
	}
	arc -= horizontal
	if arc < quarter {
		a := math.Pi/2 + arc/quarter*math.Pi/2
		return metalPoint{r + radius*math.Cos(a), h - r + radius*math.Sin(a)}
	}
	arc -= quarter
	if arc < vertical {
		return metalPoint{inset - outward, h - r - arc}
	}
	arc -= vertical
	a := math.Pi + arc/quarter*math.Pi/2
	return metalPoint{r + radius*math.Cos(a), r + radius*math.Sin(a)}
}
