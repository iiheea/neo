package rainui

import (
	"bytes"
	"fmt"
	"github.com/hajimehoshi/ebiten/v2"
	"image"
)

// Compare storage optimization against the pre-change nine-slice renderer,
// including controls whose radius moves the source cuts. Diagnostic readback
// is separate from all CPU/RAM/frame-pacing measurements.
func (v *visualCheck) resourceShadows(g *Game) {
	savedScale := g.scale
	defer func() { g.scale = savedScale }()
	for _, name := range []string{"subscription-parent-shadow", "subscription-shadow", "theme-lens-shadow", "theme-popover-shadow", "theme-mode-shadow", "theme-node-shadow"} {
		data, err := resources.ReadFile("assets/" + name + ".png")
		if err != nil {
			v.failures = append(v.failures, err.Error())
			continue
		}
		source, _, err := image.Decode(bytes.NewReader(data))
		if err != nil {
			v.failures = append(v.failures, err.Error())
			continue
		}
		original := ebiten.NewImageFromImageWithOptions(source, &ebiten.NewImageFromImageOptions{Unmanaged: true})
		optimized := g.shadowAsset(name)
		for _, scale := range []float64{1, 1.5, 2} {
			g.scale = scale
			for _, size := range []image.Point{{42, 24}, {274, 164}, {730, 490}} {
				bounds := image.Rect(0, 0, int(float64(size.X+180)*scale), int(float64(size.Y+180)*scale))
				a := ebiten.NewImageWithOptions(bounds, nil)
				r := rect{90.25, 90.5, float64(size.X), float64(size.Y)}
				g.referenceShadow(a, r, name, original)
				left, right := make([]byte, imageBytes(a)), make([]byte, imageBytes(a))
				a.ReadPixels(left)
				// Compare at the same physical render-target origin. Two managed
				// destinations can occupy different atlas offsets, which changes
				// float interpolation independently of the storage being tested.
				a.Clear()
				g.paintShadowTiles(a, r, name, optimized)
				a.ReadPixels(right)
				maxDiff, changed := 0, 0
				for i, x := range left {
					d := int(x) - int(right[i])
					if d < 0 {
						d = -d
					}
					if d > 0 {
						changed++
					}
					maxDiff = max(maxDiff, d)
				}
				v.resourceAssert(changed == 0, fmt.Sprintf("shadow parity %s %v %.1fx max=%d channels=%d", name, size, scale, maxDiff, changed))
				v.resourceEvidence = append(v.resourceEvidence, map[string]any{"name": "shadow-pixels", "asset": name, "scale": scale, "size": size, "maximum_channel_difference": maxDiff, "changed_channels": changed})
				a.Dispose()
			}
		}
		original.Dispose()
	}
}

func (g *Game) referenceShadow(dst *ebiten.Image, r rect, name string, img *ebiten.Image) {
	s := float64(img.Bounds().Dx()) / 280
	source := [4]float64{0, 100, 180, 280}
	targetX := [4]float64{r.x - 40, r.x + 60, r.x + r.w - 60, r.x + r.w + 40}
	targetY := [4]float64{r.y - 40, r.y + 60, r.y + r.h - 60, r.y + r.h + 40}
	if name[:6] == "theme-" {
		s = float64(img.Bounds().Dx()) / 360
		corner := min(48, min(r.w, r.h)/2)
		source = [4]float64{0, 80 + corner, 280 - corner, 360}
		targetX = [4]float64{r.x - 80, r.x + corner, r.x + r.w - corner, r.x + r.w + 80}
		targetY = [4]float64{r.y - 80, r.y + corner, r.y + r.h - corner, r.y + r.h + 80}
	} else if r.w < 120 || r.h < 120 {
		return
	}
	for row := range 3 {
		for col := range 3 {
			part := img.SubImage(image.Rect(int(source[col]*s), int(source[row]*s), int(source[col+1]*s), int(source[row+1]*s))).(*ebiten.Image)
			op := &ebiten.DrawImageOptions{Filter: ebiten.FilterLinear}
			op.GeoM.Scale((targetX[col+1]-targetX[col])*g.scale/float64(part.Bounds().Dx()), (targetY[row+1]-targetY[row])*g.scale/float64(part.Bounds().Dy()))
			op.GeoM.Translate(targetX[col]*g.scale, targetY[row]*g.scale)
			dst.DrawImage(part, op)
		}
	}
}
