package rainui

import (
	"github.com/hajimehoshi/ebiten/v2"
	"image"
	"rain/internal/model"
	"strings"
)

type subscriptionInfoKey struct {
	box                                                rect
	title, collapsed, details, progress, target, scale float64
	revision                                           uint64
	primary, disabled, busy                            bool
	wallpaper                                          bool
	busyID, hover                                      string
}

func subscriptionAlpha(disabled bool) float64 {
	if disabled {
		return .58
	}
	return 1
}
func (g *Game) visibleSubscriptionCards() bool {
	for _, p := range g.subscriptionCards {
		if p.box.intersects(g.subscriptionViewport) {
			return true
		}
	}
	return false
}

// Cache only information and ordinary action surfaces. Rain, metal text,
// capsule, reflection and the deforming update ring still render every frame.
func (g *Game) drawSubscriptionInfo(dst *ebiten.Image, s model.Subscription, scene *subScene, box rect, titleHeight, collapsed, details float64) {
	hover := ""
	if strings.HasPrefix(g.hovered, "subAction") && strings.HasSuffix(g.hovered, "-"+s.ID) {
		hover = g.hovered
	}
	origin, phase := cachedTextOrigin(box.x, box.y, g.scale)
	local := rect{phase.x, phase.y, box.w, collapsed}
	key := subscriptionInfoKey{local, titleHeight, collapsed, details, 0, scene.target, g.scale, scene.layoutRevision, s.ID == g.view.State.PrimarySubscriptionID, s.Disabled, g.view.Busy, g.wallpaper != nil, g.view.BusyID, hover}
	w, h := int(box.w*g.scale)+2, int(collapsed*g.scale)+2
	// Moving glyphs, umbrella and update icon are composited independently.
	if scene.information == nil || scene.informationKey != key {
		if scene.information == nil || scene.information.Bounds().Dx() < w || scene.information.Bounds().Dy() < h || scene.informationKey.scale != g.scale {
			if scene.information != nil {
				scene.information.Dispose()
			}
			scene.information = ebiten.NewImage((w+63)/64*64, (h+63)/64*64)
		}
		g.informationBuilds++
		contentKey := key
		contentKey.box.x, contentKey.box.y = scene.informationKey.box.x, scene.informationKey.box.y
		if scene.informationKey != contentKey {
			scene.releaseInfoParts()
		}
		scene.information.Clear()
		start := len(g.hits)
		clip := g.hitClip
		g.hitClip = rect{}
		g.paintSubscriptionInfo(scene.information, s, scene, local, titleHeight, collapsed, details)
		g.hitClip = clip
		scene.informationHits = append(scene.informationHits[:0], g.hits[start:]...)
		g.hits = g.hits[:start]
		scene.informationKey = key
	}
	for _, h := range scene.informationHits {
		h.r.x += float64(origin.X) / g.scale
		h.r.y += float64(origin.Y) / g.scale
		g.addHit(h.id, h.r, h.action)
	}
	op := &ebiten.DrawImageOptions{}
	op.GeoM.Translate(float64(origin.X), float64(origin.Y))
	dst.DrawImage(scene.information.SubImage(image.Rect(0, 0, w, h)).(*ebiten.Image), op)
}
