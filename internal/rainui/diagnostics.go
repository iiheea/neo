package rainui

import "github.com/hajimehoshi/ebiten/v2"

// liquid-native.js renderDiagnostics and .diagnostic-row. These presentation
// values are populated only by the service or explicitly isolated UI checks.
type diagnosticRow struct {
	name, route, detail, label, response, status string
	ms                                           int64
}
type diagnosticLayout struct {
	box, left, right              rect
	name, detail, label, response []string
}

func (g *Game) diagnosticLayout(row diagnosticRow, r rect) diagnosticLayout {
	inner := r.w - 22
	rw := max(108, (inner-12)*.38/1.38)
	lw := inner - rw - 12
	l := diagnosticLayout{box: r, left: rect{r.x + 11, r.y + 9, lw, 0}, right: rect{r.x + r.w - 11 - rw, r.y + 9, rw, 0}}
	if r.w <= 300 {
		lw, rw = inner, inner
		l.left.w, l.right.w = inner, inner
	}
	l.name = g.wrapWeighted(row.name, 13, lw, 600, false)
	l.detail = g.wrap(row.route+" · "+row.detail, 13, lw)
	l.label = g.wrap(row.label, 13, rw)
	l.response = g.wrap(row.response, 13, rw)
	lh := float64(len(l.name))*15 + 5 + float64(len(l.detail))*18.140625
	rh := float64(len(l.label))*18.390625 + 5 + float64(len(l.response))*17.59375
	l.box.h = max(lh, rh) + 18
	if r.w <= 300 {
		l.right.x = l.left.x
		l.right.y = l.left.y + lh + 12
		l.box.h = lh + 12 + rh + 18
	}
	return l
}
func (g *Game) drawDiagnosticRows(dst *ebiten.Image, area rect, y float64) float64 {
	var painted []rect
	if g.options.ConnectivityCheck && g.check != nil {
		delete(g.check.geometryRects, "#diagnostic-last-row")
	}
	for index, row := range g.diagnosticRows {
		l := g.diagnosticLayout(row, rect{area.x, y, area.w - 10, 0})
		y += l.box.h + 8
		if !l.box.intersects(area) {
			continue
		}
		if g.options.ConnectivityCheck && g.check != nil {
			painted = append(painted, l.box)
			if index == len(g.diagnosticRows)-1 {
				g.check.recordGeometry("#diagnostic-last-row", l.box)
			}
		}
		g.subSurface(dst, l.box, 12, 0, .08)
		cy := l.left.y
		for _, line := range l.name {
			g.weightedLabel(dst, line, l.left.x, cy, 13, 600, fg, false)
			cy += 15
		}
		cy += 5
		for _, line := range l.detail {
			g.label(dst, line, l.left.x, cy, 13, text3)
			cy += 18.140625
		}
		cy = l.right.y
		for _, line := range l.label {
			x := l.right.x + l.right.w - g.width(line, 13)
			if area.w-10 <= 300 {
				x = l.right.x
			}
			g.label(dst, line, x, cy, 13, fg)
			cy += 18.390625
		}
		cy += 5
		for _, line := range l.response {
			x := l.right.x + l.right.w - g.width(line, 13)
			if area.w-10 <= 300 {
				x = l.right.x
			}
			g.label(dst, line, x, cy, 13, text3)
			cy += 17.59375
		}
	}
	if g.options.ConnectivityCheck && g.check != nil {
		g.check.recordGeometry(".diagnostic-visible-row", painted...)
	}
	return y
}

func (g *Game) diagnosticRowsHeight(width float64) float64 {
	total := 0.0
	for _, row := range g.diagnosticRows {
		total += g.diagnosticLayout(row, rect{w: width - 10}).box.h + 8
	}
	return total
}
