package rainui

import (
	"rain/internal/platform"
	"testing"
	"time"
)

func TestWindowsMotionPreferenceStopsDecorativeWakeupsAndRestores(t *testing.T) {
	g := &Game{clock: 12, page: 2, content: rect{w: 500, h: 500}, appearance: appearance{Shade: .3}}
	g.subscriptionCards = []subscriptionPlacement{{box: rect{w: 300, h: 200}}}
	now := time.Now()
	g.applyVisualPreferences(platform.VisualPreferences{Animations: true, Transparency: true}, now)
	if g.reducedMotion() || g.decorativeTime() != 12 || !g.hasVisibleAnimation() {
		t.Fatal("normal animation was suppressed")
	}
	g.applyVisualPreferences(platform.VisualPreferences{}, now.Add(time.Second))
	g.clock = 15
	if !g.reducedMotion() || g.decorativeTime() != 12 || g.hasVisibleAnimation() || g.themeShade() != 1 {
		t.Fatal("disabled decoration kept animating or transparency remained")
	}
	g.modalAnim.target, g.wallpaperAnim.target = 1, 1
	g.rail.target = .5
	g.navTarget, g.settingsTarget = 2, 3
	g.scenes = map[string]*subScene{"a": {disclosure: disclosure{target: 1}}}
	g.controls = map[string]*controlMotion{"hover": {}}
	g.hovered = "hover"
	g.settleReducedMotion()
	if g.modalAnim.value != 1 || g.wallpaperAnim.value != 1 || g.rail.value != .5 || g.navAt != 2 || g.settingsPosition != 3 || g.scenes["a"].value != 1 || g.controls["hover"].hover != 1 {
		t.Fatal("finite transition did not settle")
	}
	g.page = 0
	g.orb = &orb{state: "thinking", clock: 15}
	if !g.hasVisibleAnimation() {
		t.Fatal("real operation feedback disappeared")
	}
	g.orb.state = "idle"
	if g.hasVisibleAnimation() {
		t.Fatal("idle orb kept decorative wakeups")
	}
	g.applyVisualPreferences(platform.VisualPreferences{Animations: true, Transparency: true}, now.Add(2*time.Second))
	if g.reducedMotion() || g.decorativeTime() != 15 || g.themeShade() != .3 {
		t.Fatal("system preferences did not recover")
	}
}
