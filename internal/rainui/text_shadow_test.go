package rainui

import (
	"testing"

	"github.com/hajimehoshi/ebiten/v2"
)

func TestTextShadowNoneSuppressesWallpaperShadow(t *testing.T) {
	g := &Game{wallpaper: new(ebiten.Image)}
	g.textShadowMode = textShadowInherited
	if blur, opacity := g.textShadowStyle(); blur != 4 || opacity != .65 {
		t.Fatalf("test precondition failed: wallpaper shadow is blur=%v opacity=%v", blur, opacity)
	}
	g.textShadowMode = textShadowNone
	if blur, opacity := g.textShadowStyle(); blur != 0 || opacity != 0 {
		t.Fatalf("text shadow override still paints a black halo: blur=%v opacity=%v", blur, opacity)
	}
}
