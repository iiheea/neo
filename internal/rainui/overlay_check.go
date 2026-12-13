package rainui

import (
	"fmt"
	"github.com/hajimehoshi/ebiten/v2"
	"rain/internal/client"
	"rain/internal/kernel"
	"strings"
	"time"
)

func (v *visualCheck) overlaySteps(g *Game) {
	v.shellFixtures(g)
	// The migrated diagnostics correctly require a connected session. Supply
	// an isolated layout fixture rather than relying on a missing run button.
	g.view.Status = kernel.Status{Phase: kernel.Running, NodeID: g.view.State.SelectedID, Since: time.Unix(1796900000, 0)}
	v.usageStatus = &client.View{Status: g.view.Status, Exit: g.view.Exit}
	g.pollDiagnostics()
	g.setPage(2)
	v.steps = []checkStep{
		{.4, "04-subscriptions-collapsed-a", nil},
		{.7, "05-subscriptions-collapsed-b", nil},
		{.8, "", func(g *Game) { g.toggleSubscription("preview-a") }},
		{1.5, "06-subscriptions-expanded-a", nil},
		{1.8, "07-subscriptions-expanded-b", nil},
		{2, "overlay-wallpaper", func(g *Game) { g.wallpaperOpen = true; g.dirty = true }},
		{2.5, "overlay-subscription", func(g *Game) { g.wallpaperOpen = false; g.openModal("subscription", "") }},
		{3, "overlay-node-import", func(g *Game) { g.openModal("nodes", "") }},
		{3.5, "overlay-warp-confirm", func(g *Game) { g.openModal("warp", "") }},
		{4, "overlay-ports", func(g *Game) { g.editPorts() }},
		{4.5, "overlay-port-error", func(g *Game) { g.setField("socks", "0"); g.applyModal("ports") }},
		{5, "overlay-dns", func(g *Game) { g.openModal("dns", ""); g.setField("dns", "1.1.1.1") }},
		{5.5, "overlay-core-map", func(g *Game) { g.openModal("coreMap", "") }},
		{6, "overlay-core-map-menu", func(g *Game) { v.click(g, "coreMapVLESS") }},
		{6.5, "overlay-kernel", func(g *Game) { g.openModal("kernel", "") }},
		{7, "overlay-backups", func(g *Game) { g.openModal("backups", "") }},
		{7.5, "overlay-backup-selection", func(g *Game) { g.toggleBackup(g.view.State.Nodes[4].ID); g.toggleBackup(g.view.State.Nodes[5].ID) }},
		{8, "overlay-backup-other-source", func(g *Game) { g.backupSource = "preview-b"; g.dirty = true }},
		{8.5, "overlay-backup-empty", func(g *Game) { g.setField("backupSearch", "no-such-node") }},
		{8.7, "", func(g *Game) {
			if len(g.backupSelection) != 0 {
				v.failures = append(v.failures, "draft changed saved backup selection")
			}
			g.closeModal()
			g.openModal("backups", "")
			if len(g.backupDraft) != 0 {
				v.failures = append(v.failures, "cancel retained backup draft")
			}
			for _, n := range g.view.State.Nodes {
				g.toggleBackup(n.ID)
			}
			if len(g.backupDraft) != 5 {
				v.failures = append(v.failures, "backup limit is not five")
			}
			g.applySettingsModal("backups")
			if len(g.backupSelection) != 5 {
				v.failures = append(v.failures, "backup apply lost selection")
			}
		}},
		{9, "overlay-diagnostics", func(g *Game) { g.openModal("diagnostics", "") }},
		{9.5, "overlay-diagnostic-pending", func(g *Game) { v.click(g, "diagnosticRun") }},
		{10.8, "overlay-diagnostic-feedback", nil},
		{11, "overlay-diagnostic-results", func(g *Game) {
			*g.operation("diagnostics") = operationState{}
			g.diagnosticRows = []diagnosticRow{
				{name: "Google / HTTPS", route: "当前分流路径", detail: "隔离布局样例：等待真实检测结果", label: "未检测", response: "—"},
				{name: "长服务名称用于确认诊断信息保留", route: "当前分流路径", detail: "隔离布局样例：较长的错误说明应完整换行，不能挤掉右侧结果。", label: "失败", response: "未发出网络请求"},
			}
			g.dirty = true
		}},
		{11.2, "overlay-sheet", func(g *Game) { g.openModal("nodeSheet", "") }},
		{11.7, "overlay-exit-list", func(g *Game) { g.openModal("exitTests", "") }},
		{12.2, "overlay-small-backups", func(g *Game) { ebiten.SetWindowSize(900, 600); g.openModal("backups", "") }},
		{12.7, "overlay-small-bottom", func(g *Game) { g.popupScroll = 100000; g.dirty = true }},
		{13.2, "overlay-small-overscroll", func(g *Game) {
			if g.popupScroll <= 0 {
				v.failures = append(v.failures, "backup scroll fixture has no scrollable contents")
			}
			v.checkPopupEndpoint(g, -1)
		}},
		{13.7, "overlay-small-reverse", func(g *Game) {
			if !g.scrollPopup(1) {
				v.failures = append(v.failures, "reverse scroll stuck at bottom")
			}
			g.dirty = true
		}},
		{14.2, "overlay-small-filtered", func(g *Game) { g.setField("backupSearch", "no-matching-node"); g.dirty = true }},
		{14.7, "", func(g *Game) {
			if g.popupScroll != 0 {
				v.failures = append(v.failures, "filter did not clamp before rendering")
			}
			v.checkPopupEndpoint(g, -1)
		}},
		{15.2, "overlay-long-error", func(g *Game) {
			g.openModal("nodes", "")
			g.modalUIError = strings.Repeat("导入失败，旧节点保留。no-space-error-description-", 30)
			g.dirty = true
		}},
		{15.7, "overlay-long-error-bottom", func(g *Game) { g.popupScroll = 100000; g.dirty = true }},
		{16.2, "overlay-keyboard", func(g *Game) {
			g.openModal("subscription", "")
			g.setField("name", "Rain · 订阅")
			g.keyboardFocus = "modalClose"
		}},
		{16.8, "overlay-input-selection", func(g *Game) {
			g.focused = "name"
			g.keyboardFocus = "fieldname"
			g.field("name").field.Focus()
			g.field("name").selectRange(0, len(g.fieldText("name")))
			g.dirty = true
		}},
		{17.4, "", func(g *Game) {
			for _, h := range g.keyboardTargets() {
				if h.id != "modalClose" && h.id != "modalApply" && h.id != "fieldname" && h.id != "fieldsource" {
					v.failures = append(v.failures, "background control in modal tab order: "+h.id)
				}
			}
			g.closeModal()
			g.wallpaperOpen = true
			g.dirty = true
		}},
		{18, "overlay-wallpaper-focus", func(g *Game) {
			for _, h := range g.keyboardTargets() {
				if h.id != "slider0" && h.id != "slider1" && h.id != "slider2" && h.id != "wallpaperImport" && h.id != "wallpaperRemove" {
					v.failures = append(v.failures, "background control in wallpaper tab order: "+h.id)
				}
			}
			g.keyboardFocus = "wallpaperImport"
		}},
		{18.6, "", func(g *Game) { v.finish(g) }},
	}
	v.stepReady = g.clock + v.steps[0].at
}

func (v *visualCheck) checkPopupEndpoint(g *Game, wheel float64) {
	position := g.popupScroll
	for range 500 {
		if g.scrollPopup(wheel) || g.popupScroll != position {
			v.failures = append(v.failures, "endpoint wheel changed cached popup position")
			break
		}
	}
}
func (v *visualCheck) click(g *Game, id string) {
	for _, h := range g.hits {
		if h.id == id && h.action != nil {
			h.action()
			return
		}
	}
	v.failures = append(v.failures, fmt.Sprintf("control %s missing", id))
}
