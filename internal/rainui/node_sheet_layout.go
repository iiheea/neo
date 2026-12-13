package rainui

import (
	"fmt"
	"math"
	"rain/internal/kernel"
	"rain/internal/model"
	"strings"

	"github.com/hajimehoshi/ebiten/v2"
)

type nodeSheetItem struct {
	node  model.Node
	box   rect
	lines []string
}
type nodeSheetGroup struct {
	lines []string
	count string
	y     float64
}
type nodeSheetLayout struct {
	width, scale           float64
	revision, presentation uint64
	id                     string
	valid                  bool
	activeID               string
	height                 float64
	groups                 []nodeSheetGroup
	items                  []nodeSheetItem
}

// Text measurement, grouping and sorting depend on data/width, not on the
// sheet's animation clock. Retain one bounded layout and replace on change.
func (g *Game) prepareNodeSheetLayout() *nodeSheetLayout {
	c := &g.nodeSheetLayout
	width := min(1040, g.w-36) - 36
	activeID := ""
	if g.view.Status.Phase == kernel.Running {
		activeID = g.view.Status.NodeID
	}
	if c.valid && c.width == width && c.scale == g.scale && c.revision == g.view.Revision && c.id == g.view.ModalID && c.activeID == activeID {
		return c
	}
	*c = nodeSheetLayout{valid: true, width: width, scale: g.scale, revision: g.view.Revision, presentation: g.view.PresentationRevision, id: g.view.ModalID, activeID: activeID}
	g.nodeSheetLayoutBuilds++
	var nodes []model.Node
	for _, n := range g.view.State.Nodes {
		if g.view.State.NodeEnabled(n) && (c.id == "" || n.SubscriptionID == c.id || c.id == "manual" && n.SubscriptionID == "") {
			nodes = append(nodes, n)
		}
	}
	y := 0.0
	for _, group := range g.nodeGroups(nodes) {
		count := fmt.Sprintf("%d 个节点", len(group.nodes))
		lines := g.wrapStrong(group.name, 12.5, width-g.width(count, 11)-18)
		c.groups = append(c.groups, nodeSheetGroup{lines, count, y})
		y += max(30, float64(len(lines))*18+12)
		cols := max(1, int((width-10+6)/182))
		cw := (width - 10 - float64(cols-1)*6) / float64(cols)
		for start := 0; start < len(group.nodes); start += cols {
			end := min(start+cols, len(group.nodes))
			first := len(c.items)
			rh := 85.4
			for i := start; i < end; i++ {
				n := group.nodes[i]
				nameWidth := cw - 51
				if n.ID == g.view.Status.NodeID && g.view.Status.Phase == kernel.Running {
					nameWidth -= 14
				}
				lines := g.wrapWeighted(n.Name, 12.5, nameWidth, 620, false)
				rh = max(rh, 22+max(36.4, float64(len(lines))*17.5)+7+20)
				c.items = append(c.items, nodeSheetItem{n, rect{float64(i-start) * (cw + 6), y, cw, 0}, lines})
			}
			for i := first; i < len(c.items); i++ {
				c.items[i].box.h = rh
			}
			y += rh + 6
		}
		y += 12
	}
	if len(nodes) == 0 {
		y = 90
	}
	c.height = y
	return c
}

type nodeSheetContentKey struct {
	presentation           uint64
	box                    rect
	scale, scroll          float64
	layoutBuild            int
	hover                  string
	hoverValue, closeHover float64
	closePress             float64
	hoverStates            uint64
	shade                  float64
	exitCountry, exitIP    string
	exitFailed             bool
}

func (g *Game) drawNodeSheetContent(dst *ebiten.Image, r rect) {
	l := g.prepareNodeSheetLayout()
	g.setPopupViewport(rect{r.x + 18, r.y + 65, r.w - 36, r.h - 83}, l.height)
	hover, hv := "", 0.0
	if strings.HasPrefix(g.hovered, "sheetNode") {
		hover, hv = g.hovered, g.control(g.hovered).hover
	}
	// Include the fading-out hover too, otherwise a cached row can retain its
	// hover surface when the pointer moves into the sheet's empty space.
	hoverStates := uint64(0)
	for i, item := range g.nodeSheetLayout.items {
		id := "sheetNode" + item.node.ID
		if c := g.controls[id]; c != nil && c.hover != 0 {
			hover += id
			hv += c.hover
			hoverStates ^= math.Float64bits(c.hover) * uint64(i*2+1)
		}
	}
	close := g.control("modalClose")
	key := nodeSheetContentKey{presentation: g.view.PresentationRevision, box: r, scale: g.scale, scroll: g.popupScroll, layoutBuild: g.nodeSheetLayoutBuilds, hover: hover, hoverValue: hv, closeHover: close.hover, closePress: close.press, hoverStates: hoverStates, shade: g.themeShade(), exitCountry: g.view.Exit.Country, exitIP: g.view.Exit.IP, exitFailed: g.view.Exit.Failed}
	if g.nodeSheetContent == nil || g.nodeSheetContentKey != key {
		if g.nodeSheetContent == nil || g.nodeSheetContent.Bounds() != pixelBounds(r, g.scale) {
			if g.nodeSheetContent != nil {
				g.nodeSheetContent.Dispose()
			}
			g.nodeSheetContent = ebiten.NewImageWithOptions(pixelBounds(r, g.scale), nil)
		}
		g.nodeSheetContent.Clear()
		g.nodeSheetContentBuilds++
		start, clip := len(g.hits), g.hitClip
		g.hitClip = rect{}
		g.paintNodeSheetContent(g.nodeSheetContent, r)
		g.hitClip = clip
		g.nodeSheetHits = append(g.nodeSheetHits[:0], g.hits[start:]...)
		g.hits = g.hits[:start]
		key.scroll = g.popupScroll
		g.nodeSheetContentKey = key
	}
	op := &ebiten.DrawImageOptions{}
	op.GeoM.Translate(float64(g.nodeSheetContent.Bounds().Min.X), float64(g.nodeSheetContent.Bounds().Min.Y))
	dst.DrawImage(g.nodeSheetContent, op)
	g.hits = append(g.hits, g.nodeSheetHits...)
}

func (g *Game) releaseNodeSheetContent() {
	if g.nodeSheetContent != nil {
		g.nodeSheetContent.Dispose()
		g.nodeSheetContent = nil
	}
	g.nodeSheetHits = nil
}

func (g *Game) nodeSheetGeometry() rect {
	l := g.prepareNodeSheetLayout()
	w := min(1040, g.w-36)
	h := min(min(480, g.h*.55), 83+l.height)
	return rect{(g.w - w) / 2, g.h - h - 18, w, h}
}

// Keep a changing connected dashboard/subscription visible behind the glass.
// A static page is sampled once; caching never freezes its moving effects.
func (g *Game) movingModalBackground() bool {
	if g.page == 2 {
		return g.visibleSubscriptionCards()
	}
	if g.page == 0 {
		return g.orbRect.inset(-40).intersects(g.content) || g.view.Status.Phase == kernel.Starting || g.view.Status.Phase == kernel.Running || g.heroWaveOpacity.value != g.heroWaveOpacity.target
	}
	if g.page == 4 {
		for _, s := range g.operations {
			if s.busy() && s.seenBuild == g.baseBuilds {
				return true
			}
		}
	}
	return g.page == 1 && g.detailChanged < .27
}
