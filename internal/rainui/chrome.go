package rainui

import (
	"fmt"
	"github.com/hajimehoshi/ebiten/v2"
	"image/color"
	"rain/internal/kernel"
	"rain/internal/platform"
)

var pageNames = []string{"概览", "节点", "订阅", "日志", "设置"}

func (g *Game) drawChrome(dst *ebiten.Image) {
	// Native host has no extra inset frame or rim around the HTML app shell.
	// liquid-glass.css gives both the app shell and wallpaper stage an opaque
	// black canvas, including when there is no wallpaper. Transparent cards sit
	// on that canvas; they must not punch holes through the desktop window.
	dst.Fill(color.Black)
	if g.backdrop != nil {
		dst.DrawImage(g.backdrop, nil)
	}
	sideW := mix(204, 68, g.rail.value)
	side := rect{10, 10, sideW, g.h - 20}
	g.glass(dst, side, 16)
	g.iconButton(dst, "rail", "rail", rect{side.x + 20, 20, 26, 36}, func() { g.rail.toggle(); g.appearance.Collapsed = g.rail.target == 1; g.saveAppearance() })
	navY := 64.0
	rowH := 44.0
	selected := rect{side.x + 10, navY + g.navAt*rowH, side.w - 20, 40}
	sx, sy := sliderScale(g.navElapsed, true)
	g.lens(dst, scaleRect(selected, sx, sy), 11, false)
	g.panel(dst, rect{selected.x + 4, selected.y + 12.5, 3, 15}, 1.5, accent, 0)
	for i, title := range pageNames {
		r := rect{side.x + 10, navY + float64(i)*rowH, side.w - 20, 40}
		c := text2
		if i == g.page {
			c = fg
		}
		if g.hovered == fmt.Sprintf("nav%d", i) && i != g.page {
			g.panel(dst, r, 11, white(.055), 0)
		}
		iconColor := c
		if i == g.page {
			iconColor = accent
		}
		g.icon(dst, []string{"nav-overview", "nav-nodes", "nav-subscription", "nav-connections", "nav-settings"}[i], r.x+15, r.y+11, 18, iconColor)
		if g.rail.value < .7 {
			weight := 560
			if i == g.page {
				weight = 650
			}
			g.weightedLabel(dst, title, r.x+44, r.y+11.5, 14, weight, alpha(c, 1-g.rail.value), false)
			count := g.navigationBadge(i)
			if count != "" {
				w := g.strongWidth(count, 12.5) + 14
				badge := rect{r.x + r.w - 10 - w, r.y + 11, w, 18}
				g.panel(dst, badge, 9, white(.09*(1-g.rail.value)), 0)
				g.center(dst, count, badge, 12.5, alpha(text2, 1-g.rail.value))
			}
		}
		g.addHit(fmt.Sprintf("nav%d", i), r, func() { g.setPage(i) })
	}
	pill := rect{side.x + 10, g.h - 55, side.w - 20, 35}
	g.panel(dst, pill, 11, white(.042), .09)
	g.addHit("railCore", pill, func() { g.openModal("kernel", "") })
	coreLabel, coreDot := sidebarCoreStatus(g.view.Status.Phase)
	if g.rail.value < .6 {
		g.circle(dst, pill.x+25, pill.y+17.5, 4, coreDot)
		g.label(dst, coreLabel, pill.x+38, pill.y+9, 13, text2)
	} else {
		g.circle(dst, pill.x+pill.w/2, pill.y+17, 3, coreDot)
	}
	mainX := side.x + side.w + 11
	mainW := g.w - mainX - 10
	title := pageNames[g.page]
	if g.page == 2 {
		title = "订阅与用量"
	}
	chrome := g.layoutChrome(mainX, title)
	g.recordChromeGeometry(chrome)
	g.paintChromeText(dst, title, chrome.title.x, chrome.titleBaseline, 17, 700, -.02*17, fg)
	tools := chrome.tools
	g.lens(dst, tools, 18, false)
	g.drawWallpaperButton(dst, chrome)
	g.panel(dst, chrome.separator, 0, color.NRGBA{255, 255, 255, 36}, 0)
	g.windowButton(dst, "minimize", "window-min", chrome.buttons[0], 11, func() { ebiten.MinimizeWindow() })
	g.windowButton(dst, "maximize", "window-max", chrome.buttons[1], 10, func() {
		if ebiten.IsWindowMaximized() {
			ebiten.RestoreWindow()
		} else {
			ebiten.MaximizeWindow()
		}
		g.dirty = true
	})
	g.windowButton(dst, "close", "window-close", chrome.buttons[2], 10, g.requestWindowClose)
	// Native drag region excludes all header buttons and the navigation rail.
	g.addHit("drag", rect{mainX + 100, 10, max(0, tools.x-mainX-105), 38}, nil)
	g.content = rect{mainX, 58, mainW, g.h - 68}
}

func (g *Game) navigationBadge(page int) string {
	switch page {
	case 1:
		return fmt.Sprint(g.view.EnabledNodeCount)
	case 2:
		return fmt.Sprint(len(g.view.State.Subscriptions))
	default:
		return ""
	}
}

func sidebarCoreStatus(phase kernel.Phase) (string, color.NRGBA) {
	switch phase {
	case kernel.Starting:
		return "Xray 启动中", yellow
	case kernel.Running:
		return "Xray 版本未读取", green
	case kernel.Stopping:
		return "Xray 停止中", text3
	default:
		return "Xray 未运行", text3
	}
}

func (g *Game) windowButton(dst *ebiten.Image, id, name string, r rect, size float64, fn func()) {
	m := g.chromeControl(chromeControlIndex(id))
	if m.background.value.A > 0 {
		g.panel(dst, r, r.h/2, m.background.value, 0)
	}
	g.icon(dst, name, r.x+(r.w-size)/2, r.y+(r.h-size)/2, size, m.foreground.value)
	g.addHit(id, r, fn)
}
func (g *Game) button(dst *ebiten.Image, id, title string, r rect, action func(), primary bool) {
	g.drawButton(dst, id, title, r, action, primary, false)
}

func (g *Game) nodeToolbarButton(dst *ebiten.Image, id, title string, r rect, action func(), primary bool) {
	g.drawButton(dst, id, title, r, action, primary, true)
}

func (g *Game) drawButton(dst *ebiten.Image, id, title string, r rect, action func(), primary, followTheme bool) {
	m := g.control(id)
	press := 1 - .03*m.press
	r = rect{r.x + r.w*(1-press)/2, r.y + r.h*(1-press)/2, r.w * press, r.h * press}
	if followTheme {
		g.nodeToolbarButtonSurface(dst, r, m.hover, primary)
	} else {
		g.buttonSurface(dst, r, m.hover, primary)
	}
	if primary {
		// The saturated button provides its own contrast. A wallpaper text
		// shadow behind this small label creates a displaced dark patch.
		previousShadow := g.textShadowMode
		g.textShadowMode = textShadowNone
		g.centerWeight(dst, title, r, buttonFontSize(r), 600, color.NRGBA{255, 255, 255, 255})
		g.textShadowMode = previousShadow
	} else {
		g.centerWeight(dst, title, r, buttonFontSize(r), 600, fg)
	}
	g.addHit(id, r, action)
}
func buttonFontSize(r rect) float64 {
	if r.h <= 28 {
		return 13
	}
	return 14
}
func (g *Game) iconButton(dst *ebiten.Image, id, name string, r rect, action func()) {
	m := g.control(id)
	c := text2
	if m.hover > 0 {
		g.panel(dst, r, min(12, r.h/2), white(.12*m.hover), 0)
		c = fg
	}
	if m.press > 0 {
		r = r.inset(m.press)
	}
	g.icon(dst, name, r.x+(r.w-16)/2, r.y+(r.h-16)/2, 16, c)
	g.addHit(id, r, action)
}
func (g *Game) miniButton(dst *ebiten.Image, id, name string, r rect, action func()) {
	m := g.control(id)
	g.panel(dst, r, 8, white(mix(.065, .15, m.hover)), 0)
	g.icon(dst, name, r.x+(r.w-12)/2, r.y+(r.h-12)/2, 12, text3)
	g.addHit(id, r, action)
}
func (g *Game) control(id string) *controlMotion {
	m := g.controls[id]
	if m == nil {
		if len(g.controls) > 512 {
			clear(g.controls)
		}
		m = &controlMotion{}
		g.controls[id] = m
	}
	return m
}
func (g *Game) heading(dst *ebiten.Image, title string, r rect) {
	g.label(dst, title, r.x, r.y, 22, fg)
}
func (g *Game) empty(dst *ebiten.Image, title, description string, r rect, action string, fn func()) {
	g.glass(dst, r, 16)
	g.center(dst, title, rect{r.x + 20, r.y + r.h/2 - 48, r.w - 40, 35}, 18, text2)
	g.center(dst, description, rect{r.x + 20, r.y + r.h/2 - 13, r.w - 40, 32}, 14, text3)
	if action != "" {
		g.button(dst, "emptyAction", action, rect{r.x + r.w/2 - 64, r.y + r.h/2 + 38, 128, 36}, fn, true)
	}
}
func wallpaperGeometry(width float64) rect { return rect{width - 292, 58, 274, 164} }
func (g *Game) wallpaperSlider(index int) rect {
	r := wallpaperGeometry(g.w)
	// Leave room for the complete label and the thumb at zero, and reserve
	// the full 100% width at the other endpoint. All units are logical pixels.
	start := r.x + 14 + 72
	end := r.x + r.w - 14 - 40 - 12
	return rect{start, r.y + 41 + float64(index)*26 + 8, end - start, 4}
}
func (g *Game) setWallpaperSlider(index int) {
	track := g.wallpaperSlider(index)
	scale := mix(.96, 1, g.wallpaperAnim.value)
	anchorX := wallpaperGeometry(g.w).x + wallpaperGeometry(g.w).w
	mouseX := anchorX + (g.mouseX-anchorX)/scale
	value := clamp((mouseX-track.x)/track.w, 0, 1)
	setting := g.wallpaperValue(index)
	if setting == nil || *setting == value {
		return
	}
	*setting = value
	if index == 0 {
		g.backgroundDirty = true
	}
	g.dirty = true
}

func (g *Game) drawWallpaperPopover(dst *ebiten.Image) {
	r := wallpaperGeometry(g.w)
	// This top layer owns mouse and keyboard input while open.
	g.hits = g.hits[:0]
	g.addHit("wallpaperDismiss", rect{0, 0, g.w, g.h}, func() { g.wallpaperOpen = false; g.dirty = true })
	g.addHit("wallpaperSurface", r, nil)
	g.popoverGlass(dst, r, 16)
	g.weightedLabel(dst, "背景与壁纸", r.x+14, r.y+14, 14, 700, fg, false)
	for i, row := range []struct {
		title string
		value float64
	}{{"背景暗度", g.appearance.Dim}, {"卡片遮光", g.appearance.Shade}, {"卡片模糊", g.appearance.CardBlur}} {
		y := r.y + 41 + float64(i)*26
		g.label(dst, row.title, r.x+14, y+3, 13, text2)
		value := fmt.Sprintf("%.0f%%", row.value*100)
		g.weightedLabel(dst, value, r.x+r.w-14-g.weightedWidth(value, 13, 400, true), y+3, 13, 400, text2, true)
		track := g.wallpaperSlider(i)
		g.panel(dst, track, 2, white(.24), 0)
		g.panel(dst, rect{track.x, track.y, track.w * row.value, 4}, 2, white(.85), 0)
		g.circle(dst, track.x+track.w*row.value, track.y+2, 6, fg)
		g.addHit(fmt.Sprintf("slider%d", i), rect{track.x - 6, y, track.w + 12, 20}, func() { g.setWallpaperSlider(i); g.saveAppearance() })
	}
	g.button(dst, "wallpaperImport", "导入本地图片...", rect{r.x + 14, r.y + 123, 172, 27}, func() {
		p, e := platform.ChooseImage(0)
		if e != nil {
			g.controller.Notice(e.Error(), true)
			return
		}
		if p == "" {
			return
		}
		a, img, e := importWallpaper(g.dir, p, g.appearance)
		if e != nil {
			g.controller.Notice(e.Error(), true)
			return
		}
		g.appearance = a
		g.reloadImage(img)
	}, true)
	remove := rect{r.x + 194, r.y + 123, 66, 27}
	if g.appearance.Wallpaper != "" {
		g.button(dst, "wallpaperRemove", "移除壁纸", remove, g.removeWallpaper, false)
	} else {
		g.buttonSurface(dst, remove, 0, false)
		g.centerWeight(dst, "移除壁纸", remove, 13, 600, alpha(fg, .48))
	}
}
func (g *Game) drawNotice(dst *ebiten.Image) {
	w := min(g.content.w-32, 560.0)
	message := g.view.Notice
	if g.view.NoticeError {
		message = errorSummary(message)
	}
	lines := g.wrap(message, 14, w-36)
	h := float64(len(lines))*20 + 26
	r := rect{g.content.x + (g.content.w-w)/2, g.h - h - 25, w, h}
	g.glass(dst, r, 15)
	c := text2
	if g.view.NoticeError {
		c = red
	}
	g.paragraph(dst, message, r.inset(16), 14, c)
}
