package rainui

import (
	"rain/internal/model"
	"testing"
)

func TestDashboardBreakpointsAndLongContentRemainReachable(t *testing.T) {
	for _, width := range []float64{900, 1160, 1161, 1280, 1920} {
		area := rect{225, 58, width - 235, 732}
		d := dashboardGrid(area, width, 218, 220)
		boxes := []rect{d.hero, d.mode, d.telemetry, d.groups}
		boxes = append(boxes, d.speed[:]...)
		boxes = append(boxes, d.toggle[:]...)
		boxes = append(boxes, d.info[:]...)
		for i, b := range boxes {
			if b.w <= 0 || b.h <= 0 || b.x < area.x-.01 || b.x+b.w > area.x+area.w+.01 || b.y+b.h > area.y+d.height+.01 {
				t.Fatalf("width %v card %d escapes layout: %+v", width, i, b)
			}
		}
		for i, a := range boxes {
			for j := i + 1; j < len(boxes); j++ {
				if a.intersects(boxes[j]) {
					t.Fatalf("width %v cards %d/%d overlap", width, i, j)
				}
			}
		}
		if d.info[1].h < 220 {
			t.Fatal("long name did not expand its information row")
		}
	}
}

func TestSubscriptionDetailsMatchSourceBoxModel(t *testing.T) {
	fields := []subscriptionField{{"Name", nil, 57.75}, {"URL", nil, 115.5}, {"Remaining", nil, 19.25}, {"Usage", nil, 19.25}, {"Regions", nil, 38.5}, {"Updated", nil, 19.25}}
	height := subscriptionDetailsHeight(fields)
	// CSS .nr-fields: 1px border + 18px padding, 12px row gaps;
	// .nr-actions: 19px margin, 1px border, 18px padding, 3x34 + 2x8;
	// .nr-details: 22px bottom padding. Browser source geometry, not a
	// requirement to add an arbitrary reveal spacer to the final card.
	if height != 526.5 {
		t.Fatalf("source detail height mismatch: %v", height)
	}
	plain := make([]subscriptionField, 6)
	for i := range plain {
		plain[i].height = 19.25
	}
	if got := subscriptionDetailsHeight(plain); got != 372.5 {
		t.Fatalf("source normal detail height mismatch: %v", got)
	}
}

func TestSubscriptionExpansionUsesOriginalScrollContainer(t *testing.T) {
	f, err := loadFonts()
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	for _, width := range []float64{900, 1160, 1161, 1280, 1920} {
		g := &Game{fonts: f, scale: 1, w: width, content: rect{225, 58, width - 235, 532}, scenes: map[string]*subScene{}}
		g.view.State = model.Default()
		g.view.State.Subscriptions = []model.Subscription{{ID: "a", Name: "Rain · Tokyo", URL: "https://example.invalid/tokyo"}, {ID: "b", Name: "Rain · Seattle", URL: "https://example.invalid/seattle"}}
		d := subscriptionGrid(g.content, g.w)
		g.layoutSubscriptions(&d)
		if g.subscriptionCards[0].box.h != 230 {
			t.Fatalf("width %v closed article does not reserve the requested larger type: %+v", width, g.subscriptionCards[0].box)
		}
		closedHeight := g.totalHeight
		closedList, closedRecords := d.list, d.records
		g.scene("a").value = 1
		d = subscriptionGrid(g.content, g.w)
		g.layoutSubscriptions(&d)
		a, b := g.subscriptionCards[0].box, g.subscriptionCards[1].box
		// Requested 13px detail type uses 22px rows; retain all source gaps,
		// action heights, borders and padding, including natural URL wrapping.
		expected := 230.0 + 257
		for _, field := range g.scene("a").fields {
			expected += float64(max(1, len(field.lines))) * 22
		}
		if a.h != expected {
			t.Fatalf("width %v open article does not fit its painted lines: got %v want %v", width, a.h, expected)
		}
		if a.intersects(b) {
			t.Fatalf("width %v expanding article overlaps next article", width)
		}
		if width <= 1160 && g.totalHeight <= closedHeight {
			t.Fatalf("width %v expansion did not grow page", width)
		}
		if width > 1160 && (d.list != closedList || d.records != closedRecords || g.totalHeight != closedHeight) {
			t.Fatalf("width %v card disclosure resized surrounding panels", width)
		}
		if width <= 1160 && a.y+a.h > d.list.y+d.list.h {
			t.Fatalf("width %v article escapes its natural parent", width)
		}
		if width <= 1160 && d.records.y < d.list.y+d.list.h+11 {
			t.Fatalf("records did not follow growing list")
		}
		if width > 1160 {
			if d.list.y+d.list.h != g.content.y+g.content.h || d.records.y+d.records.h != g.content.y+g.content.h {
				t.Fatalf("width %v outer panels do not end at original viewport", width)
			}
			g.subscriptionListScroll = 1e6
		} else {
			g.scroll[2] = 1e6
		}
		d = subscriptionGrid(g.content, g.w)
		g.layoutSubscriptions(&d)
		last := g.subscriptionCards[len(g.subscriptionCards)-1].box
		if last.y+last.h > g.subscriptionViewport.y+g.subscriptionViewport.h {
			t.Fatalf("width %v last card bottom is not reachable", width)
		}
		g.scene("a").value = 0
		d = subscriptionGrid(g.content, g.w)
		g.layoutSubscriptions(&d)
		if g.totalHeight != closedHeight || g.scroll[2] > max(0, g.totalHeight-g.content.h) {
			t.Fatalf("width %v closing left an empty scroll range", width)
		}
		if g.subscriptionListScroll > max(0, g.subscriptionListHeight-g.subscriptionViewport.h) {
			t.Fatal("closing retained an invalid inner scroll offset")
		}
	}
}

func TestFocusSwitchMatchesEndpointsAndHasGentleOvershoot(t *testing.T) {
	if focusEase(0) != 0 || focusEase(1) != 1 {
		t.Fatal("wrong endpoints")
	}
	peak := 0.0
	for i := range 101 {
		peak = max(peak, focusEase(float64(i)/100))
	}
	if peak <= 1 || peak > 1.1 {
		t.Fatalf("incorrect overshoot %v", peak)
	}
	s := switchMotion{from: 0, target: 1}
	for range 12 {
		s.step(1.0 / 60)
	}
	before := s.value
	s.from, s.target, s.elapsed = s.value, 0, 0
	s.step(1.0 / 60)
	if s.value >= before || before-s.value > .3 {
		t.Fatal("switch reversal jumped")
	}
	for range 60 {
		s.step(1.0 / 60)
	}
	if s.value != 0 {
		t.Fatal("switch did not settle")
	}
}
