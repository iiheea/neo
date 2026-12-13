package rainui

import (
	"fmt"
	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/text/v2"
	"image"
	"image/color"
	"math"
	"rain/internal/kernel"
	"rain/internal/model"
	"strings"
	"time"
)

func (g *Game) drawOverview(dst *ebiten.Image) {
	area := g.content
	sources := overviewNodeSources(g.view.State)
	// .dash-scroll reserves 2px padding and a stable 10px scrollbar gutter.
	area.w -= 12
	// Production card dimensions, including its minimum 96px IP row, three
	// metadata columns and the orb's own 172px transparent motion margin.
	heroW := (area.w - 24) / 2
	if g.w <= 1160 {
		heroW = area.w
	}
	copy := g.connectionCopyLayout(heroW)
	ipHeight, metaHeight := copy.ipHeight, copy.metaHeight
	heroHeight := max(184, 14+ipHeight+10+metaHeight+14)
	currentSub := overviewSubscriptionData(g.view.State, time.Now())
	infoW := (area.w - 36) / 4
	if g.w <= 1160 {
		infoW = (area.w - 12) / 2
	}
	expiresWidth := math.Ceil(g.fonts.cssTextWidth(currentSub.expires, 11, 400, true)*64) / 64
	currentLines := g.wrapWeighted(currentSub.name, 14, max(1, infoW-38-expiresWidth), 660, false)
	usageHeight := 17.0
	if g.fonts.cssTextWidth(currentSub.percent, 13, 700, true)+g.fonts.cssTextWidth(currentSub.quota, 11, 400, true) > infoW-30 {
		usageHeight += float64(len(g.wrap(currentSub.quota, 11, infoW-30))) * 15
	}
	ports := g.wrapWeighted(fmt.Sprintf("SOCKS5 %d / HTTP %d", g.view.State.Settings.SOCKSPort, g.view.State.Settings.HTTPPort), 11, infoW-30, 400, true)
	// The service list scrolls inside its original card. Its target count and
	// response lengths must never move the other cards or the rows below them.
	infoHeight := max(144, 37+float64(len(currentLines))*19+usageHeight+33, 75+float64(len(ports))*15)
	d := dashboardGrid(rect{area.x, area.y - g.scroll[0], area.w, area.h}, g.w, heroHeight, infoHeight)
	if g.w <= 1160 {
		natural := 60.0
		for _, s := range sources {
			_, _, _, _, h := g.overviewGroupLayout(s, d.groups.w-34)
			natural += h + 6
		}
		if len(sources) > 0 {
			natural -= 6
		}
		d.height += max(0, natural-d.groups.h)
		d.groups.h = max(d.groups.h, natural)
	}
	dst = g.clip(dst, area)
	g.glass(dst, d.hero, 16)
	g.heroBounds = d.hero
	g.heroWaveBaked = g.heroWaveStatic()
	g.overview.layout = d
	// A pure entry transform moves the complete card. Its four data layers
	// are keyed separately by bounds, traffic, memory and log versions.
	if g.dirty || !g.entryChromeDirty {
		g.overview.invalidate = true
	}
	g.drawOverviewHero(dst, d, copy)

	for i, box := range d.speed {
		g.glass(dst, box, 16)
		title, icon := "上传速率", "upload"
		if i == 1 {
			title, icon = "下载速率", "download"
		}
		g.icon(dst, icon, box.x+16, box.y+15, 14, accent)
		g.strong(dst, title, box.x+37, box.y+13, 12, text2)

	}
	g.glass(dst, d.mode, 16)
	g.icon(dst, "outbound", d.mode.x+14, d.mode.y+(d.mode.h-16)/2, 16, accent)
	g.strong(dst, "出站模式", d.mode.x+38, d.mode.y+(d.mode.h-17)/2, 12.5, fg)
	segW := min(260, d.mode.w-132)
	g.segmented(dst, "routing", []string{"规则分流", "全局代理", "全部直连"}, rect{d.mode.x + d.mode.w - segW - 14, d.mode.y + (d.mode.h-40)/2, segW, 40}, g.routingIndex(), g.previewRouting)
	for i, box := range d.toggle {
		g.glass(dst, box, 16)
		title := "系统代理"
		if i == 1 {
			title = "TUN 虚拟网卡"
		}
		labelW := box.w - 78
		labelLines := g.wrapStrong(title, 12.5, labelW)
		for j, line := range labelLines {
			g.strong(dst, line, box.x+14, box.y+(box.h-float64(len(labelLines))*17)/2+float64(j)*17, 12.5, fg)
		}
		pending := !g.options.Preview && !g.options.Check && g.view.Network.Busy
		g.focusSwitchState(dst, fmt.Sprintf("proxySwitch%d", i), rect{box.x + box.w - 50, box.y + (box.h-20)/2, 36, 20}, g.proxyEnabled(title), pending, func() { g.previewToggle(title) })
	}
	for i, box := range d.info {
		g.glass(dst, box, 16)
		title := []string{"局域网与端口", "当前订阅", "服务连通性", "内存与内核"}[i]
		headHeight := 24.0 // Original icon-mini-btn determines the flex row height.
		if i == 1 {
			headHeight = 16 // This title has no action button.
		}
		g.drawOverviewHeading(dst, title, []string{"lan", "current-subscription", "service", "memory"}[i], rect{box.x + 15, box.y + 13, box.w - 30, headHeight})
		switch i {
		case 0:
			g.miniButton(dst, "copyLAN", "copy", rect{box.x + box.w - 39, box.y + 13, 24, 24}, g.copyLAN)
			portY := box.y + box.h - 15 - float64(len(ports))*13
			g.paintLANAddress(dst, "127.0.0.1", box.x+15, portY-25)
			for j, line := range ports {
				g.weightedLabel(dst, line, box.x+15, portY+float64(j)*13, 11, 400, text3, true)
			}
			if g.options.GeometryCheck && g.check != nil {
				g.check.recordGeometry(".lan-info-group", rect{box.x + 15, portY - 25, box.w - 30, 27 + float64(len(ports))*13})
				g.check.recordGeometry("#dash-lan-ip", rect{box.x + 15, portY - 25, box.w - 30, 21})
				g.check.recordGeometry("#dash-ports-txt", rect{box.x + 15, portY, box.w - 30, float64(len(ports)) * 13})
			}
		case 1:
			g.drawOverviewSubscription(dst, box, currentSub)
		case 2:
			g.miniButton(dst, "serviceDiagnostics", "next", rect{box.x + box.w - 39, box.y + 13, 24, 24}, func() { g.openModal("diagnostics", "") })
			g.drawServiceSummary(dst, box)
		case 3:
			g.miniButton(dst, "coreDetails", "next", rect{box.x + box.w - 39, box.y + 13, 24, 24}, func() { g.openModal("kernel", "") })

		}
	}
	left, right := d.telemetry, d.groups
	g.glass(dst, left, 16)
	g.glass(dst, right, 16)
	g.strong(dst, "内核日志", left.x+15, left.y+21, 12, text2)
	g.button(dst, "allLogs", "全部日志", rect{left.x + left.w - 91, left.y + 15, 76, 28}, func() { g.setPage(3) }, false)
	// The log viewport belongs to this card. A second window-height cap leaves
	// unused space in a tall card while clipping records well above its bottom.
	body := rect{left.x + 15, left.y + 57, left.w - 30, left.h - 70}
	g.subSurface(dst, body, 11, 0, .075)
	g.overview.logs = body.inset(12)
	g.drawOverviewHeading(dst, "订阅节点组", "node-groups", rect{right.x + 15, right.y + 13, right.w - 30, 20})
	count := fmt.Sprint(len(sources))
	countW := math.Ceil(g.fonts.cssTextWidth(count, 10.5, 600, true)*64)/64 + 16
	countBox := rect{right.x + 15 + 21 + 60 + 7, right.y + 13, countW, 20}
	g.panel(dst, countBox, 10, white(.08), .10)
	face := g.fonts.tabular(10.5*g.scale, 600)
	op := &text.DrawOptions{}
	op.GeoM.Translate((countBox.x+8)*g.scale, (countBox.y+3)*g.scale)
	c := g.themeColor(text2)
	op.ColorScale.ScaleWithColor(c)
	g.drawTextShadow(dst, count, face, fontKey{fontSizeKey(10.5 * g.scale), 600, false}, op, c.A)
	g.drawSourceText(dst, count, face, fontKey{fontSizeKey(10.5 * g.scale), 600, false}, c, op)
	groupArea := rect{right.x + 17, right.y + 44, right.w - 34, right.h - 57}
	g.groupViewport = groupArea
	layer := g.clip(dst, groupArea)
	previousClip := g.hitClip
	g.hitClip = groupArea
	y := groupArea.y - g.groupScroll
	for _, s := range sources {
		height := g.drawOverviewGroup(layer, s, groupArea.x, y, groupArea.w)
		g.addHit("group"+s.ID, rect{groupArea.x, y, groupArea.w, height - 6}, func() { g.openModal("nodeSheet", s.ID) })
		y += height
	}
	if len(sources) == 0 {
		g.label(layer, "未配置节点组", groupArea.x+8, y+12, 12, text3)
	}
	g.hitClip = previousClip
	g.groupHeight = y - groupArea.y + g.groupScroll
	g.groupScroll = clamp(g.groupScroll, 0, max(0, g.groupHeight-groupArea.h))
	g.scrollbar(layer, groupArea, g.groupHeight, g.groupScroll)
	g.totalHeight = d.height
	// Keep the live path's order: all static page surfaces and their shadows
	// precede the wave. Baking it beside the hero background lets neighboring
	// shadows blend over it and changes pixels on wallpaper.
	if g.heroWaveBaked {
		g.drawHeroWave(dst, d.hero)
	}
}

func (g *Game) drawOverviewHero(dst *ebiten.Image, d dashboardLayout, copy connectionCopy) {
	g.overview.heroDirty = false
	mainW, statusSize := copy.mainWidth, copy.statusSize
	statusDetail, statusLines, statusDetails := copy.statusDetail, copy.statusLines, copy.detailLines
	detailHeight, ipHeight, metaHeight := copy.detailHeight, copy.ipHeight, copy.metaHeight
	bounds := image.Rect(int(math.Floor(d.hero.x*g.scale)), int(math.Floor(d.hero.y*g.scale)), int(math.Ceil((d.hero.x+d.hero.w)*g.scale)), int(math.Ceil((d.hero.y+d.hero.h)*g.scale)))
	if g.heroContent == nil || g.heroContent.Bounds() != bounds {
		if g.heroContent != nil {
			g.heroContent.Dispose()
		}
		g.heroContent = ebiten.NewImageWithOptions(bounds, nil)
	}
	g.heroContent.Clear()
	dst = g.heroContent
	main := rect{d.hero.x + 16, d.hero.y + 14, mainW, d.hero.h - 28}
	flag := rect{main.x + math.Floor(clamp(g.w*.016, 4, 16)*64)/64, main.y + (ipHeight-44)/2, 44, 44}
	statusLineHeight := cssFloor(statusSize * 1.24)
	statusHeight := copy.ipLineHeight
	if statusDetail != "" {
		statusHeight += detailHeight
	}
	// Remaining grid space belongs to the IP row; the footer keeps its own size.
	ipHeight = max(96, d.hero.h-28-metaHeight-10)
	statusY := main.y + cssFloor((ipHeight-statusHeight)/2)
	flag.y = statusY + cssFloor((statusHeight-44)/2)
	g.panel(dst, flag, 14, color.NRGBA{255, 255, 255, 21}, .18)
	flagCountry := g.view.Exit.Country
	if g.view.Status.Phase != kernel.Running {
		if n, ok := g.view.State.Selected(); ok {
			flagCountry, _ = g.nodeRegion(n)
		}
	}
	g.exitFlag(dst, flagCountry, rect{flag.x + 7, flag.y + 11.5, 30, 21})
	for i, line := range statusLines {
		g.paintHeroStatus(dst, line, flag.x+58, statusY+float64(i)*statusLineHeight, statusSize, fg)
	}
	var tagBounds rect
	if statusDetail != "" {
		tagWidth := 0.0
		for _, line := range statusDetails {
			tagWidth = max(tagWidth, g.weightedWidth(line, 10.5, 600, false)+18)
		}
		tag := rect{flag.x + 58, statusY + float64(len(statusLines))*statusLineHeight + 8, tagWidth, detailHeight - 8}
		tagBounds = tag
		tint := white(.08)
		if g.view.Exit.Previous && !g.view.Exit.Checking {
			tint = alpha(yellow, .12)
		}
		g.panel(dst, tag, 10.5, tint, .12)
		for i, line := range statusDetails {
			g.centerWeight(dst, line, rect{tag.x, tag.y + 3 + float64(i)*cssFloor(10.5*1.4), tag.w, cssFloor(10.5 * 1.4)}, 10.5, 600, text2)
		}
	}
	foot := rect{main.x, d.hero.y + d.hero.h - 14 - metaHeight, main.w, metaHeight}
	g.subSurface(dst, foot, 11, 0, .075)
	x := foot.x + 11
	widths := copy.widths
	var metadata, metadataTitles, metadataValues []rect
	for i, title := range []string{"当前节点", "运行时长", "出口地区"} {
		lines := copy.values[i]
		lineHeight := 16.0
		if i == 1 {
			lineHeight = 14
		}
		y := foot.y + 7 + (foot.h-14-15-float64(len(lines))*lineHeight)/2
		metadata = append(metadata, rect{x, y, widths[i], 15 + float64(len(lines))*lineHeight})
		metadataTitles = append(metadataTitles, rect{x, y, widths[i], 14})
		metadataValues = append(metadataValues, rect{x, y + 15, widths[i], float64(len(lines)) * lineHeight})
		g.label(dst, title, x, y, 10, text3)
		for j, line := range lines {
			g.weightedLabel(dst, line, x, y+15+float64(j)*lineHeight, 12, 620, fg, i == 1)
		}
		if i == 0 {
			g.addHit("currentNode", rect{x, foot.y, widths[i], foot.h}, func() { g.openModal("nodeSheet", "") })
		}
		x += widths[i] + 12
	}
	// The source stage has a second (empty) error grid row. Its 74px button
	// sits at y+29 in the normal 184px hero, rather than the card's centre.
	g.orbRect = rect{d.hero.x + d.hero.w - 123, d.hero.y + (d.hero.h-184)/2 + 29, 74, 74}
	if g.options.GeometryCheck && g.check != nil {
		g.check.recordGeometry(".hero-main", rect{main.x - 16, main.y - 14, main.w + 32, main.h + 28})
		g.check.recordGeometry("#hero-exit-flag", flag)
		g.check.recordGeometry(".hero-meta-foot", foot)
		g.check.recordGeometry(".hero-ip-row", rect{main.x, statusY, main.w, statusHeight})
		g.check.recordGeometry(".hero-ip-block", rect{flag.x + 58, statusY, copy.blockWidth, statusHeight})
		g.check.recordGeometry(".ip-line", rect{flag.x + 58, statusY, copy.blockWidth, copy.ipLineHeight})
		g.check.recordGeometry("#hero-exit-ip", rect{flag.x + 58, statusY, copy.statusTextWidth, float64(len(statusLines)) * statusLineHeight})
		g.check.recordGeometry("#hero-rep-tags", rect{tagBounds.x, tagBounds.y, copy.blockWidth, tagBounds.h})
		g.check.recordGeometry(".meta-kv", metadata...)
		g.check.recordGeometry(".meta-kv span", metadataTitles...)
		g.check.recordGeometry(".meta-kv b", metadataValues...)
	}
	g.addHit("orb", g.orbRect, g.activateConnection)

}

func (g *Game) drawOverviewMemory(dst *ebiten.Image, box rect) {
	memory := presentMemory(g.view.Memory)
	g.weightedLabel(dst, memory.total, box.x+15, box.y+45, 21, 700, fg, false)
	g.panel(dst, rect{box.x + 15, box.y + 83, box.w - 30, 8}, 4, white(.08), 0)
	if sum := memory.hostTenths + memory.kernelTenths; memory.complete && sum > 0 {
		bar := rect{box.x + 15, box.y + 83, box.w - 30, 8}
		g.panel(dst, bar, 4, green, 0)
		bar.w *= float64(memory.hostTenths) / float64(sum)
		if bar.w > 0 {
			g.panel(dst, bar, 4, accent, 0)
		}
	}
	g.circle(dst, box.x+18.5, box.y+box.h-43, 3.5, accent)
	g.label(dst, "宿主界面", box.x+28, box.y+box.h-50, 11, text2)
	g.label(dst, memory.host, box.x+box.w-15-g.width(memory.host, 11), box.y+box.h-50, 11, text2)
	g.circle(dst, box.x+18.5, box.y+box.h-24, 3.5, green)
	g.label(dst, "Xray", box.x+28, box.y+box.h-31, 11, text2)
	value := memory.kernel
	g.label(dst, value, box.x+box.w-15-g.width(value, 11), box.y+box.h-31, 11, text2)
}

// Paint only the two moving source SVGs above the cached card background,
// followed by cached text. Motion never invalidates the dashboard lists.
func (g *Game) drawHeroLayers(dst *ebiten.Image) {
	if g.overview.heroDirty {
		g.overview.heroDirty = false
		hits := len(g.hits)
		g.drawOverviewHero(dst, g.overview.layout, g.connectionCopyLayout(g.heroBounds.w))
		g.hits = g.hits[:hits]
	}
	if g.heroContent == nil {
		return
	}
	r := g.heroBounds
	if r.intersects(g.content) {
		layer := g.clip(dst, g.content)
		if !g.heroWaveBaked {
			g.drawHeroWave(layer, r)
		}
		op := &ebiten.DrawImageOptions{}
		op.GeoM.Translate(float64(g.heroContent.Bounds().Min.X), float64(g.heroContent.Bounds().Min.Y))
		layer.DrawImage(g.heroContent, op)
	}
}

func (g *Game) drawHeroWave(dst *ebiten.Image, r rect) {
	g.heroWaveBuilds++
	origin := rect{g.content.x, g.content.y - g.scroll[0], 0, 0}
	composited := g.totalHeight > g.content.h
	transforms := [2][3]float32{
		heroWaveTransformValue(g.heroWaveClock, 7.5, [3]float64{0, -4, 1}, [3]float64{-14, 5, 1.03}, [3]float64{8, -3, .98}),
		heroWaveTransformValue(g.heroWaveClock, 5.8, [3]float64{-6, 4, 1}, [3]float64{12, -6, .97}, [3]float64{-8, 5, 1.03}),
	}
	alpha := float32(g.heroWaveOpacity.value)
	g.paintHeroWaveNative(dst, r, g.content, origin, composited, transforms, [2]float32{alpha, alpha})
}

// group-summary-item / group-letter / group-info / lat-btn, in source order.
func (g *Game) overviewGroupLayout(s model.Subscription, w float64) (model.Node, bool, []string, []string, float64) {
	count := 0
	var rep model.Node
	active := false
	for _, n := range g.view.State.Nodes {
		if g.view.State.NodeEnabled(n) && (n.SubscriptionID == s.ID || s.ID == "manual" && n.SubscriptionID == "") {
			count++
			if rep.ID == "" {
				rep = n
			}
			if n.ID == g.view.State.SelectedID {
				rep = n
				active = true
			}
		}
	}
	delay, _ := g.nodeDelay(rep.ID)
	delayW := max(46, g.strongWidth(delay, 11)+18)
	copyW := max(20, w-24-30-20-delayW)
	title := fmt.Sprintf("%s (%d)", s.Name, count)
	titles := g.wrapWeighted(title, 12.5, copyW, 640, false)
	name := rep.Name
	if name == "" {
		name = "未选择节点"
	}
	names := g.wrap(name, 11, max(20, copyW-21))
	h := max(50, 19+float64(len(titles))*17+float64(len(names))*16)
	return rep, active, titles, names, h
}
func (g *Game) drawOverviewGroup(dst *ebiten.Image, s model.Subscription, x, y, w float64) float64 {
	rep, active, titles, names, h := g.overviewGroupLayout(s, w)
	delay, ink := g.nodeDelay(rep.ID)
	delayW := max(46, g.strongWidth(delay, 11)+18)
	box := rect{x, y, w, h}
	if active {
		g.subscriptionPanel(dst, box, 11, []float32{1, 1, 1, .095}, []float32{186.0 / 255, 226.0 / 255, 1, .45})
	} else {
		g.subSurface(dst, box, 11, g.control("group"+s.ID).hover, .08)
	}
	letter := rect{x + 12, y + (h-30)/2, 30, 30}
	g.panel(dst, letter, 10, white(.085), .16)
	initial := "?"
	if r := []rune(strings.TrimSpace(s.Name)); len(r) > 0 {
		initial = strings.ToLower(string(r[0]))
	}
	g.centerWeight(dst, initial, letter, 13, 700, fg)
	for i, line := range titles {
		g.weightedLabel(dst, line, x+52, y+9.5+float64(i)*17, 12.5, 640, fg, false)
	}
	ny := y + 11.5 + float64(len(titles))*17
	country, _ := g.nodeRegion(rep)
	g.exitFlag(dst, country, rect{x + 52, ny + 2, 16, 11})
	for i, line := range names {
		g.label(dst, line, x+73, ny+float64(i)*15, 11, text3)
	}
	dr := rect{x + w - 12 - delayW, y + (h-24)/2, delayW, 24}
	dr.h = 20
	dr.y = y + (h-20)/2
	g.panel(dst, dr, 10, white(.08), 0)
	g.centerWeight(dst, delay, dr, 11, 600, ink)
	return h + 6
}

func (g *Game) drawSwitch(dst *ebiten.Image, id string, r rect, on bool, action func()) {
	g.focusSwitch(dst, id, r, on, action)
}
