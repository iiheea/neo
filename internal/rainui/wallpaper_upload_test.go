package rainui

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"testing"
)

func TestWallpaperDirectUploadKeepsSourcePixelsAndOrigin(t *testing.T) {
	for _, source := range wallpaperUploadCheckSources() {
		bounds := image.Rectangle{Max: source.Bounds().Size()}
		want := image.NewRGBA(bounds)
		draw.Draw(want, bounds, source, source.Bounds().Min, draw.Src)
		got := make([]byte, len(want.Pix))
		for range 2 {
			fillWallpaperUpload(got, bounds.Dx()*4, source)
			if !bytes.Equal(got, want.Pix) {
				t.Fatalf("direct %T upload changed source pixels or reused decoder bytes", source)
			}
		}
	}
}

func TestWallpaperDirectUploadPreservesRowPadding(t *testing.T) {
	for _, source := range wallpaperUploadCheckSources() {
		bounds := image.Rectangle{Max: source.Bounds().Size()}
		want := image.NewRGBA(bounds)
		draw.Draw(want, bounds, source, source.Bounds().Min, draw.Src)
		for _, padding := range []int{4, 20} {
			stride := 4*bounds.Dx() + padding
			pixels := bytes.Repeat([]byte{73}, stride*(bounds.Dy()+1))
			fillWallpaperUpload(pixels, stride, source)
			for y := range bounds.Dy() {
				if !bytes.Equal(pixels[y*stride:y*stride+4*bounds.Dx()], want.Pix[y*want.Stride:(y+1)*want.Stride]) {
					t.Fatalf("padded %T conversion changed pixels", source)
				}
				for _, x := range pixels[y*stride+4*bounds.Dx() : (y+1)*stride] {
					if x != 73 {
						t.Fatal("conversion wrote the engine's row padding")
					}
				}
			}
		}
	}
}

func BenchmarkWallpaperUploadConversion(b *testing.B) {
	source := image.NewYCbCr(image.Rect(0, 0, 1919, 1277), image.YCbCrSubsampleRatio420)
	for i := range source.Y {
		source.Y[i] = byte(i * 17)
	}
	for i := range source.Cb {
		source.Cb[i], source.Cr[i] = byte(i*31), byte(i*19)
	}
	for _, direct := range []bool{false, true} {
		name := "intermediate-copy"
		if direct {
			name = "direct-upload"
		}
		b.Run(name, func(b *testing.B) {
			upload := make([]byte, source.Rect.Dx()*source.Rect.Dy()*4)
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				if direct {
					fillWallpaperUpload(upload, source.Rect.Dx()*4, source)
				} else {
					intermediate := image.NewRGBA(source.Rect)
					draw.Draw(intermediate, intermediate.Rect, source, source.Rect.Min, draw.Src)
					copy(upload, intermediate.Pix)
				}
			}
		})
	}
}

func TestWallpaperDirectUploadPremultipliesEveryAlpha(t *testing.T) {
	source := image.NewNRGBA(image.Rect(-1, 3, 255, 259))
	for y := range 256 {
		for x := range 256 {
			source.SetNRGBA(x-1, y+3, color.NRGBA{uint8(x), uint8(255 - x), uint8(x ^ 0xa5), uint8(y)})
		}
	}
	want := image.NewRGBA(image.Rect(0, 0, 256, 256))
	draw.Draw(want, want.Rect, source, source.Rect.Min, draw.Src)
	got := make([]byte, len(want.Pix))
	fillWallpaperUpload(got, 256*4, source)
	if !bytes.Equal(got, want.Pix) {
		t.Fatal("direct upload changed premultiplication")
	}
}
