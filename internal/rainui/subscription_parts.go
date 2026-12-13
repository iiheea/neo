package rainui

import (
	"image"
	"image/color"
	"math"
	"rain/internal/model"

	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/text/v2"
)

func (s *subScene) releaseInfoParts() {
	for _, img := range s.fieldLayers {
		if img != nil {
			img.Dispose()
		}
	}
	s.fieldLayers = nil
	s.fieldPhases = nil
	if s.actionsLayer != nil {
		s.actionsLayer.Dispose()
		s.actionsLayer = nil
	}
	s.actionHits = nil
	if s.amountLayer != nil {
		s.amountLayer.Dispose()
		s.amountLayer = nil
	}
}

func (g *Game) drawSubscriptionField(dst *ebiten.Image, scene *subScene, index int, f subscriptionField, box rect, y, reveal float64) {
	for len(scene.fieldLayers) <= index {
		scene.fieldLayers = append(scene.fieldLayers, nil)
		scene.fieldPhases = append(scene.fieldPhases, textLayerPhase{})
	}
	origin, phase := cachedTextOrigin(box.x-12, y-12, g.scale)
	img := scene.fieldLayers[index]
	if img == nil || scene.fieldPhases[index] != phase {
		g.subscriptionPartBuilds[0]++
		pad := 12.0
		if img == nil {
			bounds := image.Rect(0, 0, int(math.Ceil((box.w+2*pad)*g.scale))+2, int(math.Ceil((f.height+2*pad)*g.scale))+2)
			img = ebiten.NewImageWithOptions(bounds, nil)
		} else {
			img.Clear()
		}
		g.textShadowMode = textShadowSubLabel
		g.label(img, f.title, 21+pad+phase.x, pad+phase.y, 13, color.NRGBA{209, 219, 232, 255})
		g.textShadowMode = textShadowSubValue
		for j, line := range f.lines {
			g.label(img, line, 95+pad+phase.x, pad+phase.y+float64(j)*22, 13, color.NRGBA{239, 244, 251, 255})
		}
		g.textShadowMode = textShadowSubLabel
		scene.fieldLayers[index] = img
		scene.fieldPhases[index] = phase
	}
	op := &ebiten.DrawImageOptions{Filter: ebiten.FilterLinear}
	op.GeoM.Translate(float64(origin.X), float64(origin.Y)+(1-reveal)*5*g.scale)
	op.ColorScale.ScaleAlpha(float32(reveal))
	dst.DrawImage(img, op)
}

func (g *Game) drawSubscriptionActions(dst *ebiten.Image, s model.Subscription, scene *subScene, box rect, y, reveal float64) {
	origin, phase := cachedTextOrigin(box.x-12, y-12, g.scale)
	if scene.actionsLayer == nil || scene.actionsPhase != phase {
		g.subscriptionPartBuilds[1]++
		if scene.actionsLayer == nil {
			bounds := image.Rect(0, 0, int(math.Ceil((box.w+24)*g.scale))+2, int(math.Ceil(160*g.scale))+2)
			scene.actionsLayer = ebiten.NewImageWithOptions(bounds, nil)
		} else {
			scene.actionsLayer.Clear()
		}
		start, clip := len(g.hits), g.hitClip
		g.hitClip = rect{}
		// 12px transparent padding keeps the original edge/antialias intact.
		g.paintSubscriptionActions(scene.actionsLayer, s, scene, rect{12 + phase.x, 12 + phase.y, box.w, 136})
		scene.actionHits = append(scene.actionHits[:0], g.hits[start:]...)
		g.hits, g.hitClip = g.hits[:start], clip
		scene.actionsPhase = phase
	}
	op := &ebiten.DrawImageOptions{Filter: ebiten.FilterLinear}
	op.GeoM.Translate(float64(origin.X), float64(origin.Y)+(1-reveal)*5*g.scale)
	op.ColorScale.ScaleAlpha(float32(reveal))
	dst.DrawImage(scene.actionsLayer, op)
	if scene.value == 1 {
		for _, h := range scene.actionHits {
			h.r.x += float64(origin.X) / g.scale
			h.r.y += float64(origin.Y)/g.scale + (1-reveal)*5
			g.addHit(h.id, h.r, h.action)
		}
	}
}

func (g *Game) drawSubscriptionAmount(dst *ebiten.Image, scene *subScene, summary subscriptionSummary, x, y, progress, opacity float64) {
	const pad = 12.0
	scale := 1 + progress*.045
	finalY := y + 17 - 33*progress*.045/2
	settled := progress == 0 || progress == 1
	origin, phase := cachedTextOrigin(x-pad, finalY-pad, g.scale)
	if scene.amountLayer == nil || (settled && (scene.amountRasterScale != scale || scene.amountPhase != phase)) {
		g.subscriptionPartBuilds[2]++
		size := summary.size * scale
		w := int(math.Ceil((g.strongWidth(summary.amount, size)+2*pad)*g.scale)) + 2
		h := int(math.Ceil((size*1.6+2*pad)*g.scale)) + 2
		if scene.amountLayer == nil || scene.amountLayer.Bounds().Dx() != w || scene.amountLayer.Bounds().Dy() != h {
			if scene.amountLayer != nil {
				scene.amountLayer.Dispose()
			}
			scene.amountLayer = ebiten.NewImage(w, h)
		} else {
			scene.amountLayer.Clear()
		}
		op := &text.DrawOptions{}
		op.GeoM.Translate(textPixel((pad+phase.x)*g.scale), textPixel((pad+phase.y)*g.scale))
		op.ColorScale.ScaleWithColor(color.NRGBA{239, 244, 251, 255})
		face := g.fonts.bold(size * g.scale)
		g.textShadowMode = textShadowSubValue
		g.drawTextShadow(scene.amountLayer, summary.amount, face, fontKey{fontSizeKey(size * g.scale), 600, false}, op, 255)
		g.drawSourceText(scene.amountLayer, summary.amount, face, fontKey{fontSizeKey(size * g.scale), 600, false}, color.NRGBA{239, 244, 251, 255}, op)
		g.textShadowMode = textShadowSubLabel
		scene.amountRasterScale, scene.amountPhase = scale, phase
	}
	op := &ebiten.DrawImageOptions{Filter: ebiten.FilterLinear}
	if settled {
		// End the original size animation on native glyphs, with no permanent
		// bitmap enlargement or fractional-pixel compositing.
		op.GeoM.Translate(float64(origin.X), float64(origin.Y))
	} else {
		op.GeoM.Translate(-(pad+scene.amountPhase.x)*g.scale, -(pad+scene.amountPhase.y)*g.scale)
		op.GeoM.Scale(scale/scene.amountRasterScale, scale/scene.amountRasterScale)
		op.GeoM.Translate(x*g.scale, finalY*g.scale)
	}
	op.ColorScale.ScaleAlpha(float32(opacity))
	dst.DrawImage(scene.amountLayer, op)
}
