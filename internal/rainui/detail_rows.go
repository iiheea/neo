package rainui

import (
	"fmt"
	"github.com/hajimehoshi/ebiten/v2"
	"rain/internal/kernel"
	"rain/internal/model"
	"rain/internal/platform"
)

// Source: liquid-native.js #liquid-exit-results and .insp-kv-list.
// Values remain unknown until the corresponding service provides them.
func (g *Game) nodeScopeLabel() string {
	if g.view.Filter == "manual" {
		return "手动添加"
	}
	for _, s := range g.view.State.Subscriptions {
		if s.ID == g.view.Filter {
			return s.Name
		}
	}
	return "全部来源"
}
func (g *Game) detailRowHeight(label, value string, w float64) float64 {
	lw := min(w*.44, g.width(label, 13))
	return 18 + max(float64(len(g.wrap(label, 13, lw)))*19, float64(len(g.wrapStrong(value, 13, w-lw-32)))*19)
}
func (g *Game) detailRow(dst *ebiten.Image, label, value string, b rect) {
	g.subSurface(dst, b, 12, 0, .08)
	lw := min(b.w*.44, g.width(label, 13))
	for i, line := range g.wrap(label, 13, lw) {
		g.label(dst, line, b.x+11, b.y+9+float64(i)*19, 13, text3)
	}
	for i, line := range g.wrapStrong(value, 13, b.w-lw-32) {
		g.strong(dst, line, b.x+b.w-11-g.strongWidth(line, 13), b.y+9+float64(i)*19, 13, fg)
	}
}
func (g *Game) kernelRows() [][2]string {
	version, strategy := "未运行", "—"
	if g.view.Status.Phase == kernel.Running {
		version = g.kernelVersionLabel("xray", "正在读取内核版本")
	}
	if v := g.uiChoices["routing"]; v != "" {
		strategy = v
	}
	if !g.options.Preview && !g.options.Check {
		strategy = []string{"规则分流", "全局代理", "全部直连"}[g.routingIndex()]
	}
	return [][2]string{{"所属引擎", "Xray"}, {"版本", version}, {"内存", presentMemory(g.view.Memory).kernel}, {"策略", strategy}}
}
func (g *Game) kernelRowsHeight(w float64) float64 {
	h := 0.0
	for _, row := range g.kernelRows() {
		h += g.detailRowHeight(row[0], row[1], w-10) + 8
	}
	return max(0, h-8)
}
func (g *Game) drawKernelRows(dst *ebiten.Image, area rect, y float64) float64 {
	for _, row := range g.kernelRows() {
		h := g.detailRowHeight(row[0], row[1], area.w-10)
		g.detailRow(dst, row[0], row[1], rect{area.x, y, area.w - 10, h})
		y += h + 8
	}
	return y - 8
}
func (g *Game) exitRowsHeight(w float64) float64 {
	h := 0.0
	for _, n := range g.visibleNodes() {
		h += g.detailRowHeight(n.Name+" · "+g.subscriptionName(n.SubscriptionID), g.nodeExitLabel(n.ID), w-10) + 8
	}
	return max(0, h-8)
}
func (g *Game) drawExitRows(dst *ebiten.Image, area rect, y float64) float64 {
	for _, n := range g.visibleNodes() {
		label := n.Name + " · " + g.subscriptionName(n.SubscriptionID)
		value := g.nodeExitLabel(n.ID)
		h := g.detailRowHeight(label, value, area.w-10)
		g.detailRow(dst, label, value, rect{area.x, y, area.w - 10, h})
		y += h + 8
	}
	return y - 8
}
func (g *Game) nodeExitLabel(id string) string {
	r, ok := g.view.NodeExits[id]
	if !ok {
		return "未检测"
	}
	if r.Failed {
		return "检测失败"
	}
	if r.Country != "" {
		return r.IP + " · " + model.RegionDisplay(r.Country)
	}
	return r.IP
}
func (g *Game) previewToggle(title string) {
	if !g.options.Preview && !g.options.Check {
		kind := "system"
		if title == "TUN 虚拟网卡" {
			kind = "tun"
		}
		g.controller.SetProxyMode(kind, !g.proxyEnabled(title))
		return
	}
	if g.uiSwitches == nil {
		g.uiSwitches = map[string]bool{}
	}
	g.uiSwitches[title] = !g.uiSwitches[title]
	g.dirty = true
}
func (g *Game) previewRouting(i int) {
	if i < 0 || i >= 3 {
		return
	}
	if !g.options.Preview && !g.options.Check {
		g.controller.SetRoutingMode([]string{"rule", "global", "direct"}[i])
		return
	}
	if g.uiChoices == nil {
		g.uiChoices = map[string]string{}
	}
	g.uiChoices["routing"] = []string{"规则分流", "全局代理", "全部直连"}[i]
	g.dirty = true
}
func (g *Game) routingIndex() int {
	if !g.options.Preview && !g.options.Check {
		switch g.view.State.Settings.Route() {
		case "global":
			return 1
		case "direct":
			return 2
		}
		return 0
	}
	for i, v := range []string{"规则分流", "全局代理", "全部直连"} {
		if v == g.uiChoices["routing"] {
			return i
		}
	}
	return 0
}

func (g *Game) proxyEnabled(title string) bool {
	if g.options.Preview || g.options.Check {
		return g.uiSwitches[title]
	}
	if g.view.Status.Phase == kernel.Running {
		if title == "TUN 虚拟网卡" {
			return g.view.Network.TUN
		}
		return g.view.Network.SystemProxy
	}
	if title == "TUN 虚拟网卡" {
		return g.view.State.Settings.TUN
	}
	return g.view.State.Settings.SystemProxy
}
func (g *Game) copyLAN() {
	value := fmt.Sprintf("127.0.0.1\nSOCKS5 %d / HTTP %d", g.view.State.Settings.SOCKSPort, g.view.State.Settings.HTTPPort)
	if err := platform.CopyText(value); err != nil {
		g.controller.Notice(err.Error(), true)
		return
	}
	g.controller.Notice("地址已复制", false)
}
