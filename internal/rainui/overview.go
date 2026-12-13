package rainui

import (
	"github.com/hajimehoshi/ebiten/v2"
	"image"
	"image/color"
	"math"
	"rain/internal/kernel"
)

func (g *Game) drawOrb(dst *ebiten.Image) {
	// Match the source's local Canvas, including its 54px transparent padding.
	// Press/opacity transforms apply to that completed layer. The card itself
	// does not clip particles; only the page viewport limits this layer.
	dst = g.clip(dst, g.content)
	r := g.orbRect
	if !r.inset(-40).intersects(g.content) {
		return
	}
	cx, cy := r.x+r.w/2, r.y+r.h/2
	scale := 1.0
	scale *= orbPressScale(g.orb.clock - g.orb.pressed)
	c := color.NRGBA{125, 147, 172, 255}
	orbAlpha := 1.0
	if g.connection.phase == "cancelling" || g.connection.phase == "disconnecting" || g.view.Status.Phase == kernel.Stopping {
		scale *= .88
		orbAlpha = .65
	}
	if g.orb.state == "thinking" {
		c = color.NRGBA{134, 202, 255, 255}
	} else {
		if g.view.Status.Phase == kernel.Running {
			c = color.NRGBA{125, 205, 255, 255}
		}
	}
	c = g.orb.paintColor(c)
	// Depth only affects individual particle size/alpha; no opaque orb backdrop.
	g.dotVertices, g.dotIndices = g.dotVertices[:0], g.dotIndices[:0]
	dpr := min(2, g.scale)
	extent := int(math.Round(182 * dpr))
	if g.orbCanvas == nil || g.orbCanvas.Bounds().Dx() != extent {
		if g.orbCanvas != nil {
			g.orbCanvas.Dispose()
		}
		g.orbCanvas = newRenderSurface(image.Rect(0, 0, extent, extent))
	}
	g.orbCanvas.Clear()
	// Build bounds in the same local coordinates as the source Canvas. The
	// padding/placement is a transform, applied after float32 arc construction.
	for _, p := range g.orb.dots {
		depth := clamp((p.current.z+1)/2, 0, 1)
		opacity := .38 + .62*depth
		rad := 1.25 * (.8 + .4*depth)
		x, y := float32(37+p.current.x*29.6+p.dx), float32(37+p.current.y*29.6+p.dy)
		g.dotVertices, g.dotIndices = appendCanvasOval(g.dotVertices, g.dotIndices, x, y, float32(rad), float32(dpr), float32(54*dpr), float32(54*dpr), [4]float32{float32(c.R) / 255 * float32(opacity), float32(c.G) / 255 * float32(opacity), float32(c.B) / 255 * float32(opacity), float32(opacity)})
	}
	g.orbCanvas.DrawTrianglesShader32(g.dotVertices, g.dotIndices, g.dotShader, nil)
	op := &ebiten.DrawImageOptions{Filter: ebiten.FilterLinear}
	op.GeoM.Translate(-91*dpr, -91*dpr)
	op.GeoM.Scale(scale*g.scale/dpr, scale*g.scale/dpr)
	op.GeoM.Translate(cx*g.scale, cy*g.scale)
	op.ColorScale.ScaleAlpha(float32(orbAlpha))
	dst.DrawImage(g.orbCanvas, op)
}

func (o *orb) paintColor(c color.NRGBA) color.NRGBA {
	for component := range 3 {
		base := []uint8{c.R, c.G, c.B}[component]
		success := []uint8{52, 199, 89}[component]
		failure := []uint8{255, 59, 48}[component]
		value := uint8(math.Round(mix(mix(float64(base)/255, float64(success)/255, o.paintOK), float64(failure)/255, o.paintBad) * 255))
		switch component {
		case 0:
			c.R = value
		case 1:
			c.G = value
		case 2:
			c.B = value
		}
	}
	return c
}
func (g *Game) drawLogRows(dst *ebiten.Image, r rect) {
	previousShadow := g.textShadowMode
	g.textShadowMode = textShadowNone
	defer func() { g.textShadowMode = previousShadow }()

	g.dashLogViewport = r
	dst = g.clip(dst, r)
	g.logCaches[0].viewport = r.h
	rows, total := g.logRows(&g.logCaches[0], r.w-10, 14, &g.dashLogScroll)
	g.dashLogHeight = total
	g.dashLogScroll = clamp(g.dashLogScroll, 0, max(0, total-r.h))
	y := r.y - g.dashLogScroll
	for i := range rows {
		row := rows[i]
		if (rect{r.x, y, r.w, row.height}).intersects(r) {
			g.drawLogRow(dst, r, y, row, 14)
		}
		y += row.height
	}
	if len(rows) == 0 {
		g.label(dst, "暂无日志", r.x, r.y+20, 12, text3)
	}
	g.scrollbar(dst, r, total, g.dashLogScroll)
}
func (g *Game) drawLogs(dst *ebiten.Image) {
	previousShadow := g.textShadowMode
	g.textShadowMode = textShadowNone
	defer func() { g.textShadowMode = previousShadow }()

	r := g.content
	toolbarH := g.drawLogToolbar(dst, r)
	box := rect{r.x, r.y + toolbarH, r.w, r.h - toolbarH}
	g.glass(dst, box, 16)
	area := box.inset(14)
	dst = g.clip(dst, area)
	g.logCaches[1].viewport = area.h
	rows, total := g.logRows(&g.logCaches[1], area.w-10, 14, &g.scroll[3])
	g.scroll[3] = clamp(g.scroll[3], 0, max(0, total-area.h))
	y := area.y - g.scroll[3]
	for i := range rows {
		row := rows[i]
		if (rect{area.x, y, area.w, row.height}).intersects(area) {
			g.drawLogRow(dst, area, y, row, 14)
		}
		y += row.height
	}
	if len(rows) == 0 {
		g.label(dst, "暂无匹配日志", area.x, area.y+15, 12, text3)
	}
	g.totalHeight = total + r.h - area.h
	g.scrollbar(dst, area, total, g.scroll[3])
}

func (g *Game) drawLogRow(dst *ebiten.Image, area rect, y float64, row logLayout, size float64) {
	textOffset, _ := g.logMessageLayout(area.w)
	baseline := g.logFirstBaseline(y, size)
	g.paintLogText(dst, row.at.Format("15:04:05"), area.x, baseline, logTimestampSize, true, text3)
	for i, line := range row.lines {
		g.paintLogText(dst, line, area.x+textOffset, baseline+float64(i)*(size+6), size, false, text2)
	}
}
