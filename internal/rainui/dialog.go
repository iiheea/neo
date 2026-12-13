package rainui

// Source: index.html #glass-modal, liquid-glass.css .glass-modal and
// liquid-native.css #modal-body/#modal-actions. Height follows its contents.
import "github.com/hajimehoshi/ebiten/v2"

type dialogAction struct {
	id, title string
	primary   bool
	fn        func()
}
type dialogLayout struct {
	box, body, footer rect
	actions           []rect
}

// Measure and clamp before painting or caching the dialog. A wheel event at
// an endpoint must neither move its contents nor invalidate a settled frame.
func (g *Game) setPopupViewport(area rect, total float64) {
	g.popupViewport, g.popupHeight = area, max(0, total)
	g.popupScroll = clamp(g.popupScroll, 0, max(0, total-area.h))
}

func (g *Game) scrollPopup(wheel float64) bool {
	next := clamp(g.popupScroll-wheel*38, 0, max(0, g.popupHeight-g.popupViewport.h))
	if next == g.popupScroll {
		return false
	}
	g.popupScroll = next
	return true
}

func dialogGeometry(width, height, wantedWidth, bodyHeight float64, actionWidths []float64, backup bool) dialogLayout {
	return dialogGeometryHeader(width, height, wantedWidth, bodyHeight, actionWidths, backup, 0)
}
func dialogGeometryHeader(width, height, wantedWidth, bodyHeight float64, actionWidths []float64, backup bool, headerExtra float64) dialogLayout {
	w := min(wantedWidth, width-32)
	inner := w - 44
	rows, used := 0, 0.0
	for _, aw := range actionWidths {
		if rows == 0 || (used > 0 && used+8+aw > inner) {
			rows++
			used = 0
		}
		if used > 0 {
			used += 8
		}
		used += min(aw, inner)
	}
	footerH := max(0, float64(rows)*40-8)
	limit := height - 64
	if backup {
		limit = height - 48
	}
	bh := min(bodyHeight, height*.56, max(0, limit-95-footerH-headerExtra))
	h := 95 + bh + footerH + headerExtra
	r := rect{(width - w) / 2, (height - h) / 2, w, h}
	l := dialogLayout{box: r, body: rect{r.x + 22, r.y + 61 + headerExtra, inner, bh}, footer: rect{r.x + 22, r.y + 75 + bh + headerExtra, inner, footerH}}
	l.actions = make([]rect, len(actionWidths))
	// Flex-wrap preserves source order and right-aligns each row.
	for start, y := 0, l.footer.y; start < len(actionWidths); y += 40 {
		end, total := start, 0.0
		for end < len(actionWidths) {
			aw := min(actionWidths[end], inner)
			if end > start && total+8+aw > inner {
				break
			}
			if end > start {
				total += 8
			}
			total += aw
			end++
		}
		x := l.footer.x + inner - total
		for i := start; i < end; i++ {
			aw := min(actionWidths[i], inner)
			l.actions[i] = rect{x, y, aw, 32}
			x += aw + 8
		}
		start = end
	}
	return l
}
func (g *Game) dialog(dst *ebiten.Image, title string, width, bodyHeight float64, actions []dialogAction, backup bool) dialogLayout {
	widths := make([]float64, len(actions))
	for i, a := range actions {
		widths[i] = g.strongWidth(a.title, 12) + 28
	}
	titles := g.wrapWeighted(title, 16, min(width, g.w-32)-100, 700, false)
	extra := max(0, float64(len(titles))*21-27)
	l := dialogGeometryHeader(g.w, g.h, width, bodyHeight, widths, backup, extra)
	g.modalGlass(dst, l.box, 24)
	g.addHit("modalDismiss", rect{0, 0, g.w, g.h}, g.closeModal)
	g.addHit("modalSurface", l.box, nil)
	for i, line := range titles {
		g.weightedLabel(dst, line, l.box.x+22, l.box.y+23+float64(i)*21, 16, 700, fg, false)
	}
	g.button(dst, "modalClose", "关闭", rect{l.box.x + l.box.w - 66, l.box.y + 20, 44, 27}, g.closeModal, false)
	for i, a := range actions {
		b := l.actions[i]
		if a.id == "modalApply" && g.view.Busy && g.view.BusyID == "import" {
			g.buttonSurface(dst, b, 0, false)
			g.centerWeight(dst, a.title, b, buttonFontSize(b), 600, alpha(fg, .48))
			continue
		}
		g.button(dst, a.id, a.title, b, a.fn, a.primary)
	}
	return l
}

func (g *Game) modalError() string {
	if g.modalUIError != "" {
		return errorSummary(g.modalUIError)
	}
	return errorSummary(g.view.ModalError)
}
func (g *Game) dialogBodyHeight(base, width float64) float64 {
	if message := g.modalError(); message != "" {
		base += 12 + float64(len(g.wrap(message, 11, width-10)))*16
	}
	return base
}
func (g *Game) dialogError(dst *ebiten.Image, area rect, y float64) float64 {
	if message := g.modalError(); message != "" {
		y += 12
		for _, line := range g.wrap(message, 11, area.w-10) {
			g.label(dst, line, area.x, y, 11, red)
			y += 16
		}
	}
	return y
}
