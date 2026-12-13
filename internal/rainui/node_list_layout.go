package rainui

import (
	"fmt"
	"rain/internal/client"
	"rain/internal/model"
)

// Only the current page's current view is retained. No historical views,
// raster images, animation values, screen positions or timestamps are cached.
// Revision covers persisted node/subscription edits; presentation covers
// completed probe/input events. Memory/log publications do not change either
// node data or node order. A replacement source slice is checked separately.
type nodeListKey struct {
	revision, presentation  uint64
	source                  *model.Node
	controller              *client.Controller
	count, status           int
	filter, query, selected string
}

type nodeListLayoutCache struct {
	valid, layoutValid bool
	key                nodeListKey
	nodes              []model.Node
	groups             []nodeGroup
	width, scale       float64
	layouts            []nodeGroupLayout
}

type nodeGroupLayout struct {
	count      string
	header     []string
	names      [][]string
	rowHeights []float64
}

const nodeScrollGutter = 14.0 // 10px scrollbar track plus 4px host padding.

// The scroll viewport owns the full width; the card grid stops before its
// stable scrollbar gutter. Draw and hit-test cards only in the content rect.
func nodeGridViewports(view rect) (content, scroll rect) {
	content, scroll = view, view
	content.w = max(0, view.w-nodeScrollGutter)
	return content, scroll
}

func (g *Game) preparedNodeList() *nodeListLayoutCache {
	var source *model.Node
	if len(g.view.Nodes) > 0 {
		source = &g.view.Nodes[0]
	}
	key := nodeListKey{revision: g.view.Revision, presentation: g.view.PresentationRevision, source: source, controller: g.controller, count: len(g.view.Nodes), status: g.nodeStatus, filter: g.view.Filter, query: g.fieldText("nodeSearch"), selected: g.view.State.SelectedID}
	c := &g.nodeList
	if c.valid && c.key == key {
		return c
	}
	nodes := g.visibleNodes()
	// The original stable sorting function owns its copied group slices.
	// Neither filtering nor sorting can mutate the controller's source view.
	*c = nodeListLayoutCache{valid: true, key: key, nodes: nodes, groups: g.nodeGroups(nodes)}
	return c
}

func (c *nodeListLayoutCache) prepareLayout(g *Game, width float64) []nodeGroupLayout {
	if c.layoutValid && c.width == width && c.scale == g.scale {
		return c.layouts
	}
	cols := max(1, int((width+6)/(176+6)))
	layouts := make([]nodeGroupLayout, len(c.groups))
	for groupIndex, group := range c.groups {
		layout := &layouts[groupIndex]
		layout.count = fmt.Sprintf("%d 个节点", len(group.nodes))
		countW := g.width(layout.count, 11)
		layout.header = g.wrapStrong(group.name, 12.5, max(20, width-countW-14))
		layout.names = make([][]string, len(group.nodes))
		layout.rowHeights = make([]float64, (len(group.nodes)+cols-1)/cols)
		for start := 0; start < len(group.nodes); start += cols {
			end := min(start+cols, len(group.nodes))
			rowH := cssFloor(85.4)
			for i := start; i < end; i++ {
				n := group.nodes[i]
				_, cw := equalGridTrack(width, 6, cols, i-start)
				nameW := cw - 51
				if g.view.State.SelectedID == n.ID {
					nameW -= 14
				}
				layout.names[i] = g.wrapWeighted(n.Name, 12.5, nameW, 620, false)
				rowH = max(rowH, 22+max(cssFloor(36.4), float64(len(layout.names[i]))*17.5)+7+20)
			}
			layout.rowHeights[start/cols] = rowH
		}
	}
	c.layoutValid, c.width, c.scale, c.layouts = true, width, g.scale, layouts
	return c.layouts
}
