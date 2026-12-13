package graphics

import "testing"

func TestCompactStoragePreservesLegacyViewportAndDefaultBackends(t *testing.T) {
	previous := compactTextureStorage.Load()
	defer compactTextureStorage.Store(previous)
	for _, enabled := range []bool{false, true} {
		compactTextureStorage.Store(enabled)
		for _, x := range []int{1, 15, 16, 17, 63, 64, 65, 182, 273, 326, 640, 1280, 1913, 16384} {
			legacy := 16
			for legacy < x {
				legacy *= 2
			}
			if got := InternalImageSize(x); got != legacy {
				t.Fatalf("viewport changed with policy=%v at %d: %d vs %d", enabled, x, got, legacy)
			}
			want := legacy
			if enabled {
				want = max(16, x)
			}
			if got := TextureImageSize(x); got != want {
				t.Fatalf("texture policy=%v at %d: %d vs %d", enabled, x, got, want)
			}
		}
	}
}

func TestCompactStorageRejectsInvalidDimensionsInBothPolicies(t *testing.T) {
	previous := compactTextureStorage.Load()
	defer compactTextureStorage.Store(previous)
	for _, enabled := range []bool{false, true} {
		compactTextureStorage.Store(enabled)
		for _, x := range []int{0, -1} {
			func() {
				defer func() {
					if recover() == nil {
						t.Errorf("policy=%v accepted invalid dimension %d", enabled, x)
					}
				}()
				TextureImageSize(x)
			}()
		}
	}
}
