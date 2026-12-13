package ebiten

import (
	"errors"
	"image"
	"testing"
)

func TestRainDirectPixelInitializerRejectsInvalidInput(t *testing.T) {
	calls := 0
	fill := func([]byte) error { calls++; return nil }
	for _, bounds := range []image.Rectangle{{}, image.Rect(0, 0, 0, 5), {Max: image.Pt(int(^uint(0)>>1), 2)}} {
		if img, err := NewUnmanagedImageFromPixels(bounds, fill); err == nil || img != nil {
			t.Fatalf("invalid bounds accepted: %v", bounds)
		}
	}
	if img, err := NewUnmanagedImageFromPixels(image.Rect(0, 0, 2, 2), nil); err == nil || img != nil {
		t.Fatal("nil pixel decoder accepted")
	}
	if calls != 0 {
		t.Fatal("decoder called for invalid geometry")
	}
}

func TestRainDirectPixelInitializerReturnsDecoderError(t *testing.T) {
	want := errors.New("corrupt pixel source")
	calls := 0
	img, err := NewUnmanagedImageFromPixels(image.Rect(16, 32, 48, 64), func(pixels []byte) error {
		calls++
		if len(pixels) != 32*32*4 {
			t.Fatalf("incorrect destination length: %d", len(pixels))
		}
		pixels[0] = 71
		return want
	})
	if img != nil || !errors.Is(err, want) || calls != 1 {
		t.Fatalf("decoder result changed: img=%v err=%v calls=%d", img, err, calls)
	}
}

func TestRainDirectPixelInitializerPreservesPanic(t *testing.T) {
	defer func() {
		if recover() != "decoder panic" {
			t.Fatal("decoder panic was not preserved")
		}
	}()
	_, _ = NewUnmanagedImageFromPixels(image.Rect(0, 0, 2, 2), func([]byte) error { panic("decoder panic") })
}

func TestRainRegularPixelWriterRejectsInvalidInputBeforeCallingSource(t *testing.T) {
	calls := 0
	fill := func([]byte, int) { calls++ }
	for _, size := range []image.Point{{0, 5}, {5, 0}, {-1, 5}, {int(^uint(0) >> 1), 2}, {2, int(^uint(0) >> 1)}} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("regular pixel writer accepted invalid dimensions %v", size)
				}
			}()
			NewImageFromPixelWriter(size.X, size.Y, fill)
		}()
	}
	func() {
		defer func() {
			if recover() == nil {
				t.Error("regular pixel writer accepted a nil writer")
			}
		}()
		NewImageFromPixelWriter(2, 2, nil)
	}()
	if calls != 0 {
		t.Fatal("invalid geometry invoked the source")
	}
}
