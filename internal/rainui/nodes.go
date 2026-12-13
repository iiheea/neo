package rainui

// Source: liquid-app.js nodeCardMarkup / paintNodeInspector and
// liquid-glass.css / liquid-native.css. No fabricated region or exit metadata.
import (
	"fmt"
	"image"
	"image/color"
	"math"
	"net"
	"rain/internal/kernel"
	"rain/internal/model"
	"strconv"
	"strings"

	"github.com/hajimehoshi/ebiten/v2"
)

func (g *Game) nodeDelay(id string) (string, color.NRGBA) {
	if ms, failed, known := g.controller.Delay(id); known {
		if failed {
			return g.controller.DelayFailure(id), red
		}
		c := green
		if ms > 200 {
			c = yellow
		}
		if ms > 500 {
			c = red
		}
		return fmt.Sprintf("%d ms", ms), c
	}
	return "未测", text3
}

func (g *Game) drawNodes(dst *ebiten.Image) {
	previousShadow := g.textShadowMode
	g.textShadowMode = textShadowNone
	defer func() { g.textShadowMode = previousShadow }()

	r := g.content
	g.detailViewport = rect{}
	list := g.preparedNodeList()
	nodes := list.nodes
	toolbarHeight := g.drawNodeToolbar(dst, nodes)
	body := rect{r.x, r.y + toolbarHeight, r.w, r.h - toolbarHeight}
	narrow := g.w <= 920
	detailW := 280.0
	if g.w <= 1160 {
		detailW = 244
	}
	grid := rect{body.x, body.y, body.w - detailW - 12, body.h}
	detail := rect{grid.x + grid.w + 12, body.y, detailW, body.h}
	if narrow {
		grid = body
	}
	// Keep the CSS scroll gutter and host padding outside the card grid. The
	// track is drawn in the full viewport while cards are clipped to content.
	grid, scrollViewport := nodeGridViewports(grid)
	if g.options.GeometryCheck && g.check != nil {
		g.check.recordGeometry(".node-grid-content", grid)
		g.check.recordGeometry(".node-scroll-viewport", scrollViewport)
	}
	if len(nodes) == 0 {
		if len(g.view.State.Nodes) == 0 {
			g.empty(dst, "暂无节点", "导入节点或添加订阅后，会显示在这里", grid, "导入节点", func() { g.openModal("nodes", "") })
		} else {
			g.empty(dst, "没有匹配的节点", "试试切换分组或清空搜索词", grid, "清除筛选", func() {
				g.setField("nodeSearch", "")
				g.nodeStatus = 0
				g.controller.Filter("")
				g.scroll[1] = 0
				g.dirty = true
			})
		}
	}
	cols := max(1, int((grid.w+6)/(176+6)))
	layer := g.clip(dst, grid)
	var geometryCards []rect
	if g.options.GeometryCheck && g.check != nil {
		g.check.recordGeometry(".node-inspector")
	}
	y := grid.y - g.scroll[1]
	previousClip := g.hitClip
	g.hitClip = grid
	layouts := list.prepareLayout(g, grid.w)
	for groupIndex, group := range list.groups {
		layout := &layouts[groupIndex]
		count, lines := layout.count, layout.header
		for i, line := range lines {
			g.strong(layer, line, grid.x+2, y+4+float64(i)*18, 12.5, text2)
		}
		countX := grid.x + 2 + g.strongWidth(lines[len(lines)-1], 12.5) + 8
		g.label(layer, count, countX, y+6+float64(len(lines)-1)*18, 11, text3)
		y += max(28, float64(len(lines))*18+10)
		for start := 0; start < len(group.nodes); start += cols {
			end := min(start+cols, len(group.nodes))
			rowH := layout.rowHeights[start/cols]
			for i := start; i < end; i++ {
				n := group.nodes[i]
				left, cw := equalGridTrack(grid.w, 6, cols, i-start)
				box := rect{grid.x + left, y, cw, rowH}
				if g.options.GeometryCheck && g.check != nil {
					geometryCards = append(geometryCards, box)
				}
				if !box.intersects(grid) {
					continue
				}
				m := g.control("node" + n.ID)
				box.y -= 2 * m.hover
				g.nodeSurface(layer, box, m.hover, n.ID == g.view.State.SelectedID, n.ID == g.view.State.SelectedID)
				country, _ := g.nodeRegion(n)
				g.exitFlag(layer, country, rect{box.x + 12, box.y + 12, 20, 14})
				if g.view.State.SelectedID == n.ID {
					g.circle(layer, box.x+cw-15, box.y+17, 3.5, green)
				}
				for j, line := range layout.names[i] {
					g.weightedLabel(layer, line, box.x+40, box.y+11+float64(j)*17.5, 12.5, 620, fg, false)
				}
				delay, c := g.nodeDelay(n.ID)
				dw := max(46, g.weightedWidth(delay, 11, 650, false)+14)
				dr := rect{box.x + box.w - 12 - dw, box.y + rowH - 30, dw, 20}
				g.strong(layer, strings.ToUpper(n.Protocol), box.x+12, dr.y+3, 10, text3)
				// Hit callbacks need identity, not a heap copy of the whole node.
				id := n.ID
				g.addHit("node"+id, box, func() {
					g.controller.Select(id)
					g.controller.Poll()
					g.view = g.controller.View()
					if g.view.State.SelectedID == id {
						g.nodeInspectorOpen = true
					}
					g.dirty = true
				})
				g.nodeToolbarSurface(layer, dr, 10, 0, 0)
				g.centerWeight(layer, delay, dr, 11, 650, c)
				if g.hovered == "nodeProbe"+n.ID {
					g.panel(layer, dr, 10, color.NRGBA{36, 127, 255, 230}, 0)
					g.center(layer, "测速", dr, 10, fg)
				}
				g.addHit("nodeProbe"+id, dr, func() { g.controller.ProbeNode(id) })
			}
			y += rowH + 6
		}
		// The source group-title margins collapse between block siblings.
		// Together with the final 6px row gap this leaves 10px, not 14px.
		y += 4
	}
	g.hitClip = previousClip
	g.totalHeight = toolbarHeight + y - grid.y + g.scroll[1]
	if len(nodes) == 0 {
		g.totalHeight = r.h
	}
	if thumb, visible := scrollThumb(scrollViewport, g.totalHeight-toolbarHeight, g.scroll[1]); visible {
		g.panel(dst, thumb, 1.5, color.NRGBA{211, 224, 242, 76}, 0)
		if g.options.GeometryCheck && g.check != nil {
			g.check.recordGeometry(".node-scrollbar", thumb)
		}
	} else if g.options.GeometryCheck && g.check != nil {
		g.check.recordGeometry(".node-scrollbar")
	}
	if g.options.GeometryCheck && g.check != nil {
		g.check.recordGeometry(".node-card", geometryCards...)
		if !narrow {
			g.check.recordGeometry(".node-inspector", detail)
		}
	}
	if narrow {
		if !g.nodeInspectorOpen {
			return
		}
		previousClip = g.hitClip
		g.hitClip = rect{}
		g.hits = g.hits[:0]
		scrim := rect{0, 0, g.w, g.h}
		g.panel(dst, scrim, 0, color.NRGBA{0, 0, 0, 136}, 0)
		g.addHit("inspectorDismiss", scrim, func() { g.nodeInspectorOpen = false; g.dirty = true })
		w := min(420, g.w-32)
		detail = rect{g.w - w - 16, 66, w, g.h - 82}
		g.drawNodeInspector(dst, detail, true)
		g.hitClip = previousClip
	} else {
		g.drawNodeInspector(dst, detail, false)
	}
}

func inspectorEase(t float64) float64 {
	t = clamp(t, 0, 1)
	lo, hi := 0.0, 1.0
	for range 20 {
		u := (lo + hi) / 2
		x := 3*(1-u)*(1-u)*u*.2 + 3*(1-u)*u*u*.2 + u*u*u
		if x < t {
			lo = u
		} else {
			hi = u
		}
	}
	u := (lo + hi) / 2
	return 3*(1-u)*(1-u)*u*.7 + 3*(1-u)*u*u + u*u*u
}

func (g *Game) drawNodeInspector(dst *ebiten.Image, r rect, narrow bool) {
	g.glass(dst, r, 16)
	if narrow {
		g.addHit("inspectorPanel", r, nil)
	}
	n, ok := g.view.State.Selected()
	if !ok {
		g.label(dst, "请选择节点查看详情", r.x+15, r.y+15, 12, text3)
		return
	}
	if g.inspectorNode.ID != n.ID {
		g.inspectorPrevious, g.inspectorNode = g.inspectorNode, n
		g.inspectorPreviousScroll, g.detailScroll = g.detailScroll, 0
		g.detailChanged = 0
	}
	g.inspectorNode = n
	content := r.inset(15)
	if narrow {
		g.label(dst, "节点信息", content.x, content.y, 13, fg)
		g.button(dst, "inspectorClose", "收起", rect{content.x + content.w - 60, content.y - 3, 60, 28}, func() { g.nodeInspectorOpen = false; g.dirty = true }, false)
		content.y += 40
		content.h -= 40
	}
	g.detailViewport = content
	if g.detailChanged >= .19 || g.inspectorPrevious.ID == "" {
		g.renderInspectorContent(dst, content, n, g.detailScroll, true)
		return
	}
	bounds := image.Rect(int(math.Floor(content.x*g.scale)), int(math.Floor(content.y*g.scale)), int(math.Ceil((content.x+content.w)*g.scale)), int(math.Ceil((content.y+content.h)*g.scale)))
	key := inspectorContentKey{bounds: bounds, node: n.ID, previous: g.inspectorPrevious.ID, exitIP: g.view.Exit.IP, exitCountry: g.view.Exit.Country, scroll: g.detailScroll, previousScroll: g.inspectorPreviousScroll, shade: g.themeShade(), revision: g.view.PresentationRevision, phase: g.view.Status.Phase}
	rebuild := !g.inspectorCached || g.inspectorCacheKey != key
	for _, ptr := range []**ebiten.Image{&g.inspectorLayer, &g.inspectorGhost} {
		if *ptr == nil || (*ptr).Bounds() != bounds {
			if *ptr != nil {
				(*ptr).Dispose()
			}
			*ptr = ebiten.NewImageWithOptions(bounds, nil)
			rebuild = true
		}
		if rebuild {
			(*ptr).Clear()
		}
	}
	if rebuild {
		g.inspectorContentBuilds++
		start := len(g.hits)
		g.renderInspectorContent(g.inspectorGhost, content, g.inspectorPrevious, g.inspectorPreviousScroll, false)
		g.renderInspectorContent(g.inspectorLayer, content, n, g.detailScroll, true)
		g.inspectorHits = append(g.inspectorHits[:0], g.hits[start:]...)
		g.hits = g.hits[:start]
		g.inspectorCacheKey, g.inspectorCached = key, true
	}
	g.hits = append(g.hits, g.inspectorHits...)
	outgoing := clamp(g.detailChanged/.15, 0, 1)
	outgoing = 1 - (1-outgoing)*(1-outgoing)
	incoming := inspectorEase(g.detailChanged / .19)
	op := &ebiten.DrawImageOptions{}
	op.GeoM.Translate(float64(bounds.Min.X), float64(bounds.Min.Y)-4*outgoing*g.scale)
	op.ColorScale.ScaleAlpha(float32(1 - outgoing))
	g.clip(dst, content).DrawImage(g.inspectorGhost, op)
	op = &ebiten.DrawImageOptions{}
	op.GeoM.Translate(float64(bounds.Min.X), float64(bounds.Min.Y)+5*(1-incoming)*g.scale)
	op.ColorScale.ScaleAlpha(float32(incoming))
	g.clip(dst, content).DrawImage(g.inspectorLayer, op)
}

func (g *Game) renderInspectorContent(dst *ebiten.Image, area rect, n model.Node, scroll float64, interactive bool) {
	before := len(g.hits)
	oldClip := g.hitClip
	g.hitClip = area
	defer func() {
		g.hitClip = oldClip
		if !interactive {
			g.hits = g.hits[:before]
		}
	}()
	layer := g.clip(dst, area)
	y := area.y - scroll
	country, origin := g.nodeRegion(n)
	g.exitFlag(layer, country, rect{area.x, y + 3, 24, 16})
	lines := g.wrapWeighted(n.Name, 15, area.w-34, 700, false)
	for i, line := range lines {
		g.weightedLabel(layer, line, area.x+34, y+float64(i)*19.5, 15, 700, fg, false)
	}
	y += float64(len(lines))*19.5 + 3
	meta := model.RegionDisplay(country) + " · " + strings.ToUpper(n.Protocol) + " · " + n.Network
	for _, line := range g.wrap(meta, 11, area.w-34) {
		g.label(layer, line, area.x+34, y, 11, text3)
		y += 16
	}
	y += 12
	source := "手动添加"
	for _, s := range g.view.State.Subscriptions {
		if s.ID == n.SubscriptionID {
			source = s.Name
		}
	}
	delay, _ := g.nodeDelay(n.ID)
	real, tcp := "未测速", "未测速"
	if g.view.State.Settings.TCPOnly {
		tcp = delay
	} else {
		real = delay
	}
	exitIP, provider := "未验证", "—"
	if result, ok := g.view.NodeExits[n.ID]; ok && !result.Failed && result.IP != "" {
		exitIP, provider = result.IP, "该节点 HTTPS 出口实测"
	}
	if g.view.Status.NodeID == n.ID && g.view.Exit.IP != "" && !g.view.Exit.Failed {
		exitIP = g.view.Exit.IP
		provider = "当前连接 HTTPS 出口"
	}
	certificate := "不使用 TLS"
	if n.Security == "tls" {
		certificate = "校验证书和服务器名称"
	}
	if n.Security == "reality" {
		certificate = "REALITY 公钥与服务器名称验证"
	}
	fields := [][2]string{{"所属订阅", source}, {"服务器地址", net.JoinHostPort(n.Server, strconv.Itoa(n.Port))}, {"真连请求耗时", real}, {"TCP 握手", tcp}, {"地区标识来源", origin}, {"实测出口 IP", exitIP}, {"证书策略", certificate}, {"资料来源", provider}}
	// Source grid uses the intrinsic label width, then gives the rest to value.
	// Allow long values to wrap without turning short labels into tall columns.
	for _, f := range fields {
		labelW := g.width(f[0], 11.5)
		valueW := area.w - labelW - 10 - 22
		ll := g.wrap(f[0], 11.5, labelW)
		vl := g.wrapStrong(f[1], 11.5, valueW)
		rh := max(33, max(float64(len(ll))*15, float64(len(vl))*15)+18)
		g.panel(layer, rect{area.x, y, area.w, rh}, 12, color.NRGBA{8, 10, 16, uint8(g.themeShade() * 255)}, .08)
		for i, line := range ll {
			g.label(layer, line, area.x+11, y+9+float64(i)*15, 11.5, text3)
		}
		c := text2
		if f[0] == "真连请求耗时" && !g.view.State.Settings.TCPOnly || f[0] == "TCP 握手" && g.view.State.Settings.TCPOnly {
			_, c = g.nodeDelay(n.ID)
		}
		for i, line := range vl {
			g.strong(layer, line, area.x+area.w-11-g.strongWidth(line, 11.5), y+9+float64(i)*15, 11.5, c)
		}
		y += rh
		y += 6
	}
	actionH := 46.0
	if n.SubscriptionID == "" {
		actionH += 40
	}
	y = max(y+12, area.y+area.h-actionH)
	bw := (area.w - 8) / 2
	g.button(layer, "inspectorProbe", "单节点测速", rect{area.x, y, bw, 34}, func() { g.controller.ProbeNode(n.ID) }, false)
	use := "连接此节点"
	if g.view.Status.NodeID == n.ID && g.view.Status.Phase == kernel.Running {
		use = "当前使用中"
	}
	g.button(layer, "inspectorUse", use, rect{area.x + bw + 8, y, bw, 34}, func() { g.controller.ConnectNode(n.ID) }, true)
	y += 46
	if n.SubscriptionID == "" {
		g.button(layer, "deleteManual", "删除手动节点", rect{area.x, y, min(130, area.w), 30}, func() { g.controller.Open("deleteNode", n.ID) }, false)
		y += 40
	}
	if interactive {
		g.detailHeight = y - area.y + scroll
		g.detailScroll = clamp(g.detailScroll, 0, max(0, g.detailHeight-area.h))
		g.scrollbar(layer, area, g.detailHeight, g.detailScroll)
	}
}

func (g *Game) nodeRegion(n model.Node) (string, string) {
	if g.view.Status.NodeID == n.ID && g.view.Exit.IP != "" && !g.view.Exit.Failed {
		if country := model.NormalizeCountry(g.view.Exit.Country); country != "" {
			return country, "当前连接出口"
		}
	}
	if result, ok := g.view.NodeExits[n.ID]; ok && !result.Failed && result.IP != "" {
		if country := model.NormalizeCountry(result.Country); country != "" {
			return country, "该节点出口实测"
		}
	}
	if country := model.NameRegion(n.Name); country != "other" {
		return country, "节点名称标注"
	}
	return "other", "未识别地区"
}
