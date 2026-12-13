package rainui

import "testing"

func TestStationaryBusyOperationsScheduleWithoutInvalidatingSettings(t *testing.T) {
	for _, phase := range []string{"checking", "working", "downloading", "pausing"} {
		t.Run(phase, func(t *testing.T) {
			g := Game{page: 4, pageElapsed: 1, baseBuilds: 3, content: rect{0, 0, 400, 300}}
			s := g.operation("up-xray")
			*s = operationState{phase: phase, seenBuild: 3, buttonBounds: rect{260, 100, 108, 27}, clip: g.content, percent: 1, hasPercent: true}
			// No pointer, backend progress, page-entry transition or check bypass.
			// A stalled download must keep its independent particle pass alive.
			for i := 0; i < 240; i++ {
				g.clock += 1.0 / 60
				g.stepOperations(1.0 / 60)
				if !g.hasVisibleAnimation() {
					t.Fatalf("stationary %s stopped at frame %d", phase, i)
				}
				if g.dirty || g.pointerDirty || g.baseBuilds != 3 {
					t.Fatal("busy animation invalidated cached settings")
				}
			}
			for _, end := range []string{"done", "error", "available", "latest", "idle", "paused"} {
				s.phase = end
				if g.hasVisibleAnimation() {
					t.Fatalf("settled %s keeps animation redraws alive", end)
				}
			}
		})
	}
}

func TestBusyOperationRequiresVisibleOrbInCurrentSettingsBuild(t *testing.T) {
	cases := []struct {
		name         string
		page, seen   int
		button, clip rect
		want         bool
	}{
		{"visible", 4, 3, rect{260, 100, 108, 27}, rect{0, 0, 400, 300}, true},
		{"partly-visible", 4, 3, rect{260, 290, 108, 27}, rect{0, 0, 400, 300}, true},
		{"no-explicit-clip", 4, 3, rect{260, 100, 108, 27}, rect{}, true},
		{"other-page", 1, 3, rect{260, 100, 108, 27}, rect{}, false},
		{"other-category", 4, 2, rect{260, 100, 108, 27}, rect{}, false},
		{"unbuilt", 4, 3, rect{}, rect{}, false},
		{"below-viewport", 4, 3, rect{260, 310, 108, 27}, rect{}, false},
		{"clipped-out", 4, 3, rect{260, 100, 108, 27}, rect{0, 200, 400, 100}, false},
		{"label-visible-orb-clipped", 4, 3, rect{260, 100, 108, 27}, rect{300, 0, 100, 300}, false},
		{"empty-clip-height", 4, 3, rect{260, 100, 108, 27}, rect{0, 110, 400, 0}, false},
		{"disjoint-clip", 4, 3, rect{260, 100, 108, 27}, rect{400, 0, 100, 300}, false},
		{"touching-edge", 4, 3, rect{393, 100, 108, 27}, rect{}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			g := Game{page: c.page, pageElapsed: 1, baseBuilds: 3, content: rect{0, 0, 400, 300}}
			s := g.operation("up-xray")
			*s = operationState{phase: "downloading", seenBuild: c.seen, buttonBounds: c.button, clip: c.clip}
			if _, got := g.visibleOperationOrb(s); got != c.want {
				t.Fatalf("orb visibility = %v, want %v", got, c.want)
			}
			if got := g.hasVisibleAnimation(); got != c.want {
				t.Fatalf("animation scheduling = %v, want %v", got, c.want)
			}
		})
	}
}
