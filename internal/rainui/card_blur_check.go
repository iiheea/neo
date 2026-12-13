package rainui

import (
	"bytes"
	"github.com/hajimehoshi/ebiten/v2"
	"image/color"
)

// Exercise the actual wallpaper and rounded card compositor in the GPU loop.
// This would fail the old implementation that blurred the whole wallpaper.
func (v *visualCheck) checkCardBlur(g *Game, name string) {
	if g.backdrop == nil {
		v.failures = append(v.failures, name+": wallpaper fixture required for card blur verification")
		return
	}
	pixels := make([]byte, g.backdrop.Bounds().Dx()*g.backdrop.Bounds().Dy()*4)
	g.backdrop.ReadPixels(pixels)
	if name == "card-blur-0" {
		v.cardWallpaper = pixels
		return
	}
	if !bytes.Equal(v.cardWallpaper, pixels) {
		v.failures = append(v.failures, name+": wallpaper outside cards changed")
	}
	before := g.cardBackdropBuilds
	g.prepareCardBackdrop()
	if before != g.cardBackdropBuilds {
		v.failures = append(v.failures, name+": unchanged filter rebuilt")
	}
	r := rect{g.w * .35, g.h * .25, 300, 200}
	sharp, soft, ink := ebiten.NewImage(g.backdrop.Bounds().Dx(), g.backdrop.Bounds().Dy()), ebiten.NewImage(g.backdrop.Bounds().Dx(), g.backdrop.Bounds().Dy()), ebiten.NewImage(g.backdrop.Bounds().Dx(), g.backdrop.Bounds().Dy())
	defer sharp.Dispose()
	defer soft.Dispose()
	defer ink.Dispose()
	sharp.DrawImage(g.backdrop, nil)
	soft.DrawImage(g.backdrop, nil)
	tint := cardMaterial(true, g.appearance.Shade).tint
	g.subscriptionPanel(sharp, r, 25, tint, []float32{0, 0, 0, 0})
	g.cardSurface(soft, r, 25, tint, []float32{0, 0, 0, 0})
	// The same foreground is composited after the card background, just as
	// real labels and the independently drawn rain/orb layers are.
	g.strong(ink, "清晰文字 Rain 0123", r.x+24, r.y+36, 22, color.NRGBA{255, 255, 255, 255})
	sharp.DrawImage(ink, nil)
	soft.DrawImage(ink, nil)
	a, b, m := make([]byte, len(pixels)), make([]byte, len(pixels)), make([]byte, len(pixels))
	sharp.ReadPixels(a)
	soft.ReadPixels(b)
	ink.ReadPixels(m)
	changed, opaque := 0, 0
	w := sharp.Bounds().Dx()
	for i := 0; i < len(a); i += 4 {
		x, y := float64(i/4%w)/g.scale, float64(i/4/w)/g.scale
		equal := bytes.Equal(a[i:i+4], b[i:i+4])
		if !r.contains(x, y) && !equal {
			v.failures = append(v.failures, name+": filter escaped card boundary")
			return
		}
		if r.inset(30).contains(x, y) && !equal {
			changed++
		}
		if m[i+3] == 255 {
			opaque++
			if !equal {
				v.failures = append(v.failures, name+": sharp foreground changed")
				return
			}
		}
	}
	if changed == 0 || opaque == 0 {
		v.failures = append(v.failures, name+": missing local blur or foreground evidence")
	}
}
