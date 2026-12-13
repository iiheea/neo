package rainui

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

// Accepted lossless inputs must reach the renderer without a hidden resolution
// cap. In particular, a one-pixel alternating pattern must not be resampled at
// import time; the later cover filter is responsible for viewport sampling.
func TestWallpaperDecodePreservesAcceptedSourcePixels(t *testing.T) {
	for _, size := range []image.Point{{2048, 3}, {2051, 3}, {3, 2051}, {4097, 5}} {
		t.Run(size.String(), func(t *testing.T) {
			source := image.NewNRGBA(image.Rectangle{Max: size})
			for y := range size.Y {
				for x := range size.X {
					source.SetNRGBA(x, y, color.NRGBA{R: uint8(x * 131), G: uint8(y*71 + x), B: uint8(x ^ y), A: uint8((x + y) * 47)})
				}
			}
			path := filepath.Join(t.TempDir(), "source.png")
			file, err := os.Create(path)
			if err != nil {
				t.Fatal(err)
			}
			encodeErr := png.Encode(file, source)
			closeErr := file.Close()
			if encodeErr != nil {
				t.Fatal(encodeErr)
			}
			if closeErr != nil {
				t.Fatal(closeErr)
			}
			decoded, err := decodeWallpaper(path)
			if err != nil {
				t.Fatal(err)
			}
			if decoded.Bounds() != source.Bounds() {
				t.Fatalf("accepted source was resized: got %v, want %v", decoded.Bounds(), source.Bounds())
			}
			for y := range size.Y {
				for x := range size.X {
					got := color.NRGBAModel.Convert(decoded.At(x, y)).(color.NRGBA)
					if want := source.NRGBAAt(x, y); got != want {
						t.Fatalf("source pixel changed at (%d,%d): got %v, want %v", x, y, got, want)
					}
				}
			}
		})
	}
}

func TestWallpaperDecodeKeepsInputLimits(t *testing.T) {
	for _, size := range []image.Point{{12001, 1}, {1, 12001}, {6001, 4000}} {
		t.Run(size.String(), func(t *testing.T) {
			// The decoder must reject the dimensions from the header before
			// allocating or decoding the full image.
			path := filepath.Join(t.TempDir(), "oversized.png")
			file, err := os.Create(path)
			if err != nil {
				t.Fatal(err)
			}
			source := image.NewGray(image.Rectangle{Max: size})
			encodeErr := png.Encode(file, source)
			closeErr := file.Close()
			if encodeErr != nil {
				t.Fatal(encodeErr)
			}
			if closeErr != nil {
				t.Fatal(closeErr)
			}
			if _, err := decodeWallpaper(path); err == nil {
				t.Fatal("oversized input was accepted")
			}
		})
	}
}
