package rainui

import (
	"bytes"
	"image"
	"image/draw"
	"strings"
	"testing"
)

func TestConsumedEmbeddedDecodersKeepPixels(t *testing.T) {
	entries, err := resources.ReadDir("assets")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".png") {
			continue
		}
		t.Run(entry.Name(), func(t *testing.T) {
			b, err := resources.ReadFile("assets/" + entry.Name())
			if err != nil {
				t.Fatal(err)
			}
			src, _, err := image.Decode(bytes.NewReader(b))
			if err != nil {
				t.Fatal(err)
			}
			want := image.NewRGBA(src.Bounds())
			draw.Draw(want, want.Bounds(), src, src.Bounds().Min, draw.Src)
			converted := consumeDecodedImage(src)
			got := image.NewRGBA(converted.Bounds())
			draw.Draw(got, got.Bounds(), converted, converted.Bounds().Min, draw.Src)
			if got.Rect != want.Rect || !bytes.Equal(got.Pix, want.Pix) {
				t.Fatal("upload buffer reuse changed embedded asset pixels")
			}
		})
	}
	other := image.NewRGBA(image.Rect(-2, -1, 7, 5))
	if consumeDecodedImage(other) != other {
		t.Fatal("non-NRGBA ownership changed")
	}
}

func TestConsumedDecoderMatchesEveryChannelAndAlpha(t *testing.T) {
	for _, cropped := range []bool{false, true} {
		src := image.NewNRGBA(image.Rect(0, 0, 260, 258))
		if cropped {
			src = src.SubImage(image.Rect(2, 1, 258, 257)).(*image.NRGBA)
		} else {
			src = image.NewNRGBA(image.Rect(0, 0, 256, 256))
		}
		for y := range 256 {
			for x := range 256 {
				i := y*src.Stride + x*4
				src.Pix[i], src.Pix[i+1], src.Pix[i+2], src.Pix[i+3] = uint8(x), uint8(255-x), uint8(x^0xa5), uint8(y)
			}
		}
		want := image.NewRGBA(src.Rect)
		draw.Draw(want, want.Bounds(), src, src.Bounds().Min, draw.Src)
		original := &src.Pix[0]
		got := consumeDecodedImage(src).(*image.RGBA)
		if &got.Pix[0] != original || got.Bounds() != want.Bounds() || got.Stride != want.Stride || !bytes.Equal(got.Pix, want.Pix) {
			t.Fatalf("cropped=%v: decoded upload lost storage or changed pixel bytes", cropped)
		}
	}
}

func BenchmarkDecodedUploadConversion(b *testing.B) {
	// Include opaque, transparent and translucent pixels instead of only the
	// fast all-zero initialization case. Each iteration owns a fresh copy.
	pixels := make([]byte, 1919*1277*4)
	for i := 0; i < len(pixels); i += 4 {
		pixels[i], pixels[i+1], pixels[i+2] = uint8(i/4), uint8(i/128), uint8(i/733)
		pixels[i+3] = []uint8{0, 255, 255, 255, 128, 36, 221, 255}[i/4%8]
	}
	for _, consume := range []bool{false, true} {
		name := "full-copy"
		if consume {
			name = "owned-buffer"
		}
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				src := image.NewNRGBA(image.Rect(0, 0, 1919, 1277))
				copy(src.Pix, pixels)
				if consume {
					consumeDecodedImage(src)
				} else {
					dst := image.NewRGBA(src.Rect)
					draw.Draw(dst, dst.Rect, src, src.Rect.Min, draw.Src)
				}
			}
		})
	}
}
