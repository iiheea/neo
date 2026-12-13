package rainui

// Source: liquid-native.js chooseBackups / settingAction, liquid-native.css.
// Drafts belong to the dialog; cancel never changes the saved UI selection.
import (
	"github.com/hajimehoshi/ebiten/v2"
	"rain/internal/kernel"
	"rain/internal/model"
	"sort"
	"strings"
)

func (g *Game) closeModal() { g.choice = nil; g.controller.CloseModal(); g.blur(); g.dirty = true }
func (g *Game) drawSettingsModal(dst *ebiten.Image) bool {
	mode := g.view.Modal
	title, desc, apply := "", "", ""
	w, bh := 540.0, 0.0
	switch mode {
	case "diagnostics":
		g.drawDiagnosticDrawer(dst)
		return true
	case "nodeSheet":
		g.drawNodeSheet(dst)
		return true
	case "backups":
		title, desc, apply, w = "选择备用节点", "按选择顺序切换，最多 5 个。可从不同订阅选择；保存空名单可关闭自动切换。", "保存", 820
		bh = g.backupPickerHeight(min(w, g.w-32) - 44)
	case "coreMap":
		title, apply, bh = "协议指定内核", "保存映射", 269
	case "dns":
		title, apply, bh = "DNS 服务器", "保存", 39
	case "resetSettings":
		title, desc, apply = "恢复默认", "保留订阅与节点，恢复默认设置？", "确认"
		bh = 43
	case "kernel":
		title = "内核运行详情"
		bh = g.kernelRowsHeight(min(w, g.w-32) - 44)
	default:
		return false
	}
	actions := []dialogAction{}
	if mode == "backups" || mode == "resetSettings" {
		actions = append(actions, dialogAction{"modalCancel", "取消", false, g.closeModal})
	}
	if apply != "" {
		actions = append(actions, dialogAction{"modalApply", apply, true, func() { g.applySettingsModal(mode) }})
	}
	fullBodyHeight := g.dialogBodyHeight(bh, min(w, g.w-32)-44)
	l := g.dialog(dst, title, w, fullBodyHeight, actions, mode == "backups")
	area := l.body
	g.setPopupViewport(area, fullBodyHeight)
	old := g.hitClip
	g.hitClip = area
	layer := g.clip(dst, area)
	y := area.y - g.popupScroll
	switch mode {
	case "backups":
		y = g.drawBackupPicker(layer, area, y)
	case "coreMap":
		for _, p := range []string{"VLESS", "VMess", "Trojan", "Shadowsocks", "Hysteria2", "TUIC", "WireGuard"} {
			if p == "TUIC" && !g.options.Preview && !g.options.Check {
				g.label(layer, p, area.x, y+16, 13, text3)
				g.label(layer, "暂不支持", area.x+area.w-10-g.width("暂不支持", 11), y+17, 11, text3)
				y += 37
				continue
			}
			values := []choiceOption{{"自动", "自动"}, {"xray", "xray"}, {"sing-box", "sing-box"}}
			if p == "Hysteria2" || p == "TUIC" || p == "WireGuard" {
				values = []choiceOption{{"自动", "自动"}, {"sing-box", "sing-box"}}
			}
			if !g.options.Preview && !g.options.Check {
				values = []choiceOption{{"自动", "自动"}, {"xray", "xray"}}
				if p == "TUIC" {
					values = []choiceOption{{"自动", "自动"}}
				}
			}
			key := "core:" + p
			value := g.modalDraft[key]
			if value == "" {
				value = "自动"
			}
			g.label(layer, p, area.x, y+16, 13, fg)
			cw := max(112, g.width(value, 11)+40)
			g.choiceButton(layer, "coreMap"+p, value, value, values, rect{area.x + area.w - 10 - cw, y + 10, cw, 27}, func(v string) { g.modalDraft[key] = v; g.dirty = true })
			y += 37
		}
		y += 10
	case "dns":
		g.formEditor(layer, "dns", "", rect{area.x, y, area.w - 10, 39}, false, 2048)
		y += 39
	case "resetSettings":
		y += 13
		for _, line := range g.wrap(desc, 13, area.w-10) {
			g.label(layer, line, area.x, y, 13, fg)
			y += 17
		}
		y += 13
	case "kernel":
		y = g.drawKernelRows(layer, area, y)
	}
	y = g.dialogError(layer, area, y)
	g.hitClip = old
	g.scrollbar(dst, area, fullBodyHeight, g.popupScroll)
	return true
}
func (g *Game) applySettingsModal(mode string) {
	if !g.options.Preview && !g.options.Check {
		ok := false
		switch mode {
		case "backups":
			ok = g.controller.SaveBackups(g.backupDraft)
		case "dns":
			ok = g.controller.SaveDNS(g.fieldText("dns"))
		case "coreMap":
			s := g.view.State.Settings.Copy()
			s.CoreMap = map[string]string{}
			for k, v := range g.modalDraft {
				if strings.HasPrefix(k, "core:") && v != "" && v != "自动" {
					s.CoreMap[strings.TrimPrefix(k, "core:")] = v
				}
			}
			ok = g.controller.SaveBehaviorSettings(s)
		case "resetSettings":
			ok = g.controller.ResetSettings()
		}
		if ok {
			g.closeModal()
		} else {
			g.modalUIError = "未保存，请检查输入或查看日志"
			g.dirty = true
		}
		return
	}
	if g.uiChoices == nil {
		g.uiChoices = map[string]string{}
	}
	switch mode {
	case "backups":
		g.backupSelection = append([]string(nil), g.backupDraft...)
	case "dns":
		g.uiChoices["dns"] = strings.TrimSpace(g.fieldText("dns"))
	case "coreMap":
		for k, v := range g.modalDraft {
			g.uiChoices[k] = v
		}
	case "resetSettings":
		g.uiChoices = map[string]string{}
		g.uiSwitches = map[string]bool{}
		g.backupSelection = nil
	}
	g.closeModal()
	g.controller.Notice("预览中的临时选择已应用", false)
}
func (g *Game) backupOptions() []choiceOption {
	options := []choiceOption{{"all", "全部订阅"}, {"selected", "已选备用"}, {"manual", "手动添加"}}
	for _, s := range g.view.State.Subscriptions {
		name := s.Name
		if s.Disabled {
			name += " · 已停用"
		}
		options = append(options, choiceOption{s.ID, name})
	}
	return options
}
func (g *Game) backupRank(id string) int {
	for i, v := range g.backupDraft {
		if v == id {
			return i
		}
	}
	return -1
}
func (g *Game) toggleBackup(id string) {
	i := g.backupRank(id)
	if i >= 0 {
		g.backupDraft = append(g.backupDraft[:i], g.backupDraft[i+1:]...)
	} else {
		if id == g.view.State.SelectedID {
			return
		}
		if len(g.backupDraft) >= 5 {
			g.controller.Notice("最多选择 5 个备用节点，请先移除一个", false)
			return
		}
		g.backupDraft = append(g.backupDraft, id)
	}
	g.dirty = true
}
func (g *Game) subscriptionName(id string) string {
	for _, s := range g.view.State.Subscriptions {
		if s.ID == id {
			return s.Name
		}
	}
	return "手动添加"
}
func (g *Game) backupVisible() []model.Node {
	query := strings.ToLower(strings.TrimSpace(g.fieldText("backupSearch")))
	nodes := g.view.State.Nodes
	if g.backupSource == "selected" {
		nodes = nil
		for _, id := range g.backupDraft {
			for _, n := range g.view.State.Nodes {
				if n.ID == id {
					nodes = append(nodes, n)
					break
				}
			}
		}
	}
	out := []model.Node{}
	for _, n := range nodes {
		source := n.SubscriptionID
		if source == "" {
			source = "manual"
		}
		if g.backupSource != "all" && g.backupSource != "selected" && g.backupSource != source {
			continue
		}
		if query != "" && !strings.Contains(strings.ToLower(n.Name+" "+g.subscriptionName(n.SubscriptionID)), query) {
			continue
		}
		out = append(out, n)
	}
	// Presentation order must never mutate the stored failover sequence.
	if g.backupSource != "selected" {
		active := g.view.State.PrimarySubscriptionID
		if g.view.Status.Phase == kernel.Running {
			for _, n := range g.view.State.Nodes {
				if n.ID == g.view.Status.NodeID {
					active = n.SubscriptionID
					break
				}
			}
		}
		rank := func(n model.Node) int {
			if !g.view.State.NodeEnabled(n) {
				return 2
			}
			if n.SubscriptionID == active {
				return 0
			}
			return 1
		}
		sort.SliceStable(out, func(i, j int) bool { return rank(out[i]) < rank(out[j]) })
	}
	return out
}
