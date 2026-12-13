package rainui

import (
	"fmt"
	"github.com/hajimehoshi/ebiten/v2"
	"image"
	"image/color"
	"math"
)

type segmentMotion struct{ position, target, velocity, elapsed float64 }

func (s *segmentMotion) step(dt float64) bool {
	old := s.position
	if s.position == s.target && s.velocity == 0 {
		return false
	}
	s.elapsed += dt
	s.position, s.velocity = springStep(s.position, s.velocity, s.target, 410, 29, .62, dt)
	if abs(s.position-s.target) < .00005 && abs(s.velocity) < .001 {
		s.position, s.velocity = s.target, 0
	}
	return old != s.position
}
func (s *segmentMotion) to(target float64) {
	if s.target != target {
		s.target = target
		s.elapsed = 0
	}
}
func (g *Game) segmented(dst *ebiten.Image, id string, titles []string, r rect, selected int, action func(int)) {
	s := g.segments[id]
	if s == nil {
		s = &segmentMotion{position: float64(selected), target: float64(selected), elapsed: 1}
		g.segments[id] = s
	}
	s.to(float64(selected))
	pad, size := 4.0, 12.0
	if id != "routing" {
		size = 11.5
	}
	widths := make([]float64, len(titles))
	if id == "nodeStatus" {
		g.nodeToolbarSurface(dst, r, r.h/2, 0, .11)
	} else {
		g.panel(dst, r, r.h/2, white(6.0/255), 28.0/255)
	}
	for i := range widths {
		widths[i] = (r.w - pad*2 - 2) / float64(len(titles))
	}
	xs := make([]float64, len(titles))
	x := r.x + pad + 1
	for i, w := range widths {
		xs[i] = x
		x += w
	}
	i := int(clamp(s.position, 0, float64(len(titles)-1)))
	j := min(i+1, len(titles)-1)
	f := clamp(s.position-float64(i), 0, 1)
	pill := rect{mix(xs[i], xs[j], f), r.y + pad + 1, mix(widths[i], widths[j], f), r.h - 2*pad - 2}
	sx, sy := sliderScale(s.elapsed, false)
	g.lens(dst, scaleRect(pill, sx, sy), pill.h/2, id == "routing")
	for i, title := range titles {
		b := rect{xs[i], r.y + pad + 1, widths[i], r.h - 2*pad - 2}
		c := text2
		if i == selected {
			c = fg
		}
		if g.hovered == fmt.Sprintf("%s-%d", id, i) && i != selected {
			if id == "nodeStatus" {
				g.nodeToolbarSurface(dst, b, b.h/2, .45, .14)
			} else {
				g.panel(dst, b, b.h/2, color.NRGBA{255, 255, 255, 9}, 0)
			}
		}
		g.centerWeight(dst, title, b, size, 600, c)
		g.addHit(fmt.Sprintf("%s-%d", id, i), b, func() { action(i) })
	}
}

// The source uses 460ms cubic-bezier(.2,1.18,.36,1). Preserve its slight
// overshoot, including reversal from the position currently being displayed.
type switchMotion struct {
	value, from, target, elapsed float64
	pending                      bool
	seenBuild                    int
}

func focusEase(t float64) float64 {
	if t <= 0 {
		return 0
	}
	if t >= 1 {
		return 1
	}
	low, high := 0.0, 1.0
	for range 18 {
		u := (low + high) / 2
		x := 3*(1-u)*(1-u)*u*.2 + 3*(1-u)*u*u*.36 + u*u*u
		if x < t {
			low = u
		} else {
			high = u
		}
	}
	u := (low + high) / 2
	return 3*(1-u)*(1-u)*u*1.18 + 3*(1-u)*u*u + u*u*u
}
func (s *switchMotion) step(dt float64) bool {
	old := s.value
	if s.elapsed >= .46 {
		return false
	}
	s.elapsed += dt
	s.value = mix(s.from, s.target, focusEase(s.elapsed/.46))
	if s.elapsed >= .46 {
		s.value = s.target
	}
	return old != s.value
}
func (g *Game) focusSwitch(dst *ebiten.Image, id string, r rect, on bool, action func()) {
	g.focusSwitchState(dst, id, r, on, false, action)
}

// Pending is supplied by an operation owner, never by a fake success timer.
func (g *Game) focusSwitchState(dst *ebiten.Image, id string, r rect, on, pending bool, action func()) {
	s := g.switches[id]
	target := 0.0
	if on {
		target = 1
	}
	if s == nil {
		s = &switchMotion{value: target, from: target, target: target, elapsed: .46}
		g.switches[id] = s
	}
	if s.target != target {
		s.from, s.target, s.elapsed = s.value, target, 0
	}
	s.pending, s.seenBuild = pending, g.baseBuilds
	m := g.control(id)
	press := m.press
	if pending {
		press = 0
	}
	diameter := r.h - 6
	x := 3 + s.value*(r.w-diameter-6)
	backdrop, origin := g.switchSource(dst, r)
	pulse, opacity := 1.0, 1.0
	if pending {
		pulse = mix(.35, 1, .5-.5*math.Cos(g.clock*math.Pi))
		opacity = .86
	}
	g.quadBlend(dst, r, g.switchShader, [4]*ebiten.Image{backdrop}, map[string]any{
		"Size": []float32{float32(r.w * g.scale), float32(r.h * g.scale)}, "Origin": origin,
		"Thumb":     []float32{float32((x - diameter*.05*press) * g.scale), float32((3 + diameter*.04*press) * g.scale)},
		"ThumbSize": []float32{float32(diameter * (1 + .1*press) * g.scale), float32(diameter * (1 - .08*press) * g.scale)}, "Scale": float32(g.scale), "Hover": float32(m.hover),
		"Pulse": float32(pulse), "Opacity": float32(opacity),
	}, ebiten.BlendCopy)
	if !pending {
		g.addHit(id, r, action)
	}
}

// Reuse one small full-resolution buffer across all switches. Copy the painted
// parent before sampling to avoid a texture read/write feedback loop.
func (g *Game) switchSource(dst *ebiten.Image, r rect) (*ebiten.Image, []float32) {
	pad := int(math.Ceil(3*g.scale)) + 1
	x, y := int(math.Floor(r.x*g.scale))-pad, int(math.Floor(r.y*g.scale))-pad
	w, h := int(math.Ceil(r.w*g.scale))+2*pad, int(math.Ceil(r.h*g.scale))+2*pad
	if g.switchBackdrop == nil || g.switchBackdrop.Bounds().Dx() < w || g.switchBackdrop.Bounds().Dy() < h {
		if g.switchBackdrop != nil {
			w, h = max(w, g.switchBackdrop.Bounds().Dx()), max(h, g.switchBackdrop.Bounds().Dy())
			g.switchBackdrop.Dispose()
		}
		g.switchBackdrop = ebiten.NewImage(w, h)
	}
	buffer := g.switchBackdrop
	buffer.Clear()
	copyPart := func(src *ebiten.Image) {
		if src == nil {
			return
		}
		bounds := image.Rect(x, y, x+w, y+h).Intersect(src.Bounds())
		if bounds.Empty() {
			return
		}
		part := src.SubImage(bounds).(*ebiten.Image)
		op := &ebiten.DrawImageOptions{}
		op.GeoM.Translate(float64(bounds.Min.X-x), float64(bounds.Min.Y-y))
		buffer.DrawImage(part, op)
	}
	source := dst
	if g.pagePaintTarget != nil {
		source = g.pagePaintTarget
	}
	if source == g.transitionImage {
		copyPart(g.base)
	}
	copyPart(source)
	return buffer, []float32{float32(r.x*g.scale - float64(x)), float32(r.y*g.scale - float64(y))}
}
