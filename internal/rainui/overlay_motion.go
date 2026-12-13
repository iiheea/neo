package rainui

import "math"

// liquid-app.js openModal/openDiagDrawer/openNodeSheet: the three springs
// use different damping. Reverse from the displayed position and velocity.
type overlayMotion struct {
	value, velocity, target, from, elapsed float64
	kind                                   string
	sheetFromY, sheetFromAlpha             float64
	sheetReady                             bool
}

func (m *overlayMotion) to(target float64) {
	if m.kind == "nodeSheet" {
		if !m.sheetReady || m.value == 0 && target == 1 {
			// openNodeSheet starts at 105% of the sheet's own height and .6
			// opacity. These are separate properties, not a generic 0->1 fade.
			m.sheetFromY, m.sheetFromAlpha = 1.05, .6
		} else {
			m.sheetFromY, m.sheetFromAlpha = m.sheetPose()
		}
		m.sheetReady = true
	}
	m.from, m.target, m.elapsed = m.value, target, 0
}

func (m *overlayMotion) sheetPose() (y, opacity float64) {
	if !m.sheetReady {
		return 1.05, .6
	}
	if m.target == 0 {
		p := 1.0
		if m.from != 0 {
			p = 1 - m.value/m.from
		}
		return mix(m.sheetFromY, 1.12, p), clamp(mix(m.sheetFromAlpha, 0, p), 0, 1)
	}
	p := 1.0
	if m.from != 1 {
		p = (m.value - m.from) / (1 - m.from)
	}
	return mix(m.sheetFromY, 0, p), clamp(mix(m.sheetFromAlpha, 1, p), 0, 1)
}

type overlayPose struct{ x, y, scale, opacity float64 }

func (g *Game) overlayPose() overlayPose {
	p := g.modalAnim.value
	pose := overlayPose{scale: mix(.93, 1, p), opacity: clamp(p, 0, 1)}
	if g.modalAnim.target == 0 {
		pose.scale = mix(.94, 1, p)
	}
	switch g.lastModal {
	case "nodeSheet":
		y, opacity := g.modalAnim.sheetPose()
		pose.scale, pose.opacity = 1, opacity
		pose.y = g.nodeSheetBounds.h * y
	case "diagnostics":
		pose.scale = 1
		pose.x = (min(560, g.w-40) + 40) * (1 - p)
	}
	return pose
}

func scaleRectAtWindow(r rect, scale, w, h float64) rect {
	return rect{r.x*scale + w*(1-scale)/2, r.y*scale + h*(1-scale)/2, r.w * scale, r.h * scale}
}
func (m *overlayMotion) step(dt float64) {
	if m.value == m.target && m.velocity == 0 {
		return
	}
	m.elapsed += dt
	if m.target == 0 {
		duration := .16
		if m.kind == "diagnostics" {
			duration = .24
		}
		if m.kind == "nodeSheet" {
			duration = .22
		}
		p := clamp(m.elapsed/duration, 0, 1)
		m.value = m.from * (1 - cssEaseIn(p))
		m.velocity = 0
		if p == 1 {
			m.value = 0
		}
		return
	}
	k, c := 420.0, 30.0
	if m.kind == "diagnostics" {
		k, c = 360, 32
	}
	if m.kind == "nodeSheet" {
		k, c = 360, 30
	}
	m.value, m.velocity = springStep(m.value, m.velocity, 1, k, c, 1, dt)
	if math.Abs(m.value-1) < .00005 && math.Abs(m.velocity) < .001 {
		m.value, m.velocity = 1, 0
	}
}
func springStep(x, v, target, k, c, mass, dt float64) (float64, float64) {
	a := c / (2 * mass)
	w := math.Sqrt(k/mass - a*a)
	d := x - target
	b := (v + a*d) / w
	e := math.Exp(-a * dt)
	cs, sn := math.Cos(w*dt), math.Sin(w*dt)
	y := e * (d*cs + b*sn)
	v = e * ((-a*d+w*b)*cs + (-a*b-w*d)*sn)
	return target + y, v
}
func cssEaseIn(t float64) float64 {
	lo, hi := 0.0, 1.0
	for range 20 {
		u := (lo + hi) / 2
		x := 3*(1-u)*(1-u)*u*.42 + 3*(1-u)*u*u + u*u*u
		if x < t {
			lo = u
		} else {
			hi = u
		}
	}
	u := (lo + hi) / 2
	return 3*(1-u)*u*u + u*u*u
}
