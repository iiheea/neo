package rainui

import (
	"fmt"
	"rain/internal/model"
	"sort"
	"strings"

	"github.com/hajimehoshi/ebiten/v2"
)

// Keep every source label visible. The original header is a 65%-wide inline
// tab row; when imported subscription names outgrow it, flow complete pills
// onto additional rows instead of drawing clipped, unreachable labels.
func nodeSourceTabsLayout(area rect, widths, heights []float64) (rect, []rect) {
	if len(widths) == 0 || len(widths) != len(heights) || area.w <= 0 {
		return rect{}, nil
	}
	const (
		outerPadding = 4.0
		itemGap      = 4.0
		rowGap       = 4.0
	)
	maxInnerWidth := max(1, area.w*.65-outerPadding*2)
	boxes := make([]rect, len(widths))
	rowWidths, rowHeights := []float64{}, []float64{}
	row, cursor := 0, 0.0
	for i, width := range widths {
		width = clamp(width, 1, maxInnerWidth)
		itemHeight := max(26, heights[i])
		gap := 0.0
		if cursor > 0 {
			gap = itemGap
		}
		if cursor+gap+width > maxInnerWidth && cursor > 0 {
			row++
			cursor = 0
			gap = 0
		}
		if row == len(rowWidths) {
			rowWidths = append(rowWidths, 0)
			rowHeights = append(rowHeights, 0)
		}
		cursor += gap
		boxes[i] = rect{x: cursor, y: float64(row), w: width, h: itemHeight}
		cursor += width
		rowWidths[row] = max(rowWidths[row], cursor)
		rowHeights[row] = max(rowHeights[row], itemHeight)
	}

	contentWidth := 0.0
	contentHeight := outerPadding * 2
	rowTops := make([]float64, len(rowWidths))
	for i, width := range rowWidths {
		contentWidth = max(contentWidth, width)
		rowTops[i] = area.y + outerPadding
		if i > 0 {
			rowTops[i] = rowTops[i-1] + rowHeights[i-1] + rowGap
			contentHeight += rowGap
		}
		contentHeight += rowHeights[i]
	}
	contentWidth += outerPadding * 2
	viewport := rect{x: area.x + area.w - contentWidth, y: area.y, w: contentWidth, h: contentHeight}
	for i := range boxes {
		row := int(boxes[i].y)
		boxes[i].x += viewport.x + outerPadding
		boxes[i].y = rowTops[row]
	}
	return viewport, boxes
}

func (g *Game) prepareNodeSourceTabs(area rect, names []string) (rect, []rect, [][]string) {
	widths, heights, lines := make([]float64, len(names)), make([]float64, len(names)), make([][]string, len(names))
	maxPillWidth := max(1, area.w*.65-8)
	for i, name := range names {
		widths[i] = min(maxPillWidth, g.weightedWidth(name, 13, 600, false)+22)
		lines[i] = g.wrapWeighted(name, 13, max(1, widths[i]-22), 600, false)
		heights[i] = max(26, float64(len(lines[i]))*16.1+6)
	}
	viewport, buttons := nodeSourceTabsLayout(area, widths, heights)
	return viewport, buttons, lines
}

func (g *Game) visibleNodes() []model.Node {
	query := strings.ToLower(strings.TrimSpace(g.fieldText("nodeSearch")))
	// The controller already owns the source-filtered immutable view. All
	// callers read it; grouping makes its own copy before sorting.
	if len(g.view.Nodes) == 0 {
		return nil
	}
	if query == "" && g.nodeStatus == 0 {
		return g.view.Nodes
	}
	var nodes []model.Node
	for _, n := range g.view.Nodes {
		if g.nodeStatus != 0 {
			_, failed, known := g.controller.Delay(n.ID)
			if g.nodeStatus == 1 && (!known || failed) || g.nodeStatus == 2 && (!known || !failed) || g.nodeStatus == 3 && known {
				continue
			}
		}
		if query != "" {
			source := "手动添加"
			for _, s := range g.view.State.Subscriptions {
				if s.ID == n.SubscriptionID {
					source = s.Name
				}
			}
			if !strings.Contains(strings.ToLower(n.Name+" "+n.Protocol+" "+n.Server+" "+source+" "+model.RegionDisplay(model.NameRegion(n.Name))), query) {
				continue
			}
		}
		nodes = append(nodes, n)
	}
	return nodes
}

type nodeGroup struct {
	id, name string
	nodes    []model.Node
}

func (g *Game) nodeGroups(nodes []model.Node) []nodeGroup {
	groups := []nodeGroup{}
	index := map[string]int{}
	for _, n := range nodes {
		if !g.view.State.NodeEnabled(n) {
			continue
		}
		i, ok := index[n.SubscriptionID]
		if !ok {
			i = len(groups)
			name := "手动添加"
			for _, s := range g.view.State.Subscriptions {
				if s.ID == n.SubscriptionID {
					name = s.Name
				}
			}
			groups = append(groups, nodeGroup{id: n.SubscriptionID, name: name})
			index[n.SubscriptionID] = i
		}
		groups[i].nodes = append(groups[i].nodes, n)
	}
	score := func(n model.Node) int64 {
		ms, failed, known := g.controller.Delay(n.ID)
		if !known {
			return 9999
		}
		if failed {
			return 99999
		}
		return ms
	}
	for i := range groups {
		sort.SliceStable(groups[i].nodes, func(a, b int) bool { return score(groups[i].nodes[a]) < score(groups[i].nodes[b]) })
	}
	return groups
}

func (g *Game) probeVisible(nodes []model.Node, failedOnly bool) {
	ids := []string{}
	for _, n := range nodes {
		_, failed, known := g.controller.Delay(n.ID)
		if !failedOnly || failed || !known {
			ids = append(ids, n.ID)
		}
	}
	g.controller.ProbeVisible(ids)
}

func (g *Game) drawNodeToolbar(dst *ebiten.Image, nodes []model.Node) float64 {
	r := g.content
	regions := map[string]bool{}
	for _, n := range nodes {
		country, _ := g.nodeRegion(n)
		regions[country] = true
	}
	g.label(dst, fmt.Sprintf("%d 个节点 · %d 个地区", len(nodes), len(regions)), r.x, r.y+8, 14, text3)
	names := []string{"全部来源"}
	ids := []string{""}
	for _, s := range g.view.State.Subscriptions {
		names = append(names, s.Name)
		ids = append(ids, s.ID)
	}
	names = append(names, "手动添加")
	ids = append(ids, "manual")
	tabBox, tabButtons, lines := g.prepareNodeSourceTabs(r, names)
	// This shell is a card surface: its opacity and optional blur follow the
	// same global appearance controls as the node cards and detail panel.
	style := nodeToolbarMaterial(g.wallpaper != nil, g.themeShade(), 0, 0)
	g.cardSurface(dst, tabBox, 16, style.tint, []float32{0, 0, 0, 0})
	g.sourceCardShadow(dst, tabBox, "subscription-parent-shadow")
	clip := g.clip(dst, tabBox)
	previous := g.hitClip
	g.hitClip = intersectRect(tabBox, r)
	for i, b := range tabButtons {
		if ids[i] == g.view.Filter {
			g.lens(clip, b, min(16, b.h/2), false)
		}
		c := text3
		if ids[i] == g.view.Filter {
			c = fg
		}
		textHeight := float64(len(lines[i])) * 16.1
		textY := b.y + (b.h-textHeight)/2
		for lineIndex, line := range lines[i] {
			lineBox := rect{x: b.x, y: textY + float64(lineIndex)*16.1, w: b.w, h: 16.1}
			g.centerWeight(clip, line, lineBox, 13, 600, c)
		}
		id := ids[i]
		g.addHit(fmt.Sprintf("nodeSource%d", i), b, func() { g.controller.Filter(id); g.scroll[1] = 0; g.dirty = true })
	}
	g.hitClip = previous
	y := r.y + tabBox.h + 14
	// Original toolbar uses flex wrapping. Keep controls complete at 900px.
	// Source toolbar controls keep their intrinsic widths; the search box does
	// not consume all the remaining space and push Import onto another row.
	searchW := 210.0
	g.editor(dst, "nodeSearch", "搜索节点名称 / 协议 / 地址…", rect{r.x, y, searchW, 32}, false, 600)
	x := r.x + searchW + 8
	if x+180 > r.x+r.w {
		x = r.x
		y += 40
	}
	g.segmented(dst, "nodeStatus", []string{"全部", "可用", "超时", "未测"}, rect{x, y, 180, 32}, g.nodeStatus, func(i int) { g.nodeStatus = i; g.scroll[1] = 0; g.dirty = true })
	x += 188
	probeLabel := "全部测速"
	if g.view.Probing {
		probeLabel = fmt.Sprintf("停止 %d / %d", g.view.ProbeDone, g.view.ProbeTotal)
	}
	actions := []struct {
		id, title string
		w         float64
		fn        func()
		primary   bool
	}{
		{"probe", probeLabel, max(66, g.strongWidth(probeLabel, 13)+20), func() { g.probeVisible(nodes, false) }, true},
		{"retest", "补测未通过", 77, func() { g.probeVisible(nodes, true) }, false},
		{"nodeExitCheck", "出口检测", 66, func() { g.openModal("exitTests", "") }, false},
		{"addNodes", "＋ 导入 / WARP", 110, func() { g.openModal("nodes", "") }, false},
	}
	for _, a := range actions {
		if x+a.w > r.x+r.w {
			x = r.x
			y += 35
		}
		g.nodeToolbarButton(dst, a.id, a.title, rect{x, y + 3.5, a.w, 27}, a.fn, a.primary)
		x += a.w + 8
	}
	return y - r.y + 44
}
