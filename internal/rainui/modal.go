package rainui

import (
	"fmt"
	"github.com/hajimehoshi/ebiten/v2"
	"image/color"
	"io"
	"os"
	"rain/internal/platform"
	"strconv"
	"strings"
)

func (g *Game) openModal(mode, id string) {
	g.choice = nil
	g.modalUIError = ""
	g.modalDraft = map[string]string{}
	for k, v := range g.uiChoices {
		g.modalDraft[k] = v
	}
	g.setField("name", "")
	g.setField("source", "")
	if mode == "backups" {
		g.backupSource = "all"
		g.backupDraft = append([]string(nil), g.savedBackups()...)
		g.setField("backupSearch", "")
	}
	g.controller.Open(mode, id)
	g.popupScroll = 0
	g.popupViewport, g.popupHeight = rect{}, 0
	g.dirty = true
}
func (g *Game) drawModal(dst *ebiten.Image) {
	// Production dialogs are siblings of the wallpaper view-stage, so they
	// do not inherit that stage's readability shadow.
	previousShadow := g.textShadowMode
	g.textShadowMode = textShadowNone
	defer func() { g.textShadowMode = previousShadow }()
	if g.drawSettingsModal(dst) {
		return
	}
	mode := g.view.Modal
	title, apply, description := "详情", "", ""
	bodyHeight := 0.0
	actions := []dialogAction{}
	switch mode {
	case "nodes":
		title, apply, bodyHeight = "导入节点 / WARP", "导入", 144
		actions = append(actions, dialogAction{"modalImportFile", "从文件导入", false, g.importNodeFile}, dialogAction{"modalWarp", "注册 WARP", false, func() { g.openModal("warp", "") }})
	case "subscription", "editSubscription":
		title, apply, bodyHeight = "添加订阅", "保存", 108
		if mode == "editSubscription" {
			title = "编辑订阅"
		}
	case "deleteNode", "deleteSubscription", "warp":
		title, apply = "删除手动节点", "确认"
		description = "确认删除这个手动节点？"
		if mode == "deleteNode" {
			title = "删除手动节点"
			for _, n := range g.view.State.Nodes {
				if n.ID == g.view.ModalID {
					description = "确认删除「" + n.Name + "」（" + n.Server + ":" + fmt.Sprint(n.Port) + "）？"
					break
				}
			}
		}
		if mode == "deleteSubscription" {
			title, description = "删除订阅", "同时移除其节点，其他订阅保持原样。"
			for _, s := range g.view.State.Subscriptions {
				if s.ID == g.view.ModalID {
					description = "确认删除订阅「" + s.Name + "」及其节点？"
					break
				}
			}
		}
		if mode == "warp" {
			title, description = "注册 WARP", "向 Cloudflare 注册 WARP 并添加节点？"
		}
		bodyHeight = 26 + float64(len(g.wrap(description, 13, min(486, g.w-86))))*17
		actions = append(actions, dialogAction{"modalCancel", "取消", false, g.closeModal})
	case "ports":
		title, apply, bodyHeight = "本地代理端口", "应用端口", 108
	case "subscriptionInterval":
		title, apply, bodyHeight = "更新间隔（小时）", "保存", 39
	case "filter":
		title = "节点分组"
		names := []string{"全部订阅", "手动节点"}
		for _, s := range g.view.State.Subscriptions {
			names = append(names, s.Name)
		}
		for _, name := range names {
			bodyHeight += max(40, float64(len(g.wrap(name, 12, min(496, g.w-76)-38)))*18+18) + 6
		}
	case "exitTests":
		title, apply = "出口地区检测 · "+g.nodeScopeLabel(), "检测未确认节点"
		if g.view.ExitChecking {
			apply = fmt.Sprintf("停止 %d / %d", g.view.ExitDone, g.view.ExitTotal)
		}
		bodyHeight = g.exitRowsHeight(min(496, g.w-76))
	default:
		bodyHeight = 43
	}
	if apply != "" {
		label := apply
		if g.view.Busy && (g.view.BusyID == "import" || g.view.BusyID == "warp") {
			label = "获取中…"
			if g.view.BusyID == "warp" {
				label = "注册中…"
			}
		}
		actions = append(actions, dialogAction{"modalApply", label, true, func() { g.applyModal(mode) }})
	}
	fullBodyHeight := g.dialogBodyHeight(bodyHeight, min(496, g.w-76))
	l := g.dialog(dst, title, 540, fullBodyHeight, actions, false)
	area := l.body
	g.setPopupViewport(area, fullBodyHeight)
	old := g.hitClip
	g.hitClip = area
	body := g.clip(dst, area)
	y := area.y - g.popupScroll
	switch mode {
	case "nodes":
		g.formEditor(body, "source", "分享链接、节点列表或 WireGuard 配置", rect{area.x, y, area.w - 10, 144}, true, 4<<20)
		y += 144
	case "subscription", "editSubscription":
		for _, f := range []struct{ id, title string }{{"name", "名称"}, {"source", "订阅地址或本地文件"}} {
			labelW := g.width(f.title, 13)
			g.label(body, f.title, area.x, y+21, 13, fg)
			g.formEditor(body, f.id, "", rect{area.x + labelW + 16, y + 10, area.w - labelW - 26, 39}, false, 16384)
			y += 49
		}
		y += 10
	case "ports":
		for _, f := range []struct{ id, title string }{{"socks", "SOCKS5"}, {"http", "HTTP"}} {
			lw := g.width(f.title, 13)
			g.label(body, f.title, area.x, y+21, 13, fg)
			g.formEditor(body, f.id, "", rect{area.x + lw + 16, y + 10, area.w - lw - 26, 39}, false, 5)
			y += 49
		}
		y += 10
	case "subscriptionInterval":
		g.formEditor(body, "interval", "12", rect{area.x, y, area.w - 10, 39}, false, 3)
		y += 39
	case "filter":
		names, ids := []string{"全部订阅", "手动节点"}, []string{"", "manual"}
		for _, s := range g.view.State.Subscriptions {
			names = append(names, s.Name)
			ids = append(ids, s.ID)
		}
		for i, s := range names {
			lines := g.wrap(s, 12, area.w-38)
			b := rect{area.x, y, area.w - 10, max(40, float64(len(lines))*18+18)}
			y += b.h + 6
			if !b.intersects(area) {
				continue
			}
			if ids[i] == g.view.Filter || g.hovered == fmt.Sprintf("filter%d", i) {
				g.panel(body, b, 14, color.NRGBA{116, 190, 255, 22}, .12)
			}
			for j, line := range lines {
				g.label(body, line, b.x+13, b.y+9+float64(j)*18, 12, fg)
			}
			if ids[i] == g.view.Filter {
				g.icon(body, "check", b.x+b.w-24, b.y+(b.h-12)/2, 12, accent)
			}
			g.addHit(fmt.Sprintf("filter%d", i), b, func() { g.controller.Filter(ids[i]); g.scroll[1] = 0; g.closeModal() })
		}
	case "deleteNode", "deleteSubscription", "warp":
		y += 13
		for _, line := range g.wrap(description, 13, area.w-10) {
			g.label(body, line, area.x, y, 13, fg)
			y += 17
		}
		y += 13
	case "exitTests":
		y = g.drawExitRows(body, area, y)
	}
	y = g.dialogError(body, area, y)
	g.hitClip = old
	g.scrollbar(dst, area, fullBodyHeight, g.popupScroll)
}
func (g *Game) applyModal(mode string) {
	if g.view.Busy && (g.view.BusyID == "import" || g.view.BusyID == "warp") {
		return
	}
	switch mode {
	case "nodes", "subscription":
		g.controller.Import(mode, g.fieldText("name"), g.fieldText("source"))
	case "editSubscription":
		g.controller.EditSubscription(g.view.ModalID, g.fieldText("name"), g.fieldText("source"))
	case "deleteNode", "deleteSubscription":
		g.controller.Delete()
	case "warp":
		g.controller.RegisterWARP()
		g.dirty = true
	case "exitTests":
		ids := make([]string, 0, len(g.visibleNodes()))
		for _, n := range g.visibleNodes() {
			ids = append(ids, n.ID)
		}
		g.controller.CheckNodeExits(ids)
		g.dirty = true
	case "ports":
		s := g.view.State.Settings
		a, e := strconv.Atoi(strings.TrimSpace(g.fieldText("socks")))
		if e != nil || a < 1024 || a > 65535 {
			g.modalUIError = "SOCKS 端口须为 1024–65535"
			g.dirty = true
			return
		}
		b, e := strconv.Atoi(strings.TrimSpace(g.fieldText("http")))
		if e != nil || b < 1024 || b > 65535 || a == b {
			g.modalUIError = "HTTP 端口须为 1024–65535，且不能与 SOCKS 相同"
			g.dirty = true
			return
		}
		s.SOCKSPort, s.HTTPPort = a, b
		if g.controller.SaveSettings(s) {
			g.closeModal()
		}
	case "subscriptionInterval":
		h, e := strconv.Atoi(strings.TrimSpace(g.fieldText("interval")))
		if e != nil || h < 1 || h > 720 {
			g.modalUIError = "更新间隔须为 1–720 小时"
			g.dirty = true
			return
		}
		s := g.view.State.Settings
		s.AutoUpdateHours = h
		if g.controller.SaveSettings(s) {
			g.closeModal()
		}
	}
}
func (g *Game) importNodeFile() {
	p, e := platform.ChooseNodeFile(0)
	if e != nil {
		g.modalUIError = e.Error()
		g.dirty = true
		return
	}
	if p == "" {
		return
	}
	f, e := os.Open(p)
	if e != nil {
		g.modalUIError = e.Error()
		g.dirty = true
		return
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, (4<<20)+1))
	if e != nil {
		g.modalUIError = e.Error()
		g.dirty = true
		return
	}
	if len(b) > 4<<20 {
		g.modalUIError = "导入文件不能超过 4 MiB"
		g.dirty = true
		return
	}
	g.setField("source", string(b))
	g.controller.Import("nodes", "", string(b))
}
