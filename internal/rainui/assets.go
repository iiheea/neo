package rainui

import (
	"bytes"
	"image"
	"strings"

	"github.com/hajimehoshi/ebiten/v2"
)

var embeddedImageNames = func() map[string]bool {
	names := map[string]bool{}
	entries, _ := resources.ReadDir("assets")
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".png") {
			names[strings.TrimSuffix(entry.Name(), ".png")] = true
		}
	}
	return names
}()

// One retained image per embedded asset, decoded only on first use. Rendering
// changes never repeatedly decode it, and the umbrella uses this same owner.
func (g *Game) asset(name string) *ebiten.Image {
	if img, loaded := g.icons[name]; loaded {
		return img
	}
	// Vector fallback names are common. Reject them without repeatedly building
	// a path, reading the embedded FS, or growing a negative lookup cache.
	if !embeddedImageNames[name] {
		return nil
	}
	if g.icons == nil {
		g.icons = map[string]*ebiten.Image{}
	}
	g.icons[name] = nil
	b, err := resources.ReadFile("assets/" + name + ".png")
	if err != nil {
		return nil
	}
	src, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return nil
	}
	img := ebiten.NewImageFromImageWithOptions(consumeDecodedImage(src), &ebiten.NewImageFromImageOptions{PreserveBounds: true})
	g.icons[name] = img
	return img
}

func cropTransparentImage(src image.Image) image.Image {
	b := src.Bounds()
	left, top, right, bottom := b.Max.X, b.Max.Y, b.Min.X, b.Min.Y
	var pixels []byte
	var stride, step, offset int
	switch img := src.(type) {
	case *image.NRGBA:
		pixels, stride, step, offset = img.Pix, img.Stride, 4, 3
	case *image.RGBA:
		pixels, stride, step, offset = img.Pix, img.Stride, 4, 3
	case *image.Alpha:
		pixels, stride, step = img.Pix, img.Stride, 1
	}
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			nonzero := false
			if pixels != nil {
				// Avoid one boxed color allocation per decoded PNG pixel.
				nonzero = pixels[(y-b.Min.Y)*stride+(x-b.Min.X)*step+offset] != 0
			} else {
				_, _, _, a := src.At(x, y).RGBA()
				nonzero = a != 0
			}
			if nonzero {
				left, top = min(left, x), min(top, y)
				right, bottom = max(right, x+1), max(bottom, y+1)
			}
		}
	}
	if left >= right || top >= bottom {
		return image.NewRGBA(image.Rect(b.Min.X, b.Min.Y, b.Min.X+1, b.Min.Y+1))
	}
	if sub, ok := src.(interface {
		SubImage(image.Rectangle) image.Image
	}); ok {
		return sub.SubImage(image.Rect(left, top, right, bottom).Inset(-1).Intersect(b))
	}
	return src
}
