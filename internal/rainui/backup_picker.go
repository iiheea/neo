package rainui

import (
	"fmt"
	"github.com/hajimehoshi/ebiten/v2"
	"image"
	"math"
	"rain/internal/model"
	"strconv"
	"strings"
)

type backupChip struct {
	id, text string
	box      rect
}
type backupCard struct {
	node model.Node
	box  rect
}
type backupLayout struct {
	source, search, count, selected rect
	label                           string
	chips                           []backupChip
	cards                           []backupCard
	description                     []string
	height                          float64
	empty                           rect
}

const backupDescription = "按选择顺序切换，最多 5 个。可从不同订阅选择；保存空名单可关闭自动切换。"

func (g *Game) backupLayout(width float64) backupLayout {
	l := backupLayout{}
	l.description = g.wrap(backupDescription, 13, width-10)
	y := float64(len(l.description))*20 + 12
	l.label = "全部订阅"
	for _, o := range g.backupOptions() {
		if o.value == g.backupSource {
			l.label = o.label
		}
	}
	sourceW := min(width-10, max(160, min(260, g.width(l.label, 14)+44)))
	sourceH := max(32, float64(len(g.wrap(l.label, 14, sourceW-44)))*18+14)
	l.source = rect{0, y, sourceW, sourceH}
	l.search = rect{sourceW + 10, y, width - sourceW - 20, 39}
	if l.search.w < 160 {
		l.search = rect{0, y + sourceH + 10, width - 10, 39}
	}
	y = max(y+sourceH, l.search.y+l.search.h) + 12
	l.count = rect{0, y, width - 10, 27}
	l.selected = rect{width - 76, y, 66, 27}
	y += 39
	x, lineH := 0.0, 0.0
	for i, id := range g.backupDraft {
		name := "已失效节点"
		for _, n := range g.view.State.Nodes {
			if n.ID == id {
				name = n.Name
				break
			}
		}
		title := fmt.Sprintf("%d · %s", i+1, name)
		w := min(width-10, g.width(title, 13)+42)
		h := max(30, float64(len(g.wrap(title, 13, w-38)))*18.5+16)
		if x+w > width-10+.1 {
			x = 0
			y += lineH + 7
			lineH = 0
		}
		l.chips = append(l.chips, backupChip{id, title, rect{x, y, w, h}})
		x += w + 7
		lineH = max(lineH, h)
	}
	if lineH > 0 {
		y += lineH + 12
	}
	cols := 3
	if g.w <= 680 {
		cols = 2
	}
	if g.w <= 430 {
		cols = 1
	}
	cw := (width - 10 - float64(cols-1)*10) / float64(cols)
	nodes := g.backupVisible()
	for start := 0; start < len(nodes); start += cols {
		end := min(start+cols, len(nodes))
		rh := 0.0
		for _, n := range nodes[start:end] {
			src := g.subscriptionName(n.SubscriptionID)
			if n.ID == g.view.State.SelectedID {
				src = "当前主节点"
			}
			nameH := float64(len(g.wrapWeighted(n.Name, 14, cw-80, 620, false))) * 21
			rh = max(rh, 22+max(36.4, nameH)+9+20+9+float64(len(g.wrap(src, 12, cw-24)))*18)
		}
		for i := start; i < end; i++ {
			l.cards = append(l.cards, backupCard{nodes[i], rect{float64(i-start) * (cw + 10), y, cw, rh}})
		}
		y += rh + 10
	}
	if len(nodes) > 0 {
		y -= 10
	} else {
		l.empty = rect{0, y, width - 10, 44 + float64(len(g.wrap("没有匹配节点；可以切换订阅或清空搜索。", 14, width-54)))*17}
		y += l.empty.h
	}
	l.height = y
	return l
}
func (g *Game) backupPickerHeight(width float64) float64 { return g.backupLayout(width).height }
func moveRect(r rect, x, y float64) rect                 { r.x += x; r.y += y; return r }
func (g *Game) drawBackupPicker(dst *ebiten.Image, area rect, y float64) float64 {
	l := g.backupLayout(area.w)
	for i, line := range l.description {
		g.label(dst, line, area.x, y+float64(i)*20, 13, text3)
	}
	g.choiceButton(dst, "backupSource", l.label, g.backupSource, g.backupOptions(), moveRect(l.source, area.x, y), func(v string) { g.backupSource = v; g.dirty = true })
	g.formEditor(dst, "backupSearch", "搜索节点或来源", moveRect(l.search, area.x, y), false, 1024)
	g.label(dst, fmt.Sprintf("已选 %d / 5", len(g.backupDraft)), area.x, y+l.count.y+6, 14, text2)
	g.button(dst, "backupSelected", "查看已选", moveRect(l.selected, area.x, y), func() {
		if g.backupSource == "selected" {
			g.backupSource = "all"
		} else {
			g.backupSource = "selected"
		}
		g.dirty = true
	}, false)
	for _, c := range l.chips {
		b := moveRect(c.box, area.x, y)
		g.subSurface(dst, b, 18, 0, .17)
		for j, line := range g.wrap(c.text, 13, b.w-38) {
			g.label(dst, line, b.x+11, b.y+8+float64(j)*18.5, 13, fg)
		}
		g.icon(dst, "close", b.x+b.w-21, b.y+(b.h-12)/2, 12, text3)
		g.addHit("backupRemove"+c.id, b, func() { g.toggleBackup(c.id) })
	}
	for _, c := range l.cards {
		n, b := c.node, moveRect(c.box, area.x, y)
		if !b.intersects(area) {
			continue
		}
		rank := g.backupRank(n.ID)
		current := n.ID == g.view.State.SelectedID
		disabled := (current && rank < 0) || !g.view.State.NodeEnabled(n)
		output, original := dst, b
		if disabled {
			// Source opacity applies to the whole group, including its flag.
			bounds := image.Rect(0, 0, int(math.Ceil(b.w*g.scale)), int(math.Ceil(b.h*g.scale)))
			if g.backupDisabledLayer == nil || g.backupDisabledLayer.Bounds() != bounds {
				if g.backupDisabledLayer != nil {
					g.backupDisabledLayer.Dispose()
				}
				g.backupDisabledLayer = ebiten.NewImageWithOptions(bounds, nil)
			}
			dst = g.backupDisabledLayer
			dst.Clear()
			b.x, b.y = 0, 0
		}
		m := g.control("backupNode" + n.ID)
		if disabled {
			m.hover = 0
		}
		g.nodeSurface(dst, b, m.hover, rank >= 0, false)
		ink := fg
		country, _ := g.nodeRegion(n)
		g.exitFlag(dst, country, rect{b.x + 12, b.y + 14, 20, 14})
		for j, line := range g.wrapWeighted(n.Name, 14, b.w-80, 620, false) {
			g.weightedLabel(dst, line, b.x+39, b.y+12+float64(j)*21, 14, 620, ink, false)
		}
		circle := rect{b.x + b.w - 34, b.y + 12, 22, 22}
		g.subSurface(dst, circle, 11, 0, 0)
		value := "＋"
		if rank >= 0 {
			value = strconv.Itoa(rank + 1)
			g.circle(dst, circle.x+11, circle.y+11, 11, accent)
		}
		g.center(dst, value, circle, 13, fg)
		src := g.subscriptionName(n.SubscriptionID)
		if current {
			src = "当前主节点"
		}
		lines := g.wrap(src, 12, b.w-24)
		sy := b.y + b.h - 11 - float64(len(lines))*18
		for j, line := range lines {
			g.label(dst, line, b.x+12, sy+float64(j)*18, 12, text3)
		}
		delay, delayInk := g.nodeDelay(n.ID)
		dw := max(46, g.weightedWidth(delay, 13, 650, false)+14)
		dr := rect{b.x + b.w - 12 - dw, sy - 29, dw, 20}
		g.panel(dst, dr, 10, white(.08), 0)
		g.centerWeight(dst, delay, dr, 13, 650, delayInk)
		g.strong(dst, strings.ToUpper(n.Protocol), b.x+12, dr.y+3, 12, text3)
		if !disabled {
			g.addHit("backupNode"+n.ID, b, func() { g.toggleBackup(n.ID) })
		} else {
			op := &ebiten.DrawImageOptions{}
			op.GeoM.Translate(original.x*g.scale, original.y*g.scale)
			op.ColorScale.ScaleAlpha(.45)
			output.DrawImage(dst, op)
		}
		dst = output
	}
	if l.empty.h > 0 {
		b := moveRect(l.empty, area.x, y)
		g.paragraph(dst, "没有匹配节点；可以切换订阅或清空搜索。", b.inset(22), 13, text3)
	}
	return y + l.height
}
