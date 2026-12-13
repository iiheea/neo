package rainui

import (
	"os"
	"path/filepath"
	"testing"

	"rain/internal/client"
	"rain/internal/model"
	"rain/internal/store"
)

func startupState() model.State {
	s := model.Default()
	s.Subscriptions = []model.Subscription{{ID: "saved", Name: "Saved", URL: "https://example.invalid/sub"}}
	n := model.Node{SubscriptionID: "saved", Name: "Saved node", Protocol: "socks", Server: "192.0.2.1", Port: 1080}
	if err := n.Normalize(); err != nil {
		panic(err)
	}
	s.Nodes = []model.Node{n}
	s.SelectedID = n.ID
	s.PrimarySubscriptionID = "saved"
	return s
}

func TestOrdinaryWindowLoadsSavedAccount(t *testing.T) {
	dir := t.TempDir()
	want := startupState()
	if err := store.Save(dir, want); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "state.json")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	g, err := New(dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if g.automated() {
		t.Fatal("ordinary startup took isolated path")
	}
	if err := validateStartupView(want, g.view); err != nil {
		g.Close()
		t.Fatal(err)
	}
	g.controller.Poll()
	if err := validateStartupView(want, g.controller.View()); err != nil {
		g.Close()
		t.Fatal(err)
	}
	g.Close()
	after, err := os.ReadFile(path)
	if err != nil || string(before) != string(after) {
		t.Fatal("ordinary startup changed saved account")
	}
}

func TestStartupCheckCapturesEveryNormalPage(t *testing.T) {
	want := []string{"normal-startup.png", "nodes.png", "subscriptions.png", "logs.png", "settings.png"}
	for page, name := range want {
		got, ok := startupPageCaptureName(page)
		if !ok || got != name {
			t.Fatalf("page %d capture: got %q, %t; want %q", page, got, ok, name)
		}
	}
	if _, ok := startupPageCaptureName(-1); ok {
		t.Fatal("negative page index produced a capture name")
	}
	if _, ok := startupPageCaptureName(len(want)); ok {
		t.Fatal("out-of-range page index produced a capture name")
	}
}

func TestStartupRejectsEmptyOrChangedUIView(t *testing.T) {
	want := startupState()
	if err := validateStartupView(want, client.View{State: want}); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"empty", "selected", "primary", "node", "subscription"} {
		t.Run(kind, func(t *testing.T) {
			got := startupState()
			switch kind {
			case "empty":
				got = model.Default()
			case "selected":
				got.SelectedID = ""
			case "primary":
				got.PrimarySubscriptionID = ""
			case "node":
				got.Nodes[0].Name = "different"
			case "subscription":
				got.Subscriptions[0].URL = "https://example.invalid/changed"
			}
			if validateStartupView(want, client.View{State: got}) == nil {
				t.Fatal("mismatched UI accepted")
			}
		})
	}
}

func TestOrdinaryWindowRejectsUnreadableState(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	before := []byte(`{"version":1,"nodes":broken}`)
	if err := os.WriteFile(path, before, 0600); err != nil {
		t.Fatal(err)
	}
	if g, err := New(dir, Options{}); err == nil {
		g.Close()
		t.Fatal("failed data load was shown as an empty account")
	}
	after, err := os.ReadFile(path)
	if err != nil || string(before) != string(after) {
		t.Fatal("failed startup changed original state")
	}
}

func TestMissingWallpaperRemainsRemovable(t *testing.T) {
	dir := t.TempDir()
	a := appearance{Wallpaper: "missing.png", Name: "Original", Dim: .4, Shade: 0}
	if err := saveAppearance(dir, a); err != nil {
		t.Fatal(err)
	}
	g, err := New(dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	if g.wallpaper != nil || g.appearance != a || g.view.Notice == "" {
		t.Fatal("missing wallpaper was silently discarded")
	}
	g.removeWallpaper()
	loaded, err := loadAppearance(dir)
	if err != nil || loaded.Wallpaper != "" || loaded.Dim != a.Dim || loaded.Shade != a.Shade {
		t.Fatal("missing wallpaper could not be removed without losing settings")
	}
}
