package rainui

import "image"

// Consume the exclusively owned decoder buffer. Ebitengine requires premultiplied
// RGBA and otherwise allocates a second full-size buffer for NRGBA PNGs. No
// caller may continue using the original image after this conversion. Cropped
// decoder views are packed in the same allocation, preserving logical bounds.
func consumeDecodedImage(src image.Image) image.Image {
	n, ok := src.(*image.NRGBA)
	if !ok {
		return src
	}
	w, h := n.Rect.Dx(), n.Rect.Dy()
	for y := range h {
		from, to := y*n.Stride, y*w*4
		for x := range w {
			s, d := from+x*4, to+x*4
			r, g, b, a := n.Pix[s], n.Pix[s+1], n.Pix[s+2], n.Pix[s+3]
			if a == 255 {
				n.Pix[d], n.Pix[d+1], n.Pix[d+2], n.Pix[d+3] = r, g, b, a
				continue
			}
			if a == 0 {
				n.Pix[d], n.Pix[d+1], n.Pix[d+2], n.Pix[d+3] = 0, 0, 0, 0
				continue
			}
			// Exact color.NRGBA.RGBA -> uint8 conversion used by image/draw
			// and Ebitengine. Keep its 16-bit intermediate, including alpha=0.
			n.Pix[d] = uint8(uint32(r) * 0x101 * uint32(a) / 255 >> 8)
			n.Pix[d+1] = uint8(uint32(g) * 0x101 * uint32(a) / 255 >> 8)
			n.Pix[d+2] = uint8(uint32(b) * 0x101 * uint32(a) / 255 >> 8)
			n.Pix[d+3] = a
		}
	}
	return &image.RGBA{Pix: n.Pix[: w*h*4 : w*h*4], Stride: w * 4, Rect: n.Rect}
}
