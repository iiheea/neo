package rainui

import (
	"bytes"
	"image"
	"image/color"
	"path"
	"rain/internal/shadowpack"
	"strings"
	"testing"
)

// Independently decode the retained original PNGs through the old production
// crop/conversion path. Generated packs must match every pixel and logical
// bound, including the popover's intentionally preserved full-size origin.
func TestPackedShadowPixelsMatchOriginalPNGs(t *testing.T) {
	entries, err := resources.ReadDir("assets")
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), "-shadow.png") {
			continue
		}
		count++
		t.Run(entry.Name(), func(t *testing.T) {
			data, err := resources.ReadFile(path.Join("assets", entry.Name()))
			if err != nil {
				t.Fatal(err)
			}
			src, _, err := image.Decode(bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			cropped := cropTransparentImage(src)
			b := cropped.Bounds()
			b = image.Rect(b.Min.X/16*16, b.Min.Y/16*16, (b.Max.X+15)/16*16, (b.Max.Y+15)/16*16).Intersect(src.Bounds())
			cropped = src.(interface {
				SubImage(image.Rectangle) image.Image
			}).SubImage(b)
			if entry.Name() == "theme-popover-shadow.png" {
				cropped = src
			}
			expected := consumeDecodedImage(cropped)
			pack, err := resources.Open("assets/" + strings.TrimSuffix(entry.Name(), ".png") + ".shadow")
			if err != nil {
				t.Fatal(err)
			}
			defer pack.Close()
			size, actual, err := shadowpack.Decode(pack)
			if err != nil {
				t.Fatal(err)
			}
			if size != src.Bounds().Size() || actual.Bounds() != expected.Bounds() {
				t.Fatalf("packed geometry differs: %v/%v vs %v/%v", size, actual.Bounds(), src.Bounds().Size(), expected.Bounds())
			}
			b = expected.Bounds()
			for y := b.Min.Y; y < b.Max.Y; y++ {
				for x := b.Min.X; x < b.Max.X; x++ {
					if actual.RGBAAt(x, y) != color.RGBAModel.Convert(expected.At(x, y)).(color.RGBA) {
						t.Fatalf("pixel changed at %d,%d", x, y)
					}
				}
			}
		})
	}
	if count != 6 {
		t.Fatalf("expected six canonical shadow sources, found %d", count)
	}
}

func BenchmarkShadowSourceLoading(b *testing.B) {
	for _, name := range []string{"subscription-shadow", "theme-node-shadow"} {
		b.Run(name+"/png", func(b *testing.B) {
			b.ReportAllocs()
			for range b.N {
				data, err := resources.ReadFile("assets/" + name + ".png")
				if err != nil {
					b.Fatal(err)
				}
				src, _, err := image.Decode(bytes.NewReader(data))
				if err != nil {
					b.Fatal(err)
				}
				cropped := cropTransparentImage(src)
				r := cropped.Bounds()
				r = image.Rect(r.Min.X/16*16, r.Min.Y/16*16, (r.Max.X+15)/16*16, (r.Max.Y+15)/16*16).Intersect(src.Bounds())
				consumeDecodedImage(src.(interface {
					SubImage(image.Rectangle) image.Image
				}).SubImage(r))
			}
		})
		b.Run(name+"/packed", func(b *testing.B) {
			b.ReportAllocs()
			for range b.N {
				data, err := resources.Open("assets/" + name + ".shadow")
				if err != nil {
					b.Fatal(err)
				}
				_, pixels, err := shadowpack.Decode(data)
				data.Close()
				if err != nil || pixels == nil {
					b.Fatalf("decode: %v", err)
				}
			}
		})
	}
}

func TestLeavingSubscriptionsDropsOnlyTheCardShadow(t *testing.T) {
	g := &Game{shadowAssets: map[string]*shadowAsset{
		"subscription-parent-shadow": {},
		"subscription-shadow":        {},
		"theme-popover-shadow":       {},
	}}

	g.releaseSubscriptionCardShadow()

	if _, ok := g.shadowAssets["subscription-shadow"]; ok {
		t.Fatal("subscription card shadow is still retained")
	}
	if _, ok := g.shadowAssets["subscription-parent-shadow"]; !ok {
		t.Fatal("shared parent shadow was released")
	}
	if _, ok := g.shadowAssets["theme-popover-shadow"]; !ok {
		t.Fatal("shadow used outside subscriptions was released")
	}
}

func TestLeavingPageDropsOnlyItsPrivateShadow(t *testing.T) {
	for _, tc := range []struct {
		page    int
		release string
	}{
		{page: 0, release: "theme-mode-shadow"},
		{page: 1, release: "theme-node-shadow"},
	} {
		g := &Game{shadowAssets: map[string]*shadowAsset{
			"theme-lens-shadow": {},
			"theme-mode-shadow": {},
			"theme-node-shadow": {},
		}}
		g.releasePageShadows(tc.page)
		if _, ok := g.shadowAssets[tc.release]; ok {
			t.Fatalf("page %d retained its private shadow %q", tc.page, tc.release)
		}
		if _, ok := g.shadowAssets["theme-lens-shadow"]; !ok {
			t.Fatalf("page %d released the shared chrome shadow", tc.page)
		}
		other := "theme-node-shadow"
		if tc.page == 1 {
			other = "theme-mode-shadow"
		}
		if _, ok := g.shadowAssets[other]; !ok {
			t.Fatalf("page %d released another page's shadow %q", tc.page, other)
		}
	}
}

func TestPopoverShadowReleasesOnlyAfterBothOverlaysSettleClosed(t *testing.T) {
	for _, tc := range []struct {
		name   string
		view   string
		modal  float64
		wall   bool
		wallAt float64
		keep   bool
	}{
		{name: "modal open", view: "ports", modal: 1, keep: true},
		{name: "modal closing", modal: .1, keep: true},
		{name: "wallpaper open", wall: true, wallAt: 1, keep: true},
		{name: "wallpaper closing", wallAt: .1, keep: true},
		{name: "all closed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := &Game{
				shadowAssets:  map[string]*shadowAsset{"theme-popover-shadow": {}},
				modalAnim:     overlayMotion{value: tc.modal},
				wallpaperOpen: tc.wall,
				wallpaperAnim: overlayMotion{value: tc.wallAt},
			}
			g.view.Modal = tc.view
			g.releasePopoverShadowIfIdle()
			_, retained := g.shadowAssets["theme-popover-shadow"]
			if retained != tc.keep {
				t.Fatalf("retained=%v, want %v", retained, tc.keep)
			}
		})
	}
}
