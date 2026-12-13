package rainui

import (
	"image"
	"rain/internal/shadowpack"

	"github.com/hajimehoshi/ebiten/v2"
)

//go:generate go run ../../cmd/packshadows -dir assets

type shadowAsset struct {
	size  image.Point
	tiles []*ebiten.Image
}

// Keep the original raster and sampling neighborhood together; trim only its
// transparent exterior. Separate patches changed mipmap edge sampling.
func (g *Game) shadowAsset(name string) *shadowAsset {
	if shadow, ok := g.shadowAssets[name]; ok {
		return shadow
	}
	data, err := resources.Open("assets/" + name + ".shadow")
	if err != nil {
		return nil
	}
	defer data.Close()
	decoder, err := shadowpack.NewDecoder(data)
	if err != nil {
		return nil
	}
	defer decoder.Close()
	img, err := ebiten.NewUnmanagedImageFromPixels(decoder.Bounds(), decoder.ReadPixels)
	if err != nil {
		return nil
	}
	shadow := &shadowAsset{size: decoder.Size(), tiles: []*ebiten.Image{img}}
	if g.shadowAssets == nil {
		g.shadowAssets = map[string]*shadowAsset{}
	}
	g.shadowAssets[name] = shadow
	return shadow
}

func (g *Game) releaseShadowAssets() {
	for name := range g.shadowAssets {
		g.releaseShadowAsset(name)
	}
}

// The inner subscription-card shadow is not used by any other page. Drop its
// GPU texture when leaving that page; the embedded original is recreated on
// demand when the user returns. The parent shadow is shared by glass surfaces.
func (g *Game) releaseSubscriptionCardShadow() {
	g.releaseShadowAsset("subscription-shadow")
}

// These shadows are only drawn by their owning pages. The page image already
// contains their pixels after leaving, so retain the shared chrome shadow but
// discard page-specific source textures until they are needed again.
func (g *Game) releasePageShadows(page int) {
	switch page {
	case 0:
		g.releaseShadowAsset("theme-mode-shadow")
	case 1:
		g.releaseShadowAsset("theme-node-shadow")
	}
}

func (g *Game) releasePopoverShadowIfIdle() {
	if g.view.Modal != "" || g.modalAnim.value != 0 || g.wallpaperOpen || g.wallpaperAnim.value != 0 {
		return
	}
	g.releaseShadowAsset("theme-popover-shadow")
}

func (g *Game) releaseShadowAsset(name string) {
	shadow, ok := g.shadowAssets[name]
	if !ok {
		return
	}
	for _, img := range shadow.tiles {
		if img != nil {
			img.Dispose()
		}
	}
	delete(g.shadowAssets, name)
}
