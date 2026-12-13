package rainui

// Source: #dash-service-grid / .service-chip, sharing the drawer's evidence.
// Chips wrap inside a bounded, scrollable viewport; they never grow the page.
import (
	"fmt"
	"github.com/hajimehoshi/ebiten/v2"
	"image/color"
)

type serviceChipLayout struct {
	box            rect
	name           []string
	value          string
	values         []string
	nameY          float64
	valueX, valueY float64
	ink            color.NRGBA
}

type serviceRowKey struct {
	name, label, status string
	ms                  int64
}

type serviceSummaryCache struct {
	valid     bool
	connected bool
	area      rect
	scale     float64
	fonts     *fonts
	rows      []serviceRowKey
	layouts   []serviceChipLayout
	height    float64
	builds    uint64
}

func summaryRowKey(row diagnosticRow) serviceRowKey {
	return serviceRowKey{row.name, row.label, row.status, row.ms}
}

func (g *Game) serviceSummaryLayout(area rect) ([]serviceChipLayout, float64) {
	connected := g.diagnosticSession() != (diagnosticSessionKey{})
	c := &g.serviceLayout
	unchanged := c.valid && c.connected == connected && c.area == area && c.scale == g.scale && c.fonts == g.fonts && len(c.rows) == len(g.diagnosticRows)
	if unchanged {
		for i, row := range g.diagnosticRows {
			if c.rows[i] != summaryRowKey(row) {
				unchanged = false
				break
			}
		}
	}
	if unchanged {
		return c.layouts, c.height
	}
	c.layouts, c.height = g.buildServiceSummaryLayout(area)
	if cap(c.rows) < len(g.diagnosticRows) {
		c.rows = make([]serviceRowKey, len(g.diagnosticRows))
	} else {
		c.rows = c.rows[:len(g.diagnosticRows)]
	}
	for i, row := range g.diagnosticRows {
		c.rows[i] = summaryRowKey(row)
	}
	c.valid, c.area, c.scale, c.fonts = true, area, g.scale, g.fonts
	c.connected = connected
	c.builds++
	return c.layouts, c.height
}

func (g *Game) buildServiceSummaryLayout(area rect) ([]serviceChipLayout, float64) {
	rows := g.diagnosticRows
	if len(rows) == 0 {
		rows = g.initialDiagnosticRows()
	}
	width := (area.w - 7) / 2
	y := area.y
	layouts := make([]serviceChipLayout, 0, len(rows))
	for index := 0; index < len(rows); index += 2 {
		height := 0.0
		for col := 0; col < 2 && index+col < len(rows); col++ {
			row := rows[index+col]
			value, ink := row.label, text3
			if row.status == "ok" {
				value, ink = fmt.Sprintf("%d ms", row.ms), green
			} else if row.status == "fail" || row.status == "incomplete" {
				ink = red
			} else if row.status == "restricted" {
				ink = yellow
			} else if row.status == "testing" {
				ink = accent
			}
			if value == "" {
				value = "未检测"
			}
			box := rect{area.x + float64(col)*(width+7), y, width, 34}
			inner := max(1, width-18)
			vw := g.weightedWidth(value, 12.5, 650, false)
			nameWidth := max(1, inner-12)
			names := g.wrapWeighted(row.name, 13, max(1, nameWidth-vw-6), 600, false)
			l := serviceChipLayout{box: box, name: names, value: value, values: []string{value}, nameY: y + 8, valueX: box.x + width - 9 - vw, valueY: y + 8, ink: ink}
			if len(names) > 1 || vw+6 > nameWidth {
				l.name = g.wrapWeighted(row.name, 13, nameWidth, 600, false)
				l.nameY = y + 7
				l.values = g.wrapWeighted(value, 12.5, inner, 650, false)
				l.valueX, l.valueY = box.x+9, y+7+float64(len(l.name))*18+4
				l.box.h = l.valueY - y + float64(len(l.values))*18 + 7
			}
			height = max(height, l.box.h)
			layouts = append(layouts, l)
		}
		for i := len(layouts) - 1; i >= 0 && layouts[i].box.y == y; i-- {
			// Source align-items:center also applies when its neighbour wraps.
			shift := (height - layouts[i].box.h) / 2
			layouts[i].nameY += shift
			layouts[i].valueY += shift
			layouts[i].box.h = height
		}
		y += height + 7
	}
	return layouts, max(0, y-area.y-7)
}

const serviceScrollGutter = 10.0

func serviceSummaryViewport(box rect) rect {
	return rect{box.x + 15, box.y + 47, max(0, box.w-30), max(0, box.h-62)}
}

func (g *Game) scrollServiceSummary(wheel float64) bool {
	old := g.serviceScroll
	limit := max(0, g.serviceHeight-g.serviceViewport.h)
	next := clamp(old-wheel*38, 0, limit)
	// This compact card shows whole rows. Snap wheel destinations to a row
	// boundary so a name/result pair never settles half outside the card.
	if next > old && next < limit {
		for i := 0; i < len(g.serviceLayout.layouts); i += 2 {
			if y := g.serviceLayout.layouts[i].box.y; y >= next {
				next = min(y, limit)
				break
			}
		}
	} else if next < old && next > 0 {
		for i := len(g.serviceLayout.layouts) - 1; i >= 0; i-- {
			if i%2 != 0 {
				continue
			}
			if y := g.serviceLayout.layouts[i].box.y; y <= next {
				next = y
				break
			}
		}
	}
	g.serviceScroll = next
	return g.serviceScroll != old
}

// Fit complete two-column rows in the original body height. Keep the visible
// group vertically centred instead of exposing clipped text at either edge.
func serviceSummaryVisibleRange(layouts []serviceChipLayout, height, offset float64) (first, end int, dy float64) {
	if len(layouts) == 0 {
		return
	}
	for first+2 < len(layouts) && layouts[first].box.y < offset-.01 {
		first += 2
	}
	end = first
	used := 0.0
	for end < len(layouts) {
		bottom := layouts[end].box.y + layouts[end].box.h - layouts[first].box.y
		if bottom > height+.01 {
			break
		}
		used = bottom
		end = min(end+2, len(layouts))
	}
	return first, end, (height-used)/2 - layouts[first].box.y
}

func (g *Game) drawServiceSummary(dst *ebiten.Image, box rect) {
	view := serviceSummaryViewport(box)
	g.serviceViewport = view
	if view.w <= serviceScrollGutter || view.h <= 0 {
		return
	}
	// Keep the cache in local coordinates. Page movement and list scrolling
	// translate the result without formatting or measuring all twelve rows.
	layouts, height := g.serviceSummaryLayout(rect{w: view.w - serviceScrollGutter})
	g.serviceHeight = height
	g.serviceScroll = clamp(g.serviceScroll, 0, max(0, height-view.h))
	dst = g.clip(dst, view)
	first, end, dy := serviceSummaryVisibleRange(layouts, view.h, g.serviceScroll)
	var boxes []rect
	for _, l := range layouts[first:end] {
		l.box.x += view.x
		l.box.y += view.y + dy
		l.valueX += view.x
		l.valueY += view.y + dy
		l.nameY += view.y + dy
		g.subSurface(dst, l.box, 12, 0, .09)
		g.circle(dst, l.box.x+12, l.nameY+8.5, 3, l.ink)
		for i, line := range l.name {
			g.weightedBaselineLabel(dst, line, l.box.x+21, l.nameY+13+float64(i)*18, 13, 600, fg)
		}
		for i, line := range l.values {
			g.weightedBaselineLabel(dst, line, l.valueX, l.valueY+13+float64(i)*18, 12.5, 650, l.ink)
		}
		if g.options.GeometryCheck && g.check != nil {
			boxes = append(boxes, l.box)
		}
	}
	g.scrollbar(dst, view, height, g.serviceScroll)
	if g.options.GeometryCheck && g.check != nil {
		g.check.recordGeometry(".service-chip", boxes...)
		g.check.recordGeometry("#dash-service-viewport", view)
		if thumb, ok := scrollThumb(view, height, g.serviceScroll); ok {
			g.check.recordGeometry("#dash-service-scrollbar", thumb)
		}
	}
}
