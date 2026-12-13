// From Uiverse.io by Novaxlo - https://uiverse.io/Novaxlo/sour-seahorse-34
// MIT License, Copyright (c) Novaxlo (Novaxlo)
// Port of the production cards.jsx / subscription-cards.css, with decorative
// layers bounded independently from the normally flowing information.
package rainui

import (
	"fmt"
	"image/color"
	"math"
	"rain/internal/model"
	"strings"
	"time"

	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/text/v2"
)

type subscriptionField struct {
	title  string
	lines  []string
	height float64
}

type subscriptionPlacement struct {
	index                           int
	box                             rect
	titleHeight, collapsed, details float64
}

// Formal CSS: 1px article border, 20px trigger padding, 48px minimum title,
// 8px amount margin, 67px amount, 12px metadata margin, 16px metadata,
// 13px footer margin and a 14px footer. The trigger is 218px, article 220px.
const subscriptionSummaryHeight = 228.0
const subscriptionBadgeWidth = 45.0 * .94

func (s *subScene) advanceMotion(dt float64, viewport rect) {
	// CSS pauses rain only once disclosure has finished closing. Returning to
	// the card continues this clock, rather than jumping to the app's clock.
	rainRunning := s.value > 0 || s.target > 0
	s.step(dt)
	if !s.r.intersects(viewport) {
		return
	}
	if rainRunning {
		s.rainTime += dt
	}
}

func (g *Game) subscriptionNodeCount(id string) int {
	if g.subscriptionCounts == nil || g.countsRevision != g.view.Revision {
		if g.subscriptionCounts == nil {
			g.subscriptionCounts = map[string]int{}
		} else {
			clear(g.subscriptionCounts)
		}
		for _, n := range g.view.State.Nodes {
			g.subscriptionCounts[n.SubscriptionID]++
		}
		g.countsRevision = g.view.Revision
	}
	return g.subscriptionCounts[id]
}

func (g *Game) drawSubscriptionHeader(dst *ebiten.Image) {
	r := g.content
	d := subscriptionGrid(r, g.w)
	g.layoutSubscriptions(&d)
	g.prepareSubscriptionMaterial()
	layer := g.clip(dst, r)
	offset := g.scroll[2]
	r.y -= offset
	for _, box := range []*rect{&d.usage, &d.schedule, &d.list, &d.records} {
		box.y -= offset
	}
	g.label(layer, fmt.Sprintf("%d 份订阅 · %d 个节点", len(g.view.State.Subscriptions), len(g.view.State.Nodes)), r.x+2, r.y+7, 13, text3)
	addW := g.weightedWidth("＋ 添加订阅", 13, 600, false) + 20
	exportW := g.weightedWidth("导出 CSV", 13, 600, false) + 20
	updateW := g.weightedWidth("更新全部", 13, 600, false) + 20
	x := r.x + r.w - addW - exportW - updateW - 16
	g.button(layer, "updateAllSubscriptions", "更新全部", rect{x, r.y, updateW, 27}, g.controller.UpdateAll, false)
	x += updateW + 8
	g.button(layer, "exportUsage", "导出 CSV", rect{x, r.y, exportW, 27}, g.exportUsage, false)
	x += exportW + 8
	g.button(layer, "addSubscription", "＋ 添加订阅", rect{x, r.y, addW, 27}, func() { g.openModal("subscription", "") }, true)
	g.drawSubscriptionUsage(layer, d.usage)
	g.drawSubscriptionPlan(layer, d.schedule)
	g.recordViewport = rect{}
	if d.records.intersects(g.content) {
		g.drawSubscriptionRecords(layer, d.records)
	}
	g.subscriptionParentGlass(layer, d.list)
	g.strong(layer, "已配置订阅", d.list.x+16, d.list.y+14, 14, text2)
}

func (g *Game) prepareSubscription(s model.Subscription, width float64) *subScene {
	scene := g.scene(s.ID)
	if scene.layoutWidth == width && scene.name == s.Name && scene.address == s.URL && scene.updated == s.UpdatedAt && scene.quota == s.Quota && scene.layoutRevision == g.view.Revision {
		return scene
	}
	scene.layoutWidth, scene.name, scene.address, scene.updated = width, s.Name, s.URL, s.UpdatedAt
	scene.quota = s.Quota
	scene.layoutRevision = g.view.Revision
	scene.titleLines = g.wrapStrong(s.Name, 17, width-42-subscriptionBadgeWidth-12)
	stamp := "尚未更新"
	if !s.UpdatedAt.IsZero() {
		stamp = s.UpdatedAt.Format("2006/01/02 15:04")
	}
	remaining := "订阅未提供总量"
	if s.Quota.Total != nil && *s.Quota.Total > 0 {
		remaining = "订阅未提供用量"
		if used, ok := s.Quota.Used(); ok {
			remaining = formatGB(max(0, float64(*s.Quota.Total)-used))
		}
	}
	regionNames := []string{}
	seen := map[string]bool{}
	for _, n := range g.view.State.Nodes {
		if n.SubscriptionID == s.ID {
			code := model.NameRegion(n.Name)
			if code != "other" && !seen[code] {
				seen[code] = true
				regionNames = append(regionNames, model.RegionDisplay(code))
			}
		}
	}
	regions := "未提供"
	if len(regionNames) > 0 {
		regions = strings.Join(regionNames, " · ")
	}
	rows := [][2]string{{"订阅名称", s.Name}, {"订阅地址", s.URL}, {"剩余流量", remaining}, {"上传 / 下载", formatCounter(s.Quota.Upload) + " / " + formatCounter(s.Quota.Download)}, {"覆盖地区", regions}, {"最近更新", stamp}}
	scene.fields = nil
	for _, row := range rows {
		lines := g.wrap(row[1], 13, width-42-74)
		scene.fields = append(scene.fields, subscriptionField{row[0], lines, max(22, float64(len(lines))*22)})
	}
	return scene
}

func subscriptionDetailsHeight(fields []subscriptionField) float64 {
	h := 19.0
	for i, f := range fields {
		if i > 0 {
			h += 12
		}
		h += f.height
	}
	// nr-actions: margin-top:19, border-top:1, padding-top:18; three
	// 34px rows and two 8px gaps. nr-details: padding-bottom:22.
	return h + 19 + 1 + 18 + 3*34 + 2*8 + 22
}

func intersectRect(a, b rect) rect {
	x, y := max(a.x, b.x), max(a.y, b.y)
	return rect{x, y, max(0, min(a.x+a.w, b.x+b.w)-x), max(0, min(a.y+a.h, b.y+b.h)-y)}
}

func (g *Game) toggleSubscription(id string) {
	scene := g.scene(id)
	open := scene.target == 0
	for key, other := range g.scenes {
		target := 0.0
		if key == id && open {
			target = 1
		}
		if other.target != target {
			other.to(target)
		}
	}
	g.dirty = true
}

func (g *Game) layoutSubscriptions(d *subscriptionLayout) {
	// Content-dependent flex wrapping uses actual painted font widths. The
	// source shell measured 130px / 40px with its ordinary single-line values.
	headH, _ := g.subscriptionUsageHeader(d.usage.w)
	delta := headH - 16
	d.usage.h += delta
	d.schedule.y += delta
	d.list.y += delta
	_, planH := g.subscriptionPlanLayout(d.schedule.w)
	d.schedule.h = planH
	d.list.y += planH - 40
	// Parent padding:14px 16px; heading + 10px margin. Host padding:
	// 12px 7px 22px and the source's measured 10px thin scrollbar gutter.
	list := rect{d.list.x + 23, d.list.y + 52, d.list.w - 46 - 10, 0}
	columns := max(1, int((list.w+16)/(280+16)))
	// CSS auto-fit collapses unused tracks, unlike auto-fill.
	columns = min(columns, max(1, len(g.view.State.Subscriptions)))
	if g.w <= 620 {
		columns = 1
	}
	cellW := cssFloor((list.w - float64(columns-1)*16) / float64(columns))
	cardW := min(326, cellW)
	rowY := list.y
	g.subscriptionCards = g.subscriptionCards[:0]
	for start := 0; start < len(g.view.State.Subscriptions); start += columns {
		end := min(start+columns, len(g.view.State.Subscriptions))
		titleHeight := 48.0
		for i := start; i < end; i++ {
			scene := g.prepareSubscription(g.view.State.Subscriptions[i], cardW)
			titleHeight = max(titleHeight, float64(len(scene.titleLines))*24)
		}
		rowHeight := 0.0
		for i := start; i < end; i++ {
			s := g.view.State.Subscriptions[i]
			scene := g.scene(s.ID)
			collapsed := 2 + subscriptionSummaryHeight + titleHeight - 48 + g.subscriptionSummary(s, cardW).extraHeight
			details := subscriptionDetailsHeight(scene.fields)
			collapsed += g.subscriptionFeedbackHeight(scene, cardW)
			box := rect{list.x + float64(i-start)*(cellW+16) + cssFloor((cellW-cardW)/2), rowY, cardW, collapsed + scene.value*details}
			g.subscriptionCards = append(g.subscriptionCards, subscriptionPlacement{i, box, titleHeight, collapsed, details})
			rowHeight = max(rowHeight, box.h)
		}
		rowY += rowHeight + 18
	}
	if len(g.view.State.Subscriptions) == 0 {
		rowY = list.y + 140
	}
	if g.w <= 1160 {
		// Source narrow breakpoint flows naturally through the whole page.
		d.list.h = max(0, rowY-18+22+14-d.list.y)
		d.records = rect{d.list.x, d.list.y + d.list.h + 11, d.list.w, 245}
		g.totalHeight = max(g.content.h, d.records.y+d.records.h-g.content.y+10)
		g.scroll[2] = clamp(g.scroll[2], 0, max(0, g.totalHeight-g.content.h))
		g.subscriptionListScroll = 0
		g.subscriptionViewport = g.content
	} else {
		// Source wide grid's last track is minmax(0,1fr). Disclosure grows
		// the host's scrollable content, never the outer panels or page.
		d.list.h = max(0, g.content.y+g.content.h-d.list.y)
		g.totalHeight, g.scroll[2] = g.content.h, 0
		g.subscriptionViewport = intersectRect(subscriptionListHost(d.list), g.content)
	}
	g.subscriptionListHeight = max(0, rowY-18+22-(d.list.y+40))
	g.subscriptionListScroll = clamp(g.subscriptionListScroll, 0, max(0, g.subscriptionListHeight-g.subscriptionViewport.h))
	for i := range g.subscriptionCards {
		g.subscriptionCards[i].box.y -= g.scroll[2] + g.subscriptionListScroll
		p := g.subscriptionCards[i]
		g.scene(g.view.State.Subscriptions[p.index].ID).r = p.box
	}
}

func subscriptionListHost(panel rect) rect {
	// Measured source host: panel padding 14px 16px, 16px heading and
	// 10px margin. Bottom padding is 14px; the host owns its own 22px inset.
	return rect{panel.x + 16, panel.y + 40, panel.w - 32, max(0, panel.h-54)}
}

func (g *Game) scrollSubscriptionsToEnd() {
	if g.w > 1160 {
		g.subscriptionListScroll = max(0, g.subscriptionListHeight-g.subscriptionViewport.h)
	} else {
		g.scroll[2] = max(0, g.totalHeight-g.content.h)
	}
	g.dirty = true
}

func (g *Game) drawSubscriptions(dst *ebiten.Image) {
	if g.pressed == "" && g.subscriptionPressLayer != nil {
		g.subscriptionPressLayer.Dispose()
		g.subscriptionPressLayer = nil
	}
	viewport := g.subscriptionViewport
	oldClip := g.hitClip
	g.hitClip = viewport
	defer func() { g.hitClip = oldClip }()
	// The wide source scroll host and narrow whole-page viewport have distinct
	// boundaries. Keep shadows/padding inside their original scrolling layer.
	layer := g.clip(dst, viewport)
	for _, p := range g.subscriptionCards {
		if !p.box.intersects(viewport) {
			scene := g.scene(g.view.State.Subscriptions[p.index].ID)
			if scene.information != nil {
				scene.information.Dispose()
				scene.releaseInfoParts()
				scene.information = nil
				scene.informationHits = nil
			}
			continue
		}
		s := g.view.State.Subscriptions[p.index]
		if g.pressed == "subscription"+s.ID && ebiten.IsMouseButtonPressed(ebiten.MouseButtonLeft) {
			bounds := pixelBounds(p.box.inset(-84), g.scale).Intersect(dst.Bounds())
			if g.subscriptionPressLayer == nil || g.subscriptionPressLayer.Bounds() != bounds {
				if g.subscriptionPressLayer != nil {
					g.subscriptionPressLayer.Dispose()
				}
				g.subscriptionPressLayer = ebiten.NewImageWithOptions(bounds, nil)
			}
			g.subscriptionPressLayer.Clear()
			g.drawSubscriptionCard(g.subscriptionPressLayer, s, g.scene(s.ID), p.box, p.titleHeight, p.collapsed, p.details)
			op := &ebiten.DrawImageOptions{Filter: ebiten.FilterLinear}
			cx, cy := (p.box.x+p.box.w/2)*g.scale, (p.box.y+p.box.h/2)*g.scale
			op.GeoM.Translate(float64(bounds.Min.X)-cx, float64(bounds.Min.Y)-cy)
			op.GeoM.Scale(.994, .994)
			op.GeoM.Translate(cx, cy)
			layer.DrawImage(g.subscriptionPressLayer, op)
		} else {
			g.drawSubscriptionCard(layer, s, g.scene(s.ID), p.box, p.titleHeight, p.collapsed, p.details)
		}
	}
	if len(g.view.State.Subscriptions) == 0 {
		d := subscriptionGrid(g.content, g.w)
		g.center(layer, "尚未配置订阅", rect{d.list.x, d.list.y + 70 - g.scroll[2], d.list.w, 32}, 16, text2)
		g.center(layer, "点击右上角添加订阅", rect{d.list.x, d.list.y + 104 - g.scroll[2], d.list.w, 26}, 14, text3)
	}
	if g.w > 1160 {
		g.scrollbar(layer, viewport, g.subscriptionListHeight, g.subscriptionListScroll)
	} else {
		g.scrollbar(layer, viewport, g.totalHeight, g.scroll[2])
	}
	if len(g.scenes) > len(g.view.State.Subscriptions) {
		live := map[string]bool{}
		for _, s := range g.view.State.Subscriptions {
			live[s.ID] = true
		}
		for id := range g.scenes {
			if !live[id] {
				if g.scenes[id].information != nil {
					g.scenes[id].information.Dispose()
					g.scenes[id].releaseInfoParts()
				}
				delete(g.scenes, id)
			}
		}
	}
}

func (g *Game) drawSubscriptionCard(dst *ebiten.Image, s model.Subscription, scene *subScene, box rect, titleHeight, collapsed, details float64) {
	previousShadow := g.textShadowMode
	g.textShadowMode = textShadowNone // .nr-card * resets inherited text-shadow.
	defer func() { g.textShadowMode = previousShadow }()
	p := scene.value
	g.subscriptionGlass(dst, box, p, box.contains(g.mouseX, g.mouseY) && g.pointerActive)
	// Retained rain and foreground span the card and share its rounded boundary.
	inner := box.inset(1)
	g.drawSubscriptionRain(dst, scene, inner)
	// Source reflection wrapper is z=0, before trigger/fields/actions.
	updateBounds, actionReveal := subscriptionUpdateBounds(scene, box, collapsed, details, s.ID == g.view.State.PrimarySubscriptionID)
	scene.updateBounds = updateBounds
	g.subscriptionReflection(dst, scene, box, actionReveal)
	for j, line := range scene.titleLines {
		g.metalText(dst, line, box.x+21, box.y+21+float64(j)*24, 17, box.w-42-subscriptionBadgeWidth-12, .48, subscriptionAlpha(s.Disabled))
	}
	state := "正常"
	if s.Disabled {
		state = "停用"
	} else if s.ID == g.view.State.PrimarySubscriptionID {
		state = "主用"
	}
	g.metalPill(dst, state, rect{box.x + box.w - 21 - subscriptionBadgeWidth, box.y + 22, subscriptionBadgeWidth, 25 * .94})
	g.metalBadgeGlow(dst, &scene.badgeGlow, rect{box.x + box.w - 21 - subscriptionBadgeWidth, box.y + 22, subscriptionBadgeWidth, 25 * .94})
	if actionReveal > 0 {
		g.metalRing(dst, scene, updateBounds, actionReveal)
	}
	g.drawSubscriptionInfo(dst, s, scene, box, titleHeight, collapsed, details)
	g.drawSubscriptionMovingInfo(dst, s, scene, box, titleHeight, collapsed, details)
	if result := scene.feedbackResult; scene.feedback.value > 0 && result.Message != "" {
		ink := green
		if result.Failed {
			ink = red
		}
		lines := g.subscriptionFeedbackLines(scene, box.w)
		area := g.subscriptionFeedbackArea(scene, box, collapsed)
		layer := g.clip(dst, area)
		for i, line := range lines {
			g.weightedLabel(layer, line, area.x, area.y+4+float64(i)*21, 14, 600, alpha(ink, scene.feedback.value*clamp(time.Until(result.Until).Seconds()/.45, 0, 1)), false)
		}
	}
	if g.view.BusyID == s.ID {
		b, reveal := subscriptionUpdateBounds(scene, box, collapsed, details, s.ID == g.view.State.PrimarySubscriptionID)
		if reveal > 0 {
			g.drawSubscriptionSpinner(dst, b, reveal)
		}
	}
}

func (g *Game) paintSubscriptionInfo(dst *ebiten.Image, s model.Subscription, scene *subScene, box rect, titleHeight, collapsed, details float64) {
	previousShadow := g.textShadowMode
	g.textShadowMode = textShadowSubLabel
	defer func() { g.textShadowMode = previousShadow }()
	informationAlpha := 1.0
	if s.Disabled {
		informationAlpha = .58
	}
	y := box.y + 21 + titleHeight + 8
	g.label(dst, "已用流量", box.x+21, y, 13, alpha(color.NRGBA{209, 219, 232, 255}, informationAlpha))
	summary := g.subscriptionSummary(s, box.w)
	known := summary.known
	used, _ := s.Quota.Used()
	amountExtra := 0.0
	if known {
		amountExtra = 7
	}
	for i, line := range summary.total {
		g.label(dst, line, box.x+21, y+52+amountExtra+float64(i)*18, 13, alpha(color.NRGBA{209, 219, 232, 255}, informationAlpha))
	}
	for i, line := range summary.metadata {
		g.label(dst, line, box.x+21, y+79+amountExtra+float64(len(summary.total)-1+i)*18, 13, alpha(color.NRGBA{209, 219, 232, 255}, informationAlpha))
	}
	footerY := box.y + collapsed - 35
	g.panel(dst, rect{box.x + 21, footerY + 6, box.w - 112, 2}, 1, color.NRGBA{255, 255, 255, 18}, 0)
	if known && s.Quota.Total != nil && *s.Quota.Total > 0 {
		g.panel(dst, rect{box.x + 21, footerY + 6, (box.w - 112) * clamp(used/float64(*s.Quota.Total), 0, 1), 2}, 1, color.NRGBA{164, 207, 245, 180}, 0)
	}
	cue := "查看详情"
	if scene.target == 1 {
		cue = "收起详情"
	}
	g.label(dst, cue, box.x+box.w-76, footerY, 12, color.NRGBA{209, 219, 232, 255})
	g.addHit("subscription"+s.ID, rect{box.x, box.y, box.w, collapsed}, func() { g.toggleSubscription(s.ID) })

}
func (g *Game) drawSubscriptionMovingInfo(dst *ebiten.Image, s model.Subscription, scene *subScene, box rect, titleHeight, collapsed, details float64) {
	previousShadow := g.textShadowMode
	g.textShadowMode = textShadowSubLabel
	defer func() { g.textShadowMode = previousShadow }()
	p := scene.value
	informationAlpha := subscriptionAlpha(s.Disabled)
	summary := g.subscriptionSummary(s, box.w)
	known, size := summary.known, summary.size
	y := box.y + 21 + titleHeight + 8
	amountScale := 1 + p*.045
	g.drawSubscriptionAmount(dst, scene, summary, box.x+21, y, p, informationAlpha)
	g.textShadowMode = textShadowSubLabel
	if known {
		g.label(dst, "GB", box.x+21+g.strongWidth(summary.amount, size)*amountScale+5, y+29, 14, alpha(color.NRGBA{239, 244, 251, 255}, informationAlpha))
	}
	g.drawUmbrella(dst, box, titleHeight, p)
	footerY := box.y + collapsed - 35
	cx, cy := box.x+box.w-26, footerY+7
	angle := p * math.Pi
	tx := func(x, y float64) (float64, float64) {
		return cx + x*math.Cos(angle) - y*math.Sin(angle), cy + x*math.Sin(angle) + y*math.Cos(angle)
	}
	ax, ay := tx(-3, -1.5)
	bx, by := tx(0, 1.5)
	dx, dy := tx(3, -1.5)
	g.line(dst, ax, ay, bx, by, 1, text2)
	g.line(dst, bx, by, dx, dy, 1, text2)
	available := p * details
	if available <= 0 {
		return
	}
	top := box.y + collapsed - 1
	g.line(dst, box.x+21, top, box.x+box.w-21, top, 1, color.NRGBA{226, 237, 243, 36})
	rowY := 19.0
	for fieldIndex, f := range scene.fields {
		reveal := clamp((available-rowY-f.height-8)/20, 0, 1)
		if reveal > 0 {
			g.drawSubscriptionField(dst, scene, fieldIndex, f, box, top+rowY, reveal)
		}
		rowY += f.height + 12
	}
	rowY += 7
	g.textShadowMode = textShadowNone // buttons retain the source reset.
	actionsBottom := math.Round(rowY) + 1 + 18 + 3*34 + 16
	reveal := subscriptionActionReveal(available, actionsBottom, details)
	if reveal == 0 {
		return
	}
	g.drawSubscriptionActions(dst, s, scene, box, top+rowY, reveal)
}

func (g *Game) paintSubscriptionActions(dst *ebiten.Image, s model.Subscription, scene *subScene, box rect) {
	top, rowY, reveal := box.y, 0.0, 1.0
	g.line(dst, box.x+20, top+rowY, box.x+box.w-20, top+rowY, .8, alpha(text2, reveal*.14))
	rowY += 19
	w := (box.w - 50) / 2
	primaryTitle := "设为主用"
	if s.ID == g.view.State.PrimarySubscriptionID {
		primaryTitle = "当前主用"
	}
	toggleTitle := "停用"
	if s.Disabled {
		toggleTitle = "启用"
	}
	actions := []struct {
		title string
		fn    func()
	}{
		{"更新订阅", func() { g.controller.Update(s.ID) }}, {"查看节点", func() { g.controller.Filter(s.ID); g.setPage(1) }},
		{primaryTitle, func() { g.controller.SetPrimarySubscription(s.ID) }}, {toggleTitle, func() { g.controller.ToggleSubscription(s.ID) }},
		{"编辑", func() { g.openModal("editSubscription", s.ID); g.setField("name", s.Name); g.setField("source", s.URL) }}, {"删除", func() { g.controller.Open("deleteSubscription", s.ID) }},
	}
	for i, a := range actions {
		if i == 2 && s.ID == g.view.State.PrimarySubscriptionID {
			continue
		}
		column, row := i%2, i/2
		if s.ID == g.view.State.PrimarySubscriptionID {
			if i == 1 {
				column, row = 0, 1
			}
			if i == 3 {
				column, row = 1, 1
			}
		}
		b := rect{box.x + 21 + float64(column)*(w+8), top + rowY + float64(row)*42, w, 34}
		if i == 0 && s.ID == g.view.State.PrimarySubscriptionID {
			b.w = box.w - 42
		}
		fill, borderA := 4.0/255, 46.0/255
		if g.hovered == fmt.Sprintf("subAction%d-%s", i, s.ID) {
			fill, borderA = 16.0/255, 59.0/255
		}
		if i == 0 {
			borderA = 0
			if g.hovered != fmt.Sprintf("subAction%d-%s", i, s.ID) {
				fill = 0
			}
		}
		g.subscriptionPanel(dst, b, 17, []float32{1, 1, 1, float32(fill * reveal)}, []float32{220.0 / 255, 230.0 / 255, 240.0 / 255, float32(borderA * reveal)})
		c := color.NRGBA{224, 233, 244, 255}
		contentReveal := reveal
		if g.view.Busy {
			contentReveal *= .5
		}
		if i == 5 {
			c = color.NRGBA{241, 184, 191, 255}
		}
		label := a.title
		if i == 0 && g.view.BusyID == s.ID {
			label = "更新中"
		}
		width := text.Advance(label, g.fonts.bold(13*g.scale)) / g.scale
		x := b.x + (b.w-width)/2
		if i == 0 {
			c = color.NRGBA{220, 229, 241, 255}
			x = b.x + (b.w-width-20)/2
			if img := g.asset("subscription-update"); img != nil && g.view.BusyID != s.ID {
				op := &ebiten.DrawImageOptions{Filter: ebiten.FilterLinear}
				op.GeoM.Translate(-32, -32)
				op.GeoM.Scale(13*g.scale/64, 13*g.scale/64)
				op.GeoM.Translate((x+6.5)*g.scale, (b.y+b.h/2)*g.scale)
				op.ColorScale.ScaleWithColor(alpha(c, contentReveal))
				dst.DrawImage(img, op)
			}
			x += 20
		}
		g.strong(dst, label, x, b.y+(b.h-19)/2, 13, alpha(c, contentReveal))
		if !g.view.Busy {
			g.addHit(fmt.Sprintf("subAction%d-%s", i, s.ID), b, a.fn)
		}
	}
}

func subscriptionUpdateBounds(scene *subScene, box rect, collapsed, details float64, primary bool) (rect, float64) {
	rowY := 19.0
	for _, field := range scene.fields {
		rowY += field.height + 12
	}
	rowY += 7
	actionsBottom := math.Round(rowY) + 1 + 18 + 3*34 + 16
	reveal := subscriptionActionReveal(scene.value*details, actionsBottom, details)
	w := (box.w - 50) / 2
	if primary {
		w = box.w - 42
	}
	return rect{box.x + 21, box.y + collapsed - 1 + rowY + 19 + (1-reveal)*5, w, 34}, reveal
}

func subscriptionActionReveal(available, actionsBottom, fullHeight float64) float64 {
	// The source's remaining bottom padding can be shorter than a fixed
	// 20px reveal window. Previously fully opened actions stopped at .7:
	// 70% opacity and a permanent 1.5px filtered translation.
	start := actionsBottom + 8
	span := min(20, max(1, fullHeight-start))
	if available >= fullHeight {
		return 1
	}
	return clamp((available-start)/span, 0, 1)
}

func (g *Game) drawUmbrella(dst *ebiten.Image, box rect, titleHeight, progress float64) {
	if g.umbrella == nil {
		g.umbrella = g.asset("subscription-umbrella")
		if g.umbrella == nil {
			return
		}
	}
	size := 64 * (.46 + .49*progress)
	cx, cy := box.x+box.w-47, box.y+titleHeight+106-7*progress
	op := &ebiten.DrawImageOptions{Filter: ebiten.FilterLinear}
	op.GeoM.Translate(-128, -128)
	op.GeoM.Scale(size/256*g.scale, size/256*g.scale)
	op.GeoM.Rotate(-35 * math.Pi / 180 * progress)
	op.GeoM.Translate(cx*g.scale, cy*g.scale)
	op.ColorScale.ScaleAlpha(float32(.58 + .22*progress))
	dst.DrawImage(g.umbrella, op)
}
