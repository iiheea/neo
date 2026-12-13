package rainui

// Catalogue: liquid-data.js. Geometry: set-cats / set-item-row / operation-control.
import (
	"encoding/json"
	"fmt"
	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/text/v2"
	"math"
	"rain/internal/maintenance"
	"rain/internal/platform"
	"strconv"
	"strings"
	"sync"
)

type settingItem struct {
	Title   string   `json:"title"`
	Desc    string   `json:"desc"`
	Type    string   `json:"type"`
	Value   any      `json:"value"`
	Btn     string   `json:"btn"`
	Key     string   `json:"key"`
	Options []string `json:"options"`
}
type settingGroup struct {
	ID    string        `json:"id"`
	Name  string        `json:"name"`
	Items []settingItem `json:"items"`
}

var settingSource struct {
	sync.Once
	groups []settingGroup
}

func sourceSettings() []settingGroup {
	settingSource.Do(func() {
		b, e := resources.ReadFile("assets/settings-source.json")
		if e != nil {
			panic(e)
		}
		if e = json.Unmarshal(b, &settingSource.groups); e != nil {
			panic(e)
		}
	})
	return settingSource.groups
}
func (g *Game) settingRows(category int) []settingItem {
	rows := append([]settingItem(nil), sourceSettings()[category].Items...)
	for i := range rows {
		r := &rows[i]
		switch r.Key {
		case "port-socks":
			r.Desc = fmt.Sprintf("127.0.0.1:%d", g.view.State.Settings.SOCKSPort)
			r.Btn = fmt.Sprintf("%d · 修改", g.view.State.Settings.SOCKSPort)
		case "port-http":
			r.Desc = fmt.Sprintf("127.0.0.1:%d", g.view.State.Settings.HTTPPort)
			r.Btn = fmt.Sprintf("%d · 修改", g.view.State.Settings.HTTPPort)
		case "up-xray":
			r.Desc = g.kernelVersionLabel("xray", "正在读取内核版本")
		case "up-sing":
			r.Desc = g.kernelVersionLabel("sing", "正在读取内核版本")
		case "up-mihomo":
			r.Desc = g.kernelVersionLabel("mihomo", "正在读取内核版本")
		case "core-map":
			r.Desc = "当前节点由 Xray 运行；sing-box 用于 TUN"
		case "export-cfg":
			r.Desc = "导出节点、订阅与设置 (.json)"
		case "export-diag":
			r.Desc = "导出版本、协议与内存摘要 (.json)"
		case "failover":
			selected := g.savedBackups()
			if len(selected) > 0 {
				r.Btn = fmt.Sprintf("已选 %d / 5", len(selected))
			}
		case "dns":
			r.Desc = g.view.State.Settings.DNSServer()
			if v := g.uiChoices["dns"]; v != "" && (g.options.Preview || g.options.Check) {
				r.Desc = v
			}
		}
		if r.Title == "当前版本" {
			r.Value = maintenance.Version
			r.Desc = "Rain"
		}
		if r.Title == "真连测速" {
			r.Value = !g.view.State.Settings.TCPOnly
			if g.view.State.Settings.TCPOnly {
				r.Desc = "关闭后只测节点 TCP 握手，不代表代理能访问网络"
			} else {
				r.Desc = "通过节点请求 HTTPS 204，显示完整请求耗时"
			}
		}
		if r.Type == "sw" {
			if !g.options.Preview && !g.options.Check {
				r.Value = g.savedSwitch(r.Title)
			} else if v, ok := g.uiSwitches[r.Title]; ok {
				r.Value = v
			} else if r.Title != "真连测速" {
				r.Value = false
			}
		}
		if r.Type == "select" {
			if r.Title == "日志保留天数" && !g.options.Preview && !g.options.Check {
				r.Value = fmt.Sprintf("%d 天", g.view.State.Settings.RetentionDays())
			} else if v := g.uiChoices[r.Title]; v != "" {
				r.Value = v
			}
		}
	}
	// The former runtime's Rust implementation option does not apply to Go.
	if category == 3 {
		out := rows[:0]
		for _, r := range rows {
			if r.Title != "Rust 配置构建器" {
				out = append(out, r)
			}
		}
		rows = out
	}
	return rows
}
func (g *Game) editPorts() {
	g.openModal("ports", "")
	g.setField("socks", fmt.Sprint(g.view.State.Settings.SOCKSPort))
	g.setField("http", fmt.Sprint(g.view.State.Settings.HTTPPort))
}
func (g *Game) chooseKernel() {
	p, e := platform.ChooseKernel(0)
	if e != nil {
		g.controller.Notice(e.Error(), true)
		return
	}
	if p != "" {
		s := g.view.State.Settings
		s.KernelPath = p
		g.controller.SaveSettings(s)
	}
}
func (g *Game) settingAction(r settingItem) {
	switch r.Key {
	case "port-socks", "port-http":
		g.editPorts()
	case "failover":
		g.openModal("backups", "")
		g.backupSource = "all"
		g.backupDraft = append([]string(nil), g.savedBackups()...)
		g.setField("backupSearch", "")
	case "core-map":
		g.openModal("coreMap", "")
		if !g.options.Preview && !g.options.Check {
			for k, v := range g.view.State.Settings.CoreMap {
				g.modalDraft["core:"+k] = v
			}
		}
	case "dns":
		g.openModal("dns", "")
		value := g.view.State.Settings.DNSServer()
		if g.options.Preview || g.options.Check {
			value = g.uiChoices["dns"]
		}
		g.setField("dns", value)
	case "reset-def":
		g.openModal("resetSettings", "")
	default:
		g.beginOperation(r.Key)
	}
}
func (g *Game) toggleSetting(r settingItem) {
	if r.Title == "真连测速" {
		s := g.view.State.Settings
		s.TCPOnly = !s.TCPOnly
		g.controller.SaveSettings(s)
		return
	}
	if g.options.Preview || g.options.Check {
		if g.uiSwitches == nil {
			g.uiSwitches = map[string]bool{}
		}
		v, _ := r.Value.(bool)
		g.uiSwitches[r.Title] = !v
		g.dirty = true
		return
	}
	s := g.view.State.Settings.Copy()
	switch r.Title {
	case "开机自动启动":
		s.AutoStart = !s.AutoStart
	case "关闭窗口最小化到托盘":
		s.CloseToTray = !s.CloseToTray
	case "自动修复系统代理":
		s.AutoRepairProxy = !s.AutoRepairProxy
	case "异常退出自动重启":
		s.AutoRestartKernel = !s.AutoRestartKernel
	case "国内域名与 IP 直连":
		s.BypassChina = !s.BypassChina
	default:
		g.controller.Notice("无法识别此设置", true)
		return
	}
	g.controller.SaveBehaviorSettings(s)
}

func (g *Game) savedBackups() []string {
	if g.options.Preview || g.options.Check {
		return g.backupSelection
	}
	return g.view.State.Settings.BackupNodeIDs
}

func (g *Game) savedSwitch(title string) bool {
	s := g.view.State.Settings
	switch title {
	case "真连测速":
		return !s.TCPOnly
	case "开机自动启动":
		return s.AutoStart
	case "关闭窗口最小化到托盘":
		return s.CloseToTray
	case "自动修复系统代理":
		return s.AutoRepairProxy
	case "异常退出自动重启":
		return s.AutoRestartKernel
	case "国内域名与 IP 直连":
		return s.BypassChina
	}
	return false
}

type settingGeometry struct {
	box, copy, control rect
	title, desc        []string
	result             []string
	valueLines         []string
	resultOpacity      float64
}

func (g *Game) settingLayout(item settingItem, content rect, y float64) settingGeometry {
	b := rect{content.x + 18, y, content.w - 46, 0}
	controlW := math.Ceil(g.fonts.cssTextWidth(item.Btn, 13*g.scale, 600, false)/g.scale*64)/64 + 22
	if item.Type == "sw" {
		controlW = 46
	}
	if item.Type == "text" {
		controlW = math.Ceil(g.fonts.cssTextWidth(fmt.Sprint(item.Value), 12.5*g.scale, 600, true)/g.scale*64)/64 + 16
	}
	if item.Type == "select" {
		controlW = max(112, g.weightedWidth(fmt.Sprint(item.Value), 13, 600, false)+38)
	}
	operation := isOperationKey(item.Key)
	if operation {
		controlW = max(108, min(200, b.w-30-16-180))
	}
	controlW = min(controlW, b.w-30)
	copyW := b.w - 30 - 16 - controlW
	stack := copyW < 180
	if stack {
		copyW = b.w - 30
	}
	titles := g.wrapStrong(item.Title, 14, copyW)
	descs := g.wrap(item.Desc, 13, copyW)
	copyH := float64(len(titles))*21 + 4 + float64(len(descs))*19
	result, resultH, opacity := []string(nil), 0.0, 0.0
	if operation {
		result, resultH, opacity = g.operationResult(item.Key, controlW)
	}
	valueLines := []string(nil)
	controlH := 27.0
	if item.Type == "sw" {
		controlH = 26
	}
	if item.Type == "select" {
		controlH = max(27, float64(len(g.wrapWeighted(fmt.Sprint(item.Value), 13, controlW-38, 600, false)))*18+8)
	}
	if item.Type == "text" {
		valueLines = wrapText(fmt.Sprint(item.Value), controlW-16, func(s string) float64 {
			return text.Advance(s, g.fonts.tabular(12.5*g.scale, 600)) / g.scale
		})
		controlH = max(20, float64(len(valueLines))*18+6)
	}
	controlH += resultH
	innerH := max(copyH, controlH)
	if stack {
		innerH = copyH + 16 + controlH
	}
	b.h = innerH + 26
	cp := rect{b.x + 15, b.y + 13 + (innerH-copyH)/2, copyW, copyH}
	ctl := rect{b.x + b.w - 15 - controlW, b.y + 13 + (innerH-controlH)/2, controlW, 27}
	if stack {
		cp.y = b.y + 13
		ctl.y = cp.y + copyH + 16
	}
	if item.Type == "sw" {
		ctl.h = 26
	}
	if item.Type == "text" || item.Type == "select" {
		ctl.h = controlH
	}
	return settingGeometry{box: b, copy: cp, control: ctl, title: titles, desc: descs, result: result, valueLines: valueLines, resultOpacity: opacity}
}
func isOperationKey(key string) bool {
	switch key {
	case "up-xray", "up-sing", "up-mihomo", "app-update", "clean-tun", "export-cfg", "export-diag", "reset-def":
		return true
	}
	return false
}
func (g *Game) drawSettings(dst *ebiten.Image) {
	r := g.content
	groups := sourceSettings()
	navH := 20 + float64(len(groups))*36 + float64(len(groups)-1)*4
	nav := rect{r.x, r.y, 184, navH}
	content := rect{r.x + 196, r.y, r.w - 196, r.h}
	if g.w <= 920 {
		nav.w = r.w
		content = rect{r.x, r.y + navH + 12, r.w, r.h - navH - 12}
	}
	g.glass(dst, nav, 16)
	g.glass(dst, content, 16)
	var geometryCategories, geometryRows, geometryCopy, geometryControls []rect
	sx, sy := sliderScale(g.settingsElapsed, true)
	g.lens(dst, scaleRect(rect{nav.x + 10, nav.y + 10 + g.settingsPosition*40, nav.w - 20, 36}, sx, sy), 11, false)
	for i, group := range groups {
		b := rect{nav.x + 10, nav.y + 10 + float64(i)*40, nav.w - 20, 36}
		geometryCategories = append(geometryCategories, b)
		ink := text2
		if i == g.settingsCategory {
			ink = fg
		}
		weight := 560
		if i == g.settingsCategory {
			weight = 650
		}
		g.weightedLabel(dst, group.Name, b.x+12, b.y+9, 14, weight, ink, false)
		g.label(dst, fmt.Sprint(len(g.settingRows(i))), b.x+b.w-24, b.y+10, 12.5, text3)
		g.addHit(fmt.Sprintf("settingsCategory%d", i), b, func() { g.settingsCategory = i; g.scroll[4] = 0; g.choice = nil; g.dirty = true })
	}
	clip := content.inset(1)
	old := g.hitClip
	g.hitClip = clip
	defer func() { g.hitClip = old }()
	layer := g.clip(dst, clip)
	y := content.y + 14 - g.scroll[4]
	for i, row := range g.settingRows(g.settingsCategory) {
		l := g.settingLayout(row, content, y)
		geometryRows = append(geometryRows, l.box)
		geometryCopy = append(geometryCopy, l.copy)
		geometryControls = append(geometryControls, l.control)
		y += l.box.h + 8
		if !l.box.intersects(content) {
			continue
		}
		id := fmt.Sprintf("settingsRow%d-%d", g.settingsCategory, i)
		hover := g.control(id).hover
		if l.box.contains(g.mouseX, g.mouseY) && g.view.Modal == "" && g.hovered != "" {
			hover = max(hover, g.control(g.hovered).hover)
		}
		rim := .08 + .06*hover
		g.addHit(id, l.box, nil)
		g.subSurface(layer, l.box, 11, hover, rim)
		for j, line := range l.title {
			g.strong(layer, line, l.copy.x, l.copy.y+float64(j)*21, 14, fg)
		}
		for j, line := range l.desc {
			g.label(layer, line, l.copy.x, l.copy.y+float64(len(l.title))*21+4+float64(j)*19, 13, text3)
		}
		switch row.Type {
		case "sw":
			on, _ := row.Value.(bool)
			g.focusSwitch(layer, fmt.Sprintf("settingsSwitch%d-%d", g.settingsCategory, i), l.control, on, func() { g.toggleSetting(row) })
		case "text":
			g.panel(layer, l.control, l.control.h/2, white(.08), .1)
			for j, line := range l.valueLines {
				face := g.fonts.tabular(12.5*g.scale, 600)
				op := &text.DrawOptions{}
				op.GeoM.Translate((l.control.x+(l.control.w-text.Advance(line, face)/g.scale)/2)*g.scale, (l.control.y+(l.control.h-float64(len(l.valueLines))*18)/2+float64(j)*18)*g.scale)
				op.ColorScale.ScaleWithColor(g.themeColor(text2))
				g.drawTextShadow(layer, line, face, fontKey{fontSizeKey(12.5 * g.scale), 600, false}, op, text2.A)
				g.drawSourceText(layer, line, face, fontKey{fontSizeKey(12.5 * g.scale), 600, false}, g.themeColor(text2), op)
			}
		case "select":
			options := []choiceOption{}
			for _, s := range row.Options {
				options = append(options, choiceOption{s, s})
			}
			value := fmt.Sprint(row.Value)
			g.choiceButton(layer, "settingsChoice"+row.Title, value, value, options, l.control, func(v string) {
				if !g.options.Preview && !g.options.Check && row.Title == "日志保留天数" {
					days, err := strconv.Atoi(strings.TrimSuffix(v, " 天"))
					if err == nil {
						s := g.view.State.Settings.Copy()
						s.LogRetentionDays = days
						g.controller.SaveBehaviorSettings(s)
					}
					return
				}
				if g.uiChoices == nil {
					g.uiChoices = map[string]string{}
				}
				g.uiChoices[row.Title] = v
				g.dirty = true
			})
		default:
			if isOperationKey(row.Key) {
				button := l.control
				button.x += button.w - 108
				button.w = 108
				g.drawOperationButton(layer, row.Key, row.Btn, button)
				if row.Key == "up-xray" {
					g.addHit("kernelDetails", l.copy, func() { g.openModal("kernel", "") })
				}
				if l.resultOpacity > 0 {
					state := g.operation(row.Key)
					state.bounds = rect{l.control.x, l.control.y, l.control.w, 27 + float64(len(l.result))*14.5 + 5}
					ink, dot := operationResultColors(state.phase)
					ink, dot = alpha(ink, l.resultOpacity), alpha(dot, l.resultOpacity)
					offset := 0.0
					if state.phase != "error" {
						offset = -3 * (1 - l.resultOpacity)
					}
					textW := 0.0
					for _, line := range l.result {
						textW = max(textW, g.width(line, 12))
					}
					g.circle(layer, l.control.x+l.control.w-textW-7.5, l.control.y+38.5+offset, 2.5, dot)
					for j, line := range l.result {
						g.label(layer, line, l.control.x+l.control.w-g.width(line, 12), l.control.y+32+float64(j)*14.5+offset, 12, ink)
					}
				}
			} else {
				g.button(layer, fmt.Sprintf("settingsAction%d-%d", g.settingsCategory, i), row.Btn, l.control, func() { g.settingAction(row) }, false)
			}
		}
	}
	total := y + g.scroll[4] - content.y + 6
	g.totalHeight = r.h + max(0, total-content.h)
	g.scrollbar(dst, content.inset(10), total, g.scroll[4])
	if g.options.GeometryCheck && g.check != nil {
		g.check.recordGeometry(".set-cats", nav)
		g.check.recordGeometry(".set-items-host", content)
		g.check.recordGeometry(".set-cat-btn", geometryCategories...)
		g.check.recordGeometry(".set-item-row", geometryRows...)
		g.check.recordGeometry(".set-item-row > .setting-copy", geometryCopy...)
		g.check.recordGeometry(".set-item-row > .water-switch, .set-item-row > .ver-chip, .set-item-row > .btn, .set-item-row > .operation-control", geometryControls...)
	}
}
