package rainui

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestAppearanceIgnoresRemovedDesktopWidgetFieldsWithoutChangingTheme(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "appearance.json")
	old := []byte(`{"wallpaper":"rain.png","name":"雨","dim":0.2,"shade":0,"cardBlur":0.7,"collapsed":true,"floatingCustom":true,"floatingOpacity":0.8,"floatingBlur":1}`)
	if err := os.WriteFile(path, old, 0600); err != nil {
		t.Fatal(err)
	}
	a, err := loadAppearance(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := appearance{Wallpaper: "rain.png", Name: "雨", Dim: .2, Shade: 0, CardBlur: .7, Collapsed: true}
	if a != want {
		t.Fatalf("theme changed: got %+v want %+v", a, want)
	}
	b, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(b, old) {
		t.Fatal("read unexpectedly rewrote existing appearance", err)
	}
	if err := saveAppearance(dir, a); err != nil {
		t.Fatal(err)
	}
	b, err = os.ReadFile(path)
	if err != nil || bytes.Contains(b, []byte("floating")) {
		t.Fatal("explicit save retained removed fields", err)
	}
	if got, err := loadAppearance(dir); err != nil || got != want {
		t.Fatal("remaining theme did not round trip", got, err)
	}
}

func TestSeedAppearanceDoesNotReapplyRemovedWallpaper(t *testing.T) {
	source, dir := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(source, "wallpapers"), 0700); err != nil {
		t.Fatal(err)
	}
	original := appearance{Wallpaper: "example.png", Name: "Example", Dim: .4, Shade: .16}
	if err := os.WriteFile(filepath.Join(source, "wallpapers", original.Wallpaper), []byte("reference-copy"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := seedAppearance(dir, source, original); err != nil {
		t.Fatal(err)
	}
	original.Wallpaper, original.Name = "", ""
	if err := saveAppearance(dir, original); err != nil {
		t.Fatal(err)
	}
	a, err := loadAppearance(dir)
	if err != nil {
		t.Fatal(err)
	}
	if a.Wallpaper != "" || a.Dim != .4 || a.Shade != .16 {
		t.Fatal("local appearance was lost")
	}
	data, err := os.ReadFile(filepath.Join(source, "wallpapers", "example.png"))
	if err != nil || string(data) != "reference-copy" {
		t.Fatal("reference was changed")
	}
}

func TestAppearancePreservesFullyTransparentCardSetting(t *testing.T) {
	dir := t.TempDir()
	if err := saveAppearance(dir, appearance{Shade: 0, Dim: .4}); err != nil {
		t.Fatal(err)
	}
	got, err := loadAppearance(dir)
	if err != nil || got.Shade != 0 || got.Dim != .4 {
		t.Fatalf("transparent setting replaced by default: %+v %v", got, err)
	}
}

func TestAppearanceCanReplaceInUserConfigDirectory(t *testing.T) {
	base, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp(base, "rain-appearance-replace-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)

	first := appearance{Dim: .2, Shade: .4, CardBlur: .1}
	if err = saveAppearance(dir, first); err != nil {
		t.Fatalf("initial appearance save: %v", err)
	}
	second := appearance{Dim: .6, Shade: .8, CardBlur: .3, Collapsed: true}
	if err = saveAppearance(dir, second); err != nil {
		t.Fatalf("appearance replacement: %v", err)
	}
	got, err := loadAppearance(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got != second {
		t.Fatalf("replacement did not persist latest appearance: got %+v, want %+v", got, second)
	}
}
