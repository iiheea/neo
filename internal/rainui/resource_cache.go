package rainui

import (
	"image"
	"image/color"
	"math"
	"rain/internal/client"
	"rain/internal/kernel"

	"github.com/hajimehoshi/ebiten/v2"
)

// Retain only the changed dashboard regions, never another full-page image.
type overviewCache struct {
	layout                dashboardLayout
	logs                  rect
	layers                [4]*ebiten.Image // upload, download, memory, log viewport
	traffic, logVersion   uint64
	memory                memoryPresentation
	invalidate, heroDirty bool
	pending               [4]bool
	builds                [4]int
}

func pixelBounds(r rect, scale float64) image.Rectangle {
	return image.Rect(int(math.Floor(r.x*scale)), int(math.Floor(r.y*scale)), int(math.Ceil((r.x+r.w)*scale)), int(math.Ceil((r.y+r.h)*scale)))
}

func (g *Game) releaseOverview() {
	if g.heroNative != nil {
		g.heroNative.release()
	}
	for i, img := range g.overview.layers {
		if img != nil {
			img.Dispose()
			g.overview.layers[i] = nil
		}
	}
	g.overview.invalidate = true
	if g.orbCanvas != nil {
		g.orbCanvas.Dispose()
		g.orbCanvas = nil
	}
	if g.heroContent != nil {
		g.heroContent.Dispose()
		g.heroContent = nil
	}
	for i := range g.trafficPlots {
		if g.trafficPlots[i].image != nil {
			g.trafficPlots[i].image.Dispose()
		}
		g.trafficPlots[i] = trafficPlot{}
	}
	for _, img := range []*ebiten.Image{g.trafficFill, g.trafficLine} {
		if img != nil {
			img.Dispose()
		}
	}
	g.trafficFill, g.trafficLine = nil, nil
	g.trafficMasks = trafficMaskCache{}
}

func (g *Game) drawOverviewData(dst *ebiten.Image) {
	c := &g.overview
	memory := presentMemory(g.view.Memory)
	traffic := g.view.Telemetry.Traffic.Version
	boxes := [4]rect{c.layout.speed[0], c.layout.speed[1], c.layout.info[3], c.logs}
	for i, box := range boxes {
		// A later pass may show this layer without a new layout or data tick.
		if c.invalidate || (i < 2 && c.traffic != traffic) || (i == 2 && c.memory != memory) || (i == 3 && c.logVersion != g.view.LogVersion) {
			c.pending[i] = true
		}
		if !box.intersects(g.content) {
			continue
		}
		// Keep the source text-shadow margin. Cropping to just glyph rows
		// would silently cut their soft edges, especially at zero card shade.
		bounds := pixelBounds(box, g.scale)
		if bounds.Empty() {
			continue
		}
		if c.layers[i] == nil || c.layers[i].Bounds() != bounds {
			if c.layers[i] != nil {
				c.layers[i].Dispose()
			}
			c.layers[i] = ebiten.NewImageWithOptions(bounds, nil)
			c.pending[i] = true
		}
		if c.pending[i] {
			c.layers[i].Clear()
			c.builds[i]++
			switch i {
			case 0, 1:
				g.drawTraffic(c.layers[i], box, i)
			case 2:
				g.drawOverviewMemory(c.layers[i], box)
			case 3:
				g.drawLogRows(c.layers[i], box)
			}
			c.pending[i] = false
		}
		op := &ebiten.DrawImageOptions{}
		op.GeoM.Translate(float64(bounds.Min.X), float64(bounds.Min.Y))
		g.clip(dst, g.content).DrawImage(c.layers[i], op)
	}
	c.traffic, c.logVersion, c.memory = traffic, g.view.LogVersion, memory
	c.invalidate = false
}

func (g *Game) trafficScratch(w, h int, pts []sparkPoint) (*ebiten.Image, *ebiten.Image) {
	m := &g.trafficMasks
	if g.trafficFill == nil || g.trafficFill.Bounds().Dx() != w || g.trafficFill.Bounds().Dy() != h {
		for _, img := range []*ebiten.Image{g.trafficFill, g.trafficLine} {
			if img != nil {
				img.Dispose()
			}
		}
		g.trafficFill, g.trafficLine = ebiten.NewImage(w, h), ebiten.NewImage(w, h)
	} else if m.matches(pts, g.scale) {
		return g.trafficFill, g.trafficLine
	}
	g.trafficFill.Clear()
	g.trafficLine.Clear()
	m.paint(g.trafficFill, g.trafficLine, pts, g.scale)
	return g.trafficFill, g.trafficLine
}

// Previous and incoming inspector text is painted once, then transformed.
type inspectorContentKey struct {
	bounds                              image.Rectangle
	node, previous, exitIP, exitCountry string
	scroll, previousScroll, shade       float64
	revision                            uint64
	phase                               kernel.Phase
}

func (g *Game) releaseModalForeground() {
	if g.modalForeground != nil {
		g.modalForeground.Dispose()
		g.modalForeground = nil
	}
	g.modalForegroundHits = nil
}

func (g *Game) drawSubscriptionSpinner(dst *ebiten.Image, b rect, reveal float64) {
	img := g.asset("subscription-update")
	if img == nil {
		return
	}
	width := g.strongWidth("更新中", 13)
	x := b.x + (b.w-width-20)/2
	op := &ebiten.DrawImageOptions{Filter: ebiten.FilterLinear}
	op.GeoM.Translate(-32, -32)
	op.GeoM.Scale(13*g.scale/64, 13*g.scale/64)
	op.GeoM.Rotate(g.clock * 2 * math.Pi)
	op.GeoM.Translate((x+6.5)*g.scale, (b.y+b.h/2)*g.scale)
	op.ColorScale.ScaleWithColor(alpha(color.NRGBA{220, 229, 241, 255}, reveal*.5))
	dst.DrawImage(img, op)
}

type modalLens struct {
	r      rect
	radius float64
	mode   bool
}

// Data-only changes do not invalidate chrome, layout or unrelated cards.
func (g *Game) acceptView(next client.View) {
	if !viewChangedOnPage(g.view, next, g.page) {
		return
	}
	if (g.page == 0 || next.Modal == "kernel") && g.view.PresentationRevision == next.PresentationRevision && g.view.Status == next.Status && g.view.Exit == next.Exit {
		g.pointerDirty = true
		if next.Modal == "kernel" {
			g.modalLayerDirty = true
		}
	} else {
		g.dirty = true
	}
}
