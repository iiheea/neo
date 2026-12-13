package rainui

import "testing"

func TestPopupScrollClampsBeforePaintAndStopsAtBoundaries(t *testing.T) {
	g := &Game{popupScroll: 1e6}
	g.setPopupViewport(rect{20, 60, 700, 240}, 1240)
	if g.popupScroll != 1000 {
		t.Fatal("stale offset was not clamped before paint")
	}
	for range 500 {
		if g.scrollPopup(-1) || g.popupScroll != 1000 {
			t.Fatal("bottom overscroll dirtied/moved the frame")
		}
	}
	if !g.scrollPopup(1) || g.popupScroll != 962 {
		t.Fatal("reverse wheel must scroll immediately")
	}
	for range 500 {
		g.scrollPopup(1)
	}
	if g.popupScroll != 0 || g.scrollPopup(1) {
		t.Fatal("top overscroll")
	}
	if !g.scrollPopup(-.25) || g.popupScroll != 9.5 {
		t.Fatal("precision wheel lost")
	}
}

func TestPopupScrollUpdatesForFilteringAndResizing(t *testing.T) {
	g := &Game{}
	g.setPopupViewport(rect{0, 0, 700, 200}, 1200)
	g.scrollPopup(-100)
	g.setPopupViewport(rect{0, 0, 700, 200}, 90)
	if g.popupScroll != 0 || g.scrollPopup(-1) {
		t.Fatal("filtered short list retained scroll")
	}
	g.setPopupViewport(rect{0, 0, 700, 200}, 1200)
	if !g.scrollPopup(-100) || g.popupScroll != 1000 {
		t.Fatal("expanded content did not scroll")
	}
	g.setPopupViewport(rect{0, 0, 700, 500}, 1200)
	if g.popupScroll != 700 || g.scrollPopup(-1) {
		t.Fatal("resized viewport retained overscroll")
	}
}

func TestFullyOpenSubscriptionActionsAreOpaqueAndStationary(t *testing.T) {
	for _, full := range []float64{240, 450, 738.5} {
		for _, remaining := range []float64{0, 6, 14, 20, 36} {
			bottom := full - remaining
			if reveal := subscriptionActionReveal(full, bottom, full); reveal != 1 {
				t.Fatalf("full=%g remaining=%g reveal=%g", full, remaining, reveal)
			}
			previous := 0.0
			for i := 0; i <= 1000; i++ {
				r := subscriptionActionReveal(full*float64(i)/1000, bottom, full)
				if r < previous || r < 0 || r > 1 {
					t.Fatal("reveal is not bounded and monotonic")
				}
				previous = r
			}
		}
	}
}
