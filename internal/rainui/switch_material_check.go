package rainui

import (
	"github.com/hajimehoshi/ebiten/v2"
	"image"
	"image/color"
)

// Exercise the actual GPU sampler over coloured painted parents, including
// clipped controls and a transparent page-entry layer. A wallpaper-only sample
// cannot pass this check. This fixture is never mounted in a user window.
func (v *visualCheck) resourceSwitchBackdrop(g *Game) {
	oldScale, oldTarget := g.scale, g.pagePaintTarget
	g.scale, g.pagePaintTarget = 1, nil
	defer func() { g.scale, g.pagePaintTarget = oldScale, oldTarget }()
	redParent := ebiten.NewImage(80, 50)
	greenParent := ebiten.NewImage(80, 50)
	defer redParent.Dispose()
	defer greenParent.Dispose()
	redParent.Fill(color.NRGBA{180, 30, 40, 255})
	greenParent.Fill(color.NRGBA{20, 160, 50, 255})
	r := rect{12, 12, 46, 26}
	noop := func() {}
	g.focusSwitch(redParent, "material-red", r, false, noop)
	g.focusSwitch(greenParent.SubImage(image.Rect(10, 10, 70, 44)).(*ebiten.Image), "material-green", r, false, noop)
	left, right := make([]byte, 80*50*4), make([]byte, 80*50*4)
	redParent.ReadPixels(left)
	greenParent.ReadPixels(right)
	pixel := func(p []byte, x, y int) []byte { return p[(y*80+x)*4 : (y*80+x)*4+4] }
	a, b := pixel(left, 25, 25), pixel(right, 25, 25)
	v.resourceAssert(int(a[0])-int(b[0]) > 45 && int(b[1])-int(a[1]) > 45, "switch thumb sampled wallpaper instead of its painted parent")
	c := pixel(left, 12, 12)
	v.resourceAssert(c[0] == 180 && c[1] == 30 && c[2] == 40 && c[3] == 255, "switch square corner repainted or darkened its transparent parent")
	before := len(g.hits)
	g.focusSwitchState(redParent, "material-pending", r, true, true, noop)
	v.resourceAssert(len(g.hits) == before, "pending switch still accepts another action")
	v.resourceAssert(imageBytes(g.switchBackdrop) < 65536, "switch sampler allocated a page-sized surface")
	v.resourceEvidence = append(v.resourceEvidence, map[string]any{"name": "switch-painted-parent", "red_thumb": append([]byte(nil), a...), "green_thumb": append([]byte(nil), b...), "corner": append([]byte(nil), c...), "scratch_bytes": imageBytes(g.switchBackdrop)})
	delete(g.switches, "material-red")
	delete(g.switches, "material-green")
	delete(g.switches, "material-pending")
}
