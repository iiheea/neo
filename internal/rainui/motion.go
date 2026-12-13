package rainui

import (
	"math"
	"math/rand/v2"
)

func clamp(v, a, b float64) float64 { return max(a, min(b, v)) }
func mix(a, b, t float64) float64   { return a + (b-a)*t }
func smooth(t float64) float64      { t = clamp(t, 0, 1); return t * t * (3 - 2*t) }

// Reversing a disclosure starts from its current height and progress.
type disclosure struct{ value, from, target, elapsed, duration float64 }

func (d *disclosure) toggle() { d.to(1 - d.target) }
func (d *disclosure) to(v float64) {
	d.from, d.target, d.elapsed = d.value, v, 0
	d.duration = max(.140, .440*max(.35, math.Abs(v-d.value)))
}
func (d *disclosure) step(dt float64) {
	if d.value == d.target {
		return
	}
	d.elapsed += dt
	d.value = mix(d.from, d.target, smooth(d.elapsed/d.duration))
	if d.elapsed >= d.duration {
		d.value = d.target
	}
}

// ThinkingOrb motion port. Original dissolve-ui, MIT, Copyright 2026 Rayan Selmi.
// The sphere has 180 Fibonacci particles; hit testing is independent of padding.
type point3 struct{ x, y, z float64 }

// The shipped core stores these values in Float32Array between operations.
// Keep that rounding boundary, while evaluating JS arithmetic as float64.
func sourceFloat(v float64) float64 { return float64(float32(v)) }
func sourcePoint(p point3) point3 {
	return point3{sourceFloat(p.x), sourceFloat(p.y), sourceFloat(p.z)}
}

type particle struct {
	seed, from, current  point3
	check                point3
	r1, r2, fallX, fallY float64
	dx, dy, vx, vy       float64
}
type orb struct {
	dots                    [180]particle
	state                   string
	clock, changed, pressed float64
	ok, bad                 calmTween
	paintOK, paintBad       float64
	paintAfterTween         bool
}

type calmTween struct{ value, from, target, elapsed, duration, started float64 }

func (t *calmTween) toAt(target, duration, now float64) { t.to(target, duration); t.started = now }
func (t *calmTween) stepAt(now float64) {
	if t.value == t.target {
		return
	}
	t.elapsed = max(0, now-t.started)
	t.value = mix(t.from, t.target, calm(t.elapsed/t.duration))
	if t.elapsed >= t.duration {
		t.value = t.target
	}
}

func (t *calmTween) to(target, duration float64) {
	t.from, t.target, t.elapsed, t.duration = t.value, target, 0, duration
}
func (t *calmTween) step(dt float64) {
	if t.value == t.target {
		return
	}
	t.elapsed += dt
	t.value = mix(t.from, t.target, calm(t.elapsed/t.duration))
	if t.elapsed >= t.duration {
		t.value = t.target
	}
}

func newOrb() *orb {
	// Source t0 starts at -1e9: the initial idle sphere rotates immediately,
	// without an unsolicited staggered morph from the seed positions.
	o := &orb{state: "idle", pressed: -100, changed: -1e6}
	ga := math.Pi * (3 - math.Sqrt(5))
	a, b, c := point3{-.52, .02, 0}, point3{-.16, .38, 0}, point3{.56, -.36, 0}
	l1, l2 := math.Hypot(b.x-a.x, b.y-a.y), math.Hypot(c.x-b.x, c.y-b.y)
	for i := range o.dots {
		y := 1 - (float64(i)+.5)/180*2
		r := math.Sqrt(1 - y*y)
		azimuth := float64(i) * ga
		p := sourcePoint(point3{math.Cos(azimuth) * r, y, math.Sin(azimuth) * r})
		r1, r2 := sourceFloat(rand.Float64()), sourceFloat(rand.Float64())
		from, to, length := a, b, l1
		distance := (float64(i) + .5) / 180 * (l1 + l2)
		if distance > l1 {
			distance -= l1
			from, to, length = b, c, l2
		}
		u, jitter := distance/length, (r1-.5)*.11
		check := sourcePoint(point3{mix(from.x, to.x, u) - (to.y-from.y)/length*jitter, mix(from.y, to.y, u) + (to.x-from.x)/length*jitter, (r2 - .5) * .5})
		o.dots[i] = particle{seed: p, from: p, current: p, check: check, r1: r1, r2: r2}
	}
	return o
}
func (o *orb) set(state string) {
	if state == o.state && state != "error" {
		return
	}
	o.state = state
	o.paintAfterTween = false
	o.changed = o.clock
	for i := range o.dots {
		o.dots[i].from = o.dots[i].current
		if state == "error" {
			o.dots[i].fallX = sourceFloat((o.dots[i].r1 - .5) * .7)
			o.dots[i].fallY = sourceFloat(-o.dots[i].r2 * .6)
		}
	}
	if state == "done" {
		o.ok.toAt(1, .6, o.clock)
	} else {
		o.ok.toAt(0, .6, o.clock)
	}
	if state == "error" {
		o.bad.toAt(1, .15, o.clock)
	} else {
		o.bad.toAt(0, .5, o.clock)
	}
}
func calm(t float64) float64 {
	// Same Newton solve and fallback as the source kit's bezier(), including
	// its stopping thresholds. A different solver changes every morph frame.
	if t <= 0 {
		return 0
	}
	if t >= 1 {
		return 1
	}
	cx, cy := 3*.32, 3*.72
	bx, by := 3*(0-.32)-cx, 3*(1-.72)-cy
	ax, ay := 1-cx-bx, 1-cy-by
	x := func(u float64) float64 { return ((ax*u+bx)*u + cx) * u }
	dx := func(u float64) float64 { return (3*ax*u+2*bx)*u + cx }
	u := t
	for range 8 {
		e, d := x(u)-t, dx(u)
		if math.Abs(e) < 1e-6 || math.Abs(d) < 1e-6 {
			break
		}
		u -= e / d
	}
	if u < 0 || u > 1 || math.Abs(x(u)-t) > 1e-4 {
		lo, hi := 0.0, 1.0
		u = t
		for range 40 {
			if x(u) < t {
				lo = u
			} else {
				hi = u
			}
			u = (lo + hi) / 2
		}
	}
	return ((ay*u+by)*u + cy) * u
}
func (o *orb) target(i int, millis float64) point3 {
	p := o.dots[i].seed
	switch o.state {
	case "thinking":
		ring := i % 3
		k := float64(i / 3)
		a := k/60*(2*math.Pi) + millis*[]float64{.0021, -.0016, .0012}[ring]
		tilt := []float64{0, 1.05, -1.05}[ring]
		x, z := math.Cos(a)*.95, math.Sin(a)*.95
		y := -z * math.Sin(.45)
		return point3{x*math.Cos(tilt) - y*math.Sin(tilt), x*math.Sin(tilt) + y*math.Cos(tilt), z * math.Cos(.45)}
	case "done":
		return o.dots[i].check
	}
	a := millis * .0004
	breath := .98 + .02*math.Sin(millis/2400*(2*math.Pi))
	// The source multiplies all three coordinates by breath before rotation.
	// Reassociating these products can flip float32 oval bounds later.
	px, py, pz := p.x*breath, p.y*breath, p.z*breath
	x, z := px*math.Cos(a)+pz*math.Sin(a), -px*math.Sin(a)+pz*math.Cos(a)
	return point3{x, py*math.Cos(.3) - z*math.Sin(.3), py*math.Sin(.3) + z*math.Cos(.3)}
}
func (o *orb) step(dt, px, py float64, hover bool) {
	o.stepAt((o.clock+dt)*1000, dt, px, py, hover)
}

// A reference capture supplies only its source timestamps, never its positions.
// Keep milliseconds through the same operations as the shipped JS formulas.
func (o *orb) stepAt(millis, dt, px, py float64, hover bool) {
	dt = min(dt, .05)
	o.clock = millis / 1000
	// The source draw callback is scheduled before its color-tween callbacks.
	// Coordinates use the current timestamp; paint uses the previously delivered
	// tween values. Preserve that order rather than advancing color one frame.
	o.paintOK, o.paintBad = o.ok.value, o.bad.value
	o.ok.stepAt(o.clock)
	o.bad.stepAt(o.clock)
	if o.state == "error" && o.clock-o.changed >= .9-1e-9 {
		o.set("idle")
		// Auto-recovery schedules its tweens inside draw(), before the next
		// draw callback. External changes schedule them after the queued draw.
		o.paintAfterTween = true
	}
	if o.paintAfterTween {
		o.paintOK, o.paintBad = o.ok.value, o.bad.value
	}
	for i := range o.dots {
		p := &o.dots[i]
		if o.state == "error" {
			p.fallY = sourceFloat(p.fallY + 4.2*dt)
			p.current.x = sourceFloat(p.current.x + p.fallX*dt)
			p.current.y = sourceFloat(p.current.y + p.fallY*dt)
			if p.current.y > 1.05 {
				p.current.y = sourceFloat(1.05)
				p.fallY = sourceFloat(p.fallY * -.28)
				p.fallX = sourceFloat(p.fallX * .7)
			}
		} else {
			target := sourcePoint(o.target(i, millis))
			t := calm((millis - o.changed*1000 - float64(i)*1.5) / 600)
			p.current = sourcePoint(point3{mix(p.from.x, target.x, t), mix(p.from.y, target.y, t), mix(p.from.z, target.z, t)})
		}
		tx, ty := 0.0, 0.0
		x, y := p.current.x*29.6, p.current.y*29.6
		if hover && o.state == "idle" {
			dx, dy := x-px, y-py
			dist := math.Hypot(dx, dy)
			if dist < 40 && dist > .01 {
				tx = dx / dist * (40 - dist) * .8
				ty = dy / dist * (40 - dist) * .8
			}
		}
		p.vx = sourceFloat(p.vx + (260*(tx-p.dx)-22*p.vx)*dt)
		p.vy = sourceFloat(p.vy + (260*(ty-p.dy)-22*p.vy)*dt)
		p.dx = sourceFloat(p.dx + p.vx*dt)
		p.dy = sourceFloat(p.dy + p.vy*dt)
	}
}
