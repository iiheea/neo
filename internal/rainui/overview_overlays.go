package rainui

// Source: index.html #diag-drawer / #node-sheet and liquid-native.js.
// Diagnostics uses received HTTP results from the current connection session.
import (
	"fmt"
	"github.com/hajimehoshi/ebiten/v2"
	"image/color"
	"rain/internal/kernel"
	"strings"
)

func (g *Game) drawDiagnosticDrawer(dst *ebiten.Image) {
	r := rect{g.w - min(560, g.w-40) - 20, 20, min(560, g.w-40), g.h - 40}
	g.modalGlass(dst, r, 24)
	g.addHit("modalDismiss", rect{0, 0, g.w, g.h}, g.closeModal)
	g.addHit("modalSurface", r, nil)
	g.weightedLabel(dst, "服务连通性", r.x+20, r.y+22, 17, 700, fg, false)
	g.button(dst, "modalClose", "收起", rect{r.x + r.w - 64, r.y + 20, 44, 27}, g.closeModal, false)
	connected := g.diagnosticSession() != (diagnosticSessionKey{})
	if connected {
		label := "开始检测"
		op := g.operation("diagnostics")
		if op.busy() {
			label = "停止检测"
		}
		g.button(dst, "diagnosticRun", label, rect{r.x + r.w - 138, r.y + 20, 66, 27}, func() {
			if op.busy() {
				if !g.options.Preview && !g.options.Check {
					g.stopDiagnostics()
				}
				return
			}
			g.modalUIError = ""
			g.beginOperation("diagnostics")
			g.dirty = true
		}, true)
		g.segmented(dst, "diagnosticModes", []string{"当前节点", "分流路径"}, rect{r.x + 20, r.y + 59, 144, 34}, g.diagnosticMode, func(i int) {
			if g.diagnosticMode != i {
				g.clearDiagnostics()
				g.diagnosticMode = i
			}
			g.dirty = true
		})
		score := g.diagnosticScore
		if score == "" {
			score = "—"
		}
		g.weightedLabel(dst, score, r.x+r.w-20-g.weightedWidth(score, 20, 700, false), r.y+62, 20, 700, green, false)
		if d := g.diagnostic; d != nil && d.active {
			progress := fmt.Sprintf("%d / %d", d.finished, len(g.diagnosticRows))
			g.label(dst, progress, r.x+r.w-64-g.width(progress, 11), r.y+68, 11, text3)
		}
	} else {
		g.label(dst, "未连接", r.x+20, r.y+70, 12, text3)
	}
	op := g.operation("diagnostics")
	area := rect{r.x + 20, r.y + 105, r.w - 40, r.h - 125}
	total := g.diagnosticRowsHeight(area.w)
	if op.phase == "error" && op.opacity > 0 {
		total += float64(len(g.wrap(errorSummary(op.message), 11, area.w-10)))*11*1.6 + 12
	}
	// Clamp before culling/painting. Clamping afterward caches an empty layer
	// at a stale scroll position when rows shrink or the viewport changes.
	g.setPopupViewport(area, total)
	layer := g.clip(dst, area)
	old := g.hitClip
	g.hitClip = area
	y := area.y - g.popupScroll
	y = g.drawDiagnosticRows(layer, area, y)
	// The overview and drawer share the same bounded result set.
	if op.phase == "error" && op.opacity > 0 {
		y += g.paragraph(layer, errorSummary(op.message), rect{area.x, y, area.w - 10, 0}, 11, alpha(text3, op.opacity)) + 12
	}
	g.hitClip = old
	g.scrollbar(dst, area, total, g.popupScroll)
}
func (g *Game) drawNodeSheet(dst *ebiten.Image) {
	r := g.nodeSheetGeometry()
	g.nodeSheetBounds = r
	g.modalGlass(dst, r, 24)
	g.drawNodeSheetContent(dst, r)
}

func (g *Game) paintNodeSheetContent(dst *ebiten.Image, r rect) {
	l := g.prepareNodeSheetLayout()
	g.addHit("modalDismiss", rect{0, 0, g.w, g.h}, g.closeModal)
	g.addHit("modalSurface", r, nil)
	g.panel(dst, rect{r.x + (r.w-42)/2, r.y + 14, 42, 4}, 2, color.NRGBA{255, 255, 255, 71}, 0)
	g.strong(dst, "切换当前节点", r.x+18, r.y+30, 14.5, fg)
	g.button(dst, "modalClose", "收起", rect{r.x + r.w - 62, r.y + 28, 44, 27}, g.closeModal, false)
	area := rect{r.x + 18, r.y + 65, r.w - 36, r.h - 83}
	layer := g.clip(dst, area)
	old := g.hitClip
	g.hitClip = area
	g.setPopupViewport(area, l.height)
	for _, group := range l.groups {
		y := area.y + group.y - g.popupScroll
		for j, line := range group.lines {
			g.strong(layer, line, area.x, y+float64(j)*18, 12.5, text2)
		}
		g.label(layer, group.count, area.x+area.w-g.width(group.count, 11), y+2, 11, text3)
	}
	for _, item := range l.items {
		n, b := item.node, item.box
		b.x += area.x
		b.y += area.y - g.popupScroll
		if !b.intersects(area) {
			continue
		}
		inUse := n.ID == g.view.Status.NodeID && g.view.Status.Phase == kernel.Running
		g.nodeSurface(layer, b, g.control("sheetNode"+n.ID).hover, false, inUse)
		country, _ := g.nodeRegion(n)
		g.exitFlag(layer, country, rect{b.x + 12, b.y + 13, 20, 14})
		for j, line := range item.lines {
			g.weightedLabel(layer, line, b.x+40, b.y+11+float64(j)*17.5, 12.5, 620, fg, false)
		}
		if inUse {
			g.circle(layer, b.x+b.w-15.5, b.y+18.5, 3.5, green)
		}
		delay, ink := g.nodeDelay(n.ID)
		g.strong(layer, strings.ToUpper(n.Protocol), b.x+12, b.y+b.h-27, 10, text3)
		dw := max(46, g.weightedWidth(delay, 11, 650, false)+14)
		dr := rect{b.x + b.w - 12 - dw, b.y + b.h - 30, dw, 20}
		g.panel(layer, dr, 10, white(.08), 0)
		g.centerWeight(layer, delay, dr, 11, 650, ink)
		g.addHit("sheetNode"+n.ID, b, func() { g.controller.Select(n.ID); g.closeModal() })
	}
	if len(l.items) == 0 {
		g.paragraph(layer, "暂无节点，导入节点或添加订阅后可以在这里切换。", rect{area.x, area.y + 20, area.w, 0}, 12, text3)
	}
	g.hitClip = old
	g.scrollbar(dst, area, l.height, g.popupScroll)
}
