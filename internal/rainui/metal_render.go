// Copyright Jakub Antalik (metal-fx), MIT. Go/GPU composition of the original
// ring, independently clipped glow sprites and article reflection layers.
package rainui

import (
	"image"
	"math"

	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/vector"
)

type metalBuffers struct {
	used                                                                                   uint64
	mask, inner, glowInner, ring, glow, glowScratch, reflection, reflectionScratch, stroke *ebiten.Image
	w, h, rw, rh                                                                           int
	reflectionOwners                                                                       [3]*ebiten.Image
	maskKey                                                                                [4]float64
	staticMask                                                                             bool
}

func (g *Game) disposeMetal() {
	for _, b := range g.metalBufferCache {
		for _, img := range []*ebiten.Image{b.mask, b.inner, b.glowInner, b.ring, b.glow, b.glowScratch, b.reflectionOwners[0], b.reflectionOwners[1], b.reflectionOwners[2]} {
			if img != nil {
				img.Dispose()
			}
		}
	}
	for _, sprite := range g.metalSprites {
		sprite.image.Dispose()
	}
	clear(g.metalBufferCache)
	clear(g.metalSprites)
	g.metalBuffers = nil
}

func (b *metalBuffers) size(w, h int) {
	if b.w == w && b.h == h {
		return
	}
	for _, img := range []*ebiten.Image{b.mask, b.inner, b.glowInner, b.ring, b.glow, b.glowScratch} {
		if img != nil {
			img.Dispose()
		}
	}
	b.w, b.h = w, h
	b.mask = ebiten.NewImage(w, h)
	b.inner = ebiten.NewImage(w, h)
	b.ring = ebiten.NewImage(w, h)
	b.glowInner = ebiten.NewImage(w, h)
	b.glow = ebiten.NewImage(w, h)
	b.glowScratch = ebiten.NewImage(w, h)
}
func (b *metalBuffers) reflectionSize(w, h int) {
	if b.rw == w && b.rh == h {
		return
	}
	owner := b.reflectionOwners[0]
	if owner == nil || owner.Bounds().Dx() < w || owner.Bounds().Dy() < h {
		for _, img := range b.reflectionOwners {
			if img != nil {
				img.Dispose()
			}
		}
		// Disclosure changes height continuously. Reserve the next 64px block,
		// then crop views without reallocating GPU storage on each frame.
		cw, ch := (w+63)/64*64, (h+63)/64*64
		for i := range b.reflectionOwners {
			b.reflectionOwners[i] = ebiten.NewImage(cw, ch)
		}
	}
	b.rw, b.rh = w, h
	view := image.Rect(0, 0, w, h)
	b.reflection = b.reflectionOwners[0].SubImage(view).(*ebiten.Image)
	b.reflectionScratch = b.reflectionOwners[1].SubImage(view).(*ebiten.Image)
	b.stroke = b.reflectionOwners[2].SubImage(view).(*ebiten.Image)
}

func appendMetalPath(path *vector.Path, points []metalPoint, bend *metalBend, scale, margin float64) {
	for i, p := range points {
		if bend != nil {
			p = bend.point(p.x, p.y)
		}
		x, y := float32((p.x+margin)*scale), float32((p.y+margin)*scale)
		if i == 0 {
			path.MoveTo(x, y)
		} else {
			path.LineTo(x, y)
		}
	}
	path.Close()
}

func (g *Game) metalMasks(w, h, r float64, bend *metalBend) {
	const margin = 40.0 // Original glow sprite margin, also exceeds Bend overscan 25.
	key := [2]int{int(math.Ceil((w + 2*margin) * g.scale)), int(math.Ceil((h + 2*margin) * g.scale))}
	if g.metalBufferCache == nil {
		g.metalBufferCache = map[[2]int]*metalBuffers{}
	}
	b := g.metalBufferCache[key]
	if b == nil {
		g.cacheBudgetDirty = true
		b = &metalBuffers{}
		b.size(key[0], key[1])
		g.metalBufferCache[key] = b
	}
	g.cacheClock++
	b.used = g.cacheClock
	g.metalBuffers = b
	maskKey := [4]float64{w, h, r, g.scale}
	if bend != nil && bend.nt == 0 && bend.u == 0 && bend.radial == 0 {
		bend = nil
	}
	if bend == nil && b.staticMask && b.maskKey == maskKey {
		return
	}
	b.maskKey, b.staticMask = maskKey, bend == nil
	b.mask.Clear()
	b.inner.Clear()
	b.glowInner.Clear()
	var outer, inner, glowInner vector.Path
	appendMetalPath(&outer, metalOutline(0, 0, w, h, r), bend, g.scale, margin)
	appendMetalPath(&inner, metalOutline(1.15, 1.15, w-2.3, h-2.3, max(0, r-1.15)), bend, g.scale, margin)
	vector.FillPath(b.mask, &outer, nil, &vector.DrawPathOptions{AntiAlias: true})
	vector.FillPath(b.inner, &inner, nil, &vector.DrawPathOptions{AntiAlias: true})
	appendMetalPath(&glowInner, metalOutline(1, 1, w-2, h-2, max(0, r-1)), bend, g.scale, margin)
	vector.FillPath(b.glowInner, &glowInner, nil, &vector.DrawPathOptions{AntiAlias: true})
}

func (g *Game) updateMaterialSamples() {
	// The original vr() reads the 96x96 shared surface every 1500ms, not per
	// instance/frame. Preserve that cadence; all glows share the same data.
	if g.metalSampled && g.decorativeTime()-g.metalSampleAt < 1.5 {
		return
	}
	g.material.ReadPixels(g.metalPixels[:])
	g.metalSampleReadbacks++
	g.metalSampleAt = g.decorativeTime()
	g.metalSampled = true
}

type metalSampleColor struct {
	revision uint64
	position uint32
	color    [3]float64
}

func (g *Game) sampleMetal(w, h, shaderScale, x, y float64) [3]float64 {
	spanX, spanY := min(1, w/140/shaderScale), min(1, h/40/shaderScale)
	px := int(math.Round((.5 + (x/w-.5)*spanX) * 96))
	// ln rounds the bottom-up WebGL sample before indexing. ReadPixels here
	// is top-down, so flip that rounded coordinate rather than rounding twice.
	py := 95 - int(math.Round(95-(.5+(y/h-.5)*spanY)*96))
	if px < -2 || px > 97 || py < -2 || py > 97 {
		return [3]float64{}
	}
	// A shared readback changes only every 1.5s. Cache the exact original
	// floating-point average by its rounded sample position, not by animation
	// time or glow identity. Fixed-size direct mapping keeps memory bounded;
	// collisions simply recompute the same value without changing the result.
	position := uint32(px+3) | uint32(py+3)<<7
	entry := &g.metalSampleColors[(position*2654435761)>>25]
	if entry.revision == g.metalSampleReadbacks && entry.position == position {
		return entry.color
	}
	c := [3]float64{}
	count := 0.0
	for sy := max(0, py-2); sy < min(96, py+3); sy++ {
		for sx := max(0, px-2); sx < min(96, px+3); sx++ {
			i := (sy*96 + sx) * 4
			for j := range 3 {
				c[j] += float64(g.metalPixels[i+j]) / 255
			}
			count++
		}
	}
	if count > 0 {
		for j := range 3 {
			c[j] /= count
		}
	}
	*entry = metalSampleColor{revision: g.metalSampleReadbacks, position: position, color: c}
	return c
}

func (g *Game) metalRing(dst *ebiten.Image, scene *subScene, r rect, reveal float64) {
	const margin = 40.0
	scene.updateBounds = r
	var bend *metalBend
	if scene.value == 1 {
		bend = &scene.bend
	}
	g.metalMasks(r.w, r.h, r.h/2, bend)
	b := g.metalBuffers
	b.ring.Clear()
	g.updateMaterialSamples()
	scene.ringGlow.step(g.decorativeTime()*ambientMotionSpeed, r.w, r.h, r.h/2, func(x, y float64) [3]float64 { return g.sampleMetal(r.w, r.h, 1.6, x, y) })
	g.drawMetalRingImage(b.ring, r.w, r.h, .72*reveal, 1)
	op := &ebiten.DrawImageOptions{}
	op.GeoM.Translate((r.x-margin)*g.scale, (r.y-margin)*g.scale)
	dst.DrawImage(b.ring, op)
	// Original ::after hairline is independent of the liquid material.
	if bend == nil {
		g.subscriptionPanel(dst, r, r.h/2, []float32{1, 1, 1, 0}, []float32{1, 1, 1, float32(.1 * reveal)})
	}
	if bend != nil {
		b.glowScratch.Clear()
		b.glowScratch.DrawRectShader(b.w, b.h, g.metalEffectShader, &ebiten.DrawRectShaderOptions{Images: [4]*ebiten.Image{b.mask, b.glowInner}, Uniforms: map[string]any{"Mode": float32(3), "Opacity": float32(.1 * reveal)}})
		dst.DrawImage(b.glowScratch, op)
	}
	g.metalGlowPass(dst, &scene.ringGlow, r, .72*reveal, bend)
}

func (g *Game) drawMetalRingImage(dst *ebiten.Image, w, h, opacity, outerClip float64) {
	b := g.metalBuffers
	g.quad(dst, rect{0, 0, float64(b.w) / g.scale, float64(b.h) / g.scale}, g.metalEffectShader, [4]*ebiten.Image{b.mask, b.inner, g.material}, map[string]any{
		"Mode": float32(0), "Size": []float32{float32(w * g.scale), float32(h * g.scale)}, "Margin": float32(40 * g.scale),
		"Span":    []float32{float32(min(1, math.Round(w)/140/1.6)), float32(min(1, math.Round(h)/40/1.6))},
		"Opacity": float32(opacity), "OuterClip": float32(outerClip),
	})
}

func (g *Game) metalGlowPass(dst *ebiten.Image, glow *metalGlow, r rect, gain float64, bend *metalBend) {
	const margin = 40.0
	b := g.metalBuffers
	b.glow.Clear()
	factor := metalPerimeter(r.w, r.h, r.h/2) / metalPerimeter(140, 40, 20)
	point, extra := glow.point, glow.extra
	if bend != nil {
		point = bend.point(point.x, point.y)
		extra = bend.point(extra.x, extra.y)
	}
	for i, part := range []struct {
		p             metalPoint
		half, opacity float64
		extra         bool
	}{
		{point, max(1, 7.8*factor), min(1, glow.opacity*2*gain), false},
		{extra, max(.6, 9.13952/3*factor), min(1, glow.opacity*3.51*gain), true},
	} {
		sprite := g.metalSprite(part.half, 1, part.extra)
		op := &ebiten.DrawImageOptions{Filter: ebiten.FilterLinear}
		op.GeoM.Scale(sprite.w/float64(sprite.image.Bounds().Dx()), sprite.h/float64(sprite.image.Bounds().Dy()))
		op.GeoM.Translate(-sprite.ax, -sprite.ay)
		op.GeoM.Rotate(glow.angle)
		op.GeoM.Translate(part.p.x+margin, part.p.y+margin)
		op.GeoM.Scale(g.scale, g.scale)
		if i == 0 {
			op.ColorScale.Scale(glow.tint[0], glow.tint[1], glow.tint[2], 1)
			op.ColorScale.ScaleAlpha(float32(part.opacity))
		} else {
			op.ColorScale.ScaleAlpha(float32(part.opacity))
		}
		b.glow.DrawImage(sprite.image, op)
	}
	b.glowScratch.Clear()
	// wi clips half-strength light to the outside and full-strength to the
	// 1px edge band, independently of the ring's 1.15px material thickness.
	b.glowScratch.DrawRectShader(b.w, b.h, g.metalEffectShader, &ebiten.DrawRectShaderOptions{Images: [4]*ebiten.Image{b.mask, b.glowInner, b.glow}, Uniforms: map[string]any{"Mode": float32(1), "Opacity": float32(.7 * glow.envelope)}})
	op := &ebiten.DrawImageOptions{}
	op.GeoM.Translate((r.x-margin)*g.scale, (r.y-margin)*g.scale)
	dst.DrawImage(b.glowScratch, op)
}

func boolFloat(v bool) float64 {
	if v {
		return 1
	}
	return 0
}

func (g *Game) metalBadgeGlow(dst *ebiten.Image, glow *metalGlow, r rect) {
	g.metalMasks(r.w, r.h, r.h/2, nil)
	g.updateMaterialSamples()
	// MetalBadge sizes its child to .94 but leaves MetalFx scale at 1.
	glow.step(g.decorativeTime()*ambientMotionSpeed, r.w, r.h, r.h/2, func(x, y float64) [3]float64 { return g.sampleMetal(r.w, r.h, 1.6, x, y) })
	g.metalGlowPass(dst, glow, r, .58*.52, nil)
}

func (g *Game) subscriptionReflection(dst *ebiten.Image, scene *subScene, box rect, reveal float64) {
	r := scene.updateBounds
	if r.w <= 0 || reveal <= 0 {
		return
	}
	// za: only the update ring is the reflection source, never its text, glow,
	// wallpaper or article backdrop. It projects to both axes for a child.
	var bend *metalBend
	if scene.value == 1 {
		bend = &scene.bend
	}
	g.metalMasks(r.w, r.h, r.h/2, bend)
	b := g.metalBuffers
	b.ring.Clear()
	clip := 1.0
	if bend != nil {
		clip = 0
	}
	g.drawMetalRingImage(b.ring, r.w, r.h, .72*reveal, clip)
	w, h := int(math.Round(box.w*g.scale)), int(math.Round(box.h*g.scale))
	before := b.bytes()
	b.reflectionSize(w, h)
	if b.bytes() != before {
		g.cacheBudgetDirty = true
	}
	b.reflection.Clear()
	b.stroke.Clear()
	for mode := range 2 {
		target := b.reflection
		if mode == 1 {
			target = b.stroke
		}
		g.quad(target, rect{0, 0, float64(w) / g.scale, float64(h) / g.scale}, g.reflectionShader, [4]*ebiten.Image{b.ring}, map[string]any{
			"Size": []float32{float32(w), float32(h)}, "Scale": float32(g.scale), "Radius": float32(25 * g.scale), "Mode": float32(mode),
			"Anchor":       []float32{float32((r.x - box.x) * g.scale), float32((r.y - box.y) * g.scale), float32(r.w * g.scale), float32(r.h * g.scale)},
			"SourceMargin": float32(40 * g.scale), "Strength": float32(.12),
			"Pointer": []float32{float32((g.mouseX - box.x) * g.scale), float32((g.mouseY - box.y) * g.scale)}, "PointerActive": float32(boolFloat(g.pointerActive)),
		})
	}
	b.reflectionScratch.Clear()
	b.reflectionScratch.DrawRectShader(w, h, g.blurShader, &ebiten.DrawRectShaderOptions{Images: [4]*ebiten.Image{b.reflection}, Uniforms: map[string]any{"Direction": []float32{1, 0}, "Sigma": float32(4 * g.scale)}})
	b.reflection.Clear()
	b.reflection.DrawRectShader(w, h, g.blurShader, &ebiten.DrawRectShaderOptions{Images: [4]*ebiten.Image{b.reflectionScratch}, Uniforms: map[string]any{"Direction": []float32{0, 1}, "Sigma": float32(4 * g.scale)}})
	for i, layer := range []*ebiten.Image{b.reflection, b.stroke} {
		g.quad(dst, box, g.metalEffectShader, [4]*ebiten.Image{layer}, map[string]any{"Mode": float32(2), "Size": []float32{float32(w), float32(h)}, "Radius": float32(25 * g.scale), "Opacity": float32(1), "Saturation": float32([]float64{1.2, 1.35}[i]), "Brightness": float32([]float64{1.58, 1.75}[i])})
	}
}
