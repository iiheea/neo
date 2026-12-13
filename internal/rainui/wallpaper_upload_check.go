package rainui

import (
	"fmt"
	"image"
	"image/color"

	"github.com/hajimehoshi/ebiten/v2"
)

func wallpaperUploadCheckSources() []image.Image {
	nrgba := image.NewNRGBA(image.Rect(7, 11, 527, 84))
	rgba := image.NewRGBA(image.Rect(-3, 5, 518, 80))
	for y := nrgba.Rect.Min.Y; y < nrgba.Rect.Max.Y; y++ {
		for x := nrgba.Rect.Min.X; x < nrgba.Rect.Max.X; x++ {
			nrgba.SetNRGBA(x, y, color.NRGBA{uint8(x * 31), uint8(y * 13), uint8(x ^ y), uint8(x*7 + y*3)})
		}
	}
	for y := rgba.Rect.Min.Y; y < rgba.Rect.Max.Y; y++ {
		for x := rgba.Rect.Min.X; x < rgba.Rect.Max.X; x++ {
			rgba.Set(x, y, color.NRGBA{uint8(x * 11), uint8(y * 37), uint8(x*y + 19), uint8(x*5 + y*11)})
		}
	}
	ycbcr := image.NewYCbCr(image.Rect(3, 5, 516, 74), image.YCbCrSubsampleRatio420)
	for i := range ycbcr.Y {
		ycbcr.Y[i] = byte(i * 17)
	}
	for i := range ycbcr.Cb {
		ycbcr.Cb[i], ycbcr.Cr[i] = byte(i*31), byte(i*19)
	}
	return []image.Image{nrgba.SubImage(image.Rect(9, 13, 525, 81)), rgba.SubImage(image.Rect(1, 8, 516, 77)), ycbcr}
}

// Compare real GPU sampling, not only CPU conversion. Includes nonzero source
// origins, transparency, JPEG-style chroma planes, fractional positioning,
// up/downsampling and both original filter modes with normal mipmap selection.
func (v *visualCheck) resourceWallpaperUpload() {
	cases, changed, baselineChanged := 0, 0, 0
	maxDelta, baselineMaxDelta, sourceChanged := 0, 0, 0
	for _, source := range wallpaperUploadCheckSources() {
		before, after := ebiten.NewImageFromImage(source), newWallpaperImage(source)
		control := ebiten.NewImageFromImage(source)
		oldPixels, newPixels := make([]byte, imageBytes(before)), make([]byte, imageBytes(after))
		before.ReadPixels(oldPixels)
		after.ReadPixels(newPixels)
		for i := range oldPixels {
			if oldPixels[i] != newPixels[i] {
				sourceChanged++
			}
		}
		for _, filter := range []ebiten.Filter{ebiten.FilterNearest, ebiten.FilterLinear} {
			for _, scale := range []float64{.375, .8, 1, 1.25, 2.37} {
				a, b, c := ebiten.NewImage(1280, 220), ebiten.NewImage(1280, 220), ebiten.NewImage(1280, 220)
				a.Fill(color.NRGBA{19, 37, 71, 173})
				b.Fill(color.NRGBA{19, 37, 71, 173})
				c.Fill(color.NRGBA{19, 37, 71, 173})
				op := &ebiten.DrawImageOptions{Filter: filter}
				op.GeoM.Scale(scale, scale)
				op.GeoM.Translate(13.3, 17.7)
				a.DrawImage(before, op)
				b.DrawImage(after, op)
				c.DrawImage(control, op)
				x, y, z := make([]byte, 1280*220*4), make([]byte, 1280*220*4), make([]byte, 1280*220*4)
				a.ReadPixels(x)
				b.ReadPixels(y)
				c.ReadPixels(z)
				different := 0
				for i := range x {
					if x[i] != y[i] {
						different++
					}
					maxDelta = max(maxDelta, absChannelDelta(x[i], y[i]))
					baselineMaxDelta = max(baselineMaxDelta, absChannelDelta(x[i], z[i]))
					if x[i] != z[i] {
						baselineChanged++
					}
				}
				a.Dispose()
				b.Dispose()
				c.Dispose()
				cases++
				changed += different
			}
		}
		before.Dispose()
		after.Dispose()
		control.Dispose()
	}
	v.resourceAssert(sourceChanged == 0, "direct wallpaper changed uploaded source pixels")
	v.resourceAssert(maxDelta <= baselineMaxDelta, fmt.Sprintf("direct wallpaper GPU channel delta %d exceeds original-path self-comparison %d", maxDelta, baselineMaxDelta))
	v.resourceEvidence = append(v.resourceEvidence, map[string]any{"name": "wallpaper-direct-upload", "cases": cases, "source_changed_channels": sourceChanged, "filtered_changed_channels": changed, "filtered_max_channel_delta": maxDelta, "original_path_self_changed_channels": baselineChanged, "original_path_self_max_channel_delta": baselineMaxDelta})
}

func absChannelDelta(a, b byte) int {
	if a < b {
		return int(b - a)
	}
	return int(a - b)
}
