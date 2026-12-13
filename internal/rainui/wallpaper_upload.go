package rainui

import (
	"image"
	"image/draw"

	"github.com/hajimehoshi/ebiten/v2"
)

// Write the decoder's pixels into the final upload allocation. The old JPEG
// path first allocated a complete RGBA conversion, then copied it into the
// graphics queue. Keep the original resolution, source origin and exact
// image/draw conversion without retaining that intermediate full-size copy.
func fillWallpaperUpload(pixels []byte, stride int, source image.Image) {
	bounds := image.Rectangle{Max: source.Bounds().Size()}
	destination := &image.RGBA{Pix: pixels, Stride: stride, Rect: bounds}
	draw.Draw(destination, bounds, source, source.Bounds().Min, draw.Src)
}

func newWallpaperImage(source image.Image) *ebiten.Image {
	bounds := image.Rectangle{Max: source.Bounds().Size()}
	// Rain's source atlas has a 512-pixel limit including its one-pixel
	// padding. Keep tiny wallpaper uploads on the exact existing path; the
	// multi-megabyte copies occur in standalone wallpapers beyond that limit.
	if bounds.Dx() < 512 && bounds.Dy() < 512 {
		return ebiten.NewImageFromImage(consumeDecodedImage(source))
	}
	return ebiten.NewImageFromPixelWriter(bounds.Dx(), bounds.Dy(), func(pixels []byte, stride int) {
		fillWallpaperUpload(pixels, stride, source)
	})
}
