package rainui

import (
	"github.com/hajimehoshi/ebiten/v2"
	"time"
)

type disclosureFrame struct {
	Clock, IntervalMS                         float64
	Page                                      int
	CardProgress                              float64
	SheetY, SheetOpacity                      float64
	LayoutBuilds, LayerBuilds, BackdropBuilds int
	Modal                                     string
}

func (v *visualCheck) disclosureSteps(g *Game) {
	g.setPage(2)
	v.steps = []checkStep{
		{.5, "04-subscriptions-collapsed-a", nil},
		{.8, "05-subscriptions-collapsed-b", nil},
		{1, "subscription-opening", func(g *Game) { g.toggleSubscription("preview-a") }},
		{1.7, "06-subscriptions-expanded-a", nil},
		{2, "07-subscriptions-expanded-b", nil},
		{2.05, "subscription-wide-actions", func(g *Game) { g.scrollSubscriptionsToEnd() }},
		{2.2, "subscription-closing", func(g *Game) { g.toggleSubscription("preview-a") }},
		{2.35, "subscription-reversing", func(g *Game) { g.toggleSubscription("preview-a") }},
		{3.1, "", func(g *Game) { g.setPage(0) }},
		{3.6, "sheet-opening", func(g *Game) { g.openModal("nodeSheet", "preview-a") }},
		{4.3, "sheet-open", nil},
		{4.5, "sheet-closing", func(g *Game) { g.closeModal() }},
		{4.6, "sheet-reopening", func(g *Game) { g.openModal("nodeSheet", "preview-a") }},
		{5.3, "sheet-reopened", nil},
		{5.5, "", func(g *Game) { g.closeModal(); g.setPage(4) }},
		{6, "sheet-static-opening", func(g *Game) { g.openModal("nodeSheet", "preview-b") }},
		{7, "sheet-static-open", nil},
		{8, "", func(g *Game) { g.closeModal(); ebiten.SetWindowSize(900, 600); g.setPage(2) }},
		{8.6, "subscription-small-open", nil},
		{9, "", func(g *Game) { g.scroll[2] = 1e6; g.dirty = true }},
		{9.5, "subscription-small-actions", nil},
		{10, "", func(g *Game) { v.finish(g) }},
	}
	v.stepReady = g.clock + v.steps[0].at
}

func (v *visualCheck) checkDisclosureCapture(g *Game, name string) {
	if name != "subscription-wide-actions" {
		return
	}
	if g.w <= 1160 || g.scroll[2] != 0 || g.subscriptionListScroll <= 0 {
		v.failures = append(v.failures, "wide subscription did not use its internal scroll host")
	}
	found := false
	for _, h := range g.hits {
		if h.id == "subAction5-preview-a" {
			found = h.r.h >= 33 && h.r.y+h.r.h <= g.subscriptionViewport.y+g.subscriptionViewport.h
		}
	}
	if !found {
		v.failures = append(v.failures, "wide subscription last action not completely reachable")
	}
}

func (v *visualCheck) trackDisclosureFrame(g *Game) {
	now := time.Now()
	interval := 0.0
	if !v.disclosureLast.IsZero() {
		interval = now.Sub(v.disclosureLast).Seconds() * 1000
	}
	v.disclosureLast = now
	y, a := g.modalAnim.sheetPose()
	v.disclosureTrace = append(v.disclosureTrace, disclosureFrame{g.clock, interval, g.page, g.scene("preview-a").value, y, a, g.nodeSheetLayoutBuilds, g.modalLayerBuilds, g.modalBackdropBuilds, g.view.Modal})
	if g.page == 2 && g.w > 1160 && g.scroll[2] == 0 {
		d := subscriptionGrid(g.content, g.w)
		g.layoutSubscriptions(&d)
		panels := [2]rect{d.list, d.records}
		if v.disclosurePanelSet && panels != v.disclosurePanels {
			v.failures = append(v.failures, "subscription disclosure moved the outer panels")
		}
		v.disclosurePanels, v.disclosurePanelSet = panels, true
	}
}
