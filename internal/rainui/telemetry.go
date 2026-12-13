package rainui

import (
	"fmt"
	"image/color"
	"math"
	"rain/internal/client"
	"rain/internal/kernel"
	"slices"
	"strings"
	"time"

	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/vector"
)

// Core telemetry has its own versions, so an upload tick doesn't invalidate a
// settings/nodes page, and a byte delta doesn't rebuild an unchanged log list.
func viewChangedOnPage(a, b client.View, page int) bool {
	if a.PresentationRevision != b.PresentationRevision || a.Status != b.Status || a.Exit != b.Exit {
		return true
	}
	if (page == 0 || b.Modal == "kernel") && presentMemory(a.Memory) != presentMemory(b.Memory) {
		return true
	}
	switch page {
	case 0:
		return a.Telemetry.Traffic.Version != b.Telemetry.Traffic.Version || a.LogVersion != b.LogVersion
	case 2:
		return a.Telemetry.UsageVersion != b.Telemetry.UsageVersion
	case 3:
		return a.LogVersion != b.LogVersion
	}
	return false
}
func splitBytes(v float64) (string, string) {
	units := []string{"B", "KB", "MB", "GB", "TB"}
	i := 0
	for v >= 1024 && i < len(units)-1 {
		v /= 1024
		i++
	}
	if i == 0 {
		return fmt.Sprintf("%.0f", v), units[i]
	}
	return fmt.Sprintf("%.1f", v), units[i]
}
func bytesText(v uint64) string { n, u := splitBytes(float64(v)); return n + " " + u }

type trafficPlot struct {
	image           *ebiten.Image
	key             trafficPlotKey
	points, scratch []sparkPoint
}

type trafficPlotKey struct {
	w, h, scale float64
	tint        color.NRGBA
	known       bool
}
type sparkPoint struct {
	x, y, slope float64
	gap         bool
}

// One pair of untinted masks is shared by both directions. The caller owns
// the surfaces; only identical device-space geometry may reuse their pixels.
type trafficMaskCache struct {
	points              []sparkPoint
	scale               float64
	line, area, segment vector.Path
}

func (m *trafficMaskCache) matches(pts []sparkPoint, scale float64) bool {
	return len(pts) >= 2 && m.scale == scale && slices.Equal(m.points, pts)
}

// Path.Reset keeps each subpath's largest backing array. A long segment
// migrating between slots must not leave a full history in each slot.
func sameTrafficBreaks(a, b []sparkPoint) bool {
	for i := 1; i < max(len(a), len(b)); i++ {
		if (i < len(a) && a[i].gap) != (i < len(b) && b[i].gap) {
			return false
		}
	}
	return true
}

func (m *trafficMaskCache) paths(pts []sparkPoint, h float32) {
	if sameTrafficBreaks(m.points, pts) {
		m.line.Reset()
		m.area.Reset()
	} else {
		m.line, m.area = vector.Path{}, vector.Path{}
	}
	// The per-direction buffers are exchanged and overwritten on the next sample.
	m.points = append(m.points[:0], pts...)
	for start := 0; start < len(pts); {
		end := start + 1
		for end < len(pts) && !pts[end].gap {
			end++
		}
		// The common uninterrupted line needs no intermediate copy.
		path := &m.line
		if start != 0 || end != len(pts) {
			m.segment.Reset()
			path = &m.segment
		}
		path.MoveTo(float32(pts[start].x), float32(pts[start].y))
		for i := start + 1; i < end; i++ {
			a, b := pts[i-1], pts[i]
			third := (b.x - a.x) / 3
			lo, hi := min(a.y, b.y), max(a.y, b.y)
			c1, c2 := clamp(a.y+a.slope*third, lo, hi), clamp(b.y-b.slope*third, lo, hi)
			path.CubicTo(float32(a.x+third), float32(c1), float32(b.x-third), float32(c2), float32(b.x), float32(b.y))
		}
		if path != &m.line && end-start > 1 {
			m.line.AddPath(path, nil)
		}
		m.area.AddPath(path, nil)
		m.area.LineTo(float32(pts[end-1].x), h)
		m.area.LineTo(float32(pts[start].x), h)
		m.area.Close()
		start = end
	}
}

func (m *trafficMaskCache) paint(fill, line *ebiten.Image, pts []sparkPoint, scale float64) {
	m.paths(pts, float32(fill.Bounds().Dy()))
	vector.FillPath(fill, &m.area, nil, &vector.DrawPathOptions{AntiAlias: true})
	vector.StrokePath(line, &m.line, &vector.StrokeOptions{Width: float32(2 * scale), LineCap: vector.LineCapRound, LineJoin: vector.LineJoinRound}, &vector.DrawPathOptions{AntiAlias: true})
	m.scale = scale
}

const trafficPaintMargin = 4.0 // round endpoint + stroke antialiasing

func trafficPlotRect(box rect, extra float64) rect {
	top := max(box.y+box.h-62, box.y+84+extra)
	return rect{box.x + 16, top, max(0, box.w-32), max(0, box.y+box.h-12-top)}
}

// The formal source's monotone cubic interpolation, including no overshoot and
// a discontinuity after a new baseline.
func sparkPoints(points []kernel.TrafficPoint, index int, w, h float64) []sparkPoint {
	return buildSparkPoints(nil, points, index, w, h)
}

func buildSparkPoints(out []sparkPoint, points []kernel.TrafficPoint, index int, w, h float64) []sparkPoint {
	if len(points) == 0 {
		return nil
	}
	maxValue := 1.0
	for _, p := range points {
		v := p.Up
		if index == 1 {
			v = p.Down
		}
		maxValue = max(maxValue, v)
	}
	maxValue *= 1.22
	right := points[len(points)-1].At
	out = slices.Grow(out[:0], len(points))[:len(points)]
	for i, p := range points {
		v := p.Up
		if index == 1 {
			v = p.Down
		}
		out[i] = sparkPoint{x: w - 6 - right.Sub(p.At).Seconds()*(w-6)/60, y: h - min(6, h/2) - v/maxValue*max(0, h-14), gap: p.Gap}
	}
	for i := 1; i < len(out)-1; i++ {
		a, p, b := out[i-1], &out[i], out[i+1]
		d1, d2 := p.x-a.x, b.x-p.x
		if d1 <= 0 || d2 <= 0 || p.gap || b.gap {
			continue
		}
		m1, m2 := (p.y-a.y)/d1, (b.y-p.y)/d2
		if m1*m2 > 0 {
			w1, w2 := 2*d2+d1, d2+2*d1
			p.slope = (w1 + w2) / (w1/m1 + w2/m2)
		}
	}
	return out
}

// Compare exactly what the curves consume, independent of the sample version.
// A new total or a change in the other direction still refreshes the labels.
func (p *trafficPlot) update(key trafficPlotKey, points []kernel.TrafficPoint, index int) bool {
	next := p.scratch[:0]
	if key.known && len(points) >= 2 {
		next = buildSparkPoints(next, points, index, key.w, key.h)
		for i := range next {
			next[i].x = (next[i].x + trafficPaintMargin) * key.scale
			next[i].y = (next[i].y + trafficPaintMargin) * key.scale
		}
	}
	changed := p.key != key || !slices.Equal(p.points, next)
	p.key, p.points, p.scratch = key, next, p.points[:0]
	return changed
}

func (g *Game) drawTraffic(dst *ebiten.Image, box rect, index int) {
	t := g.view.Telemetry.Traffic
	value, unit, peak, total := "—", "B/s", "峰值 —", "总计 —"
	if t.Known {
		v, p, sum := t.Up, t.PeakUp, t.Upload
		if index == 1 {
			v, p, sum = t.Down, t.PeakDown, t.Download
		}
		value, unit = splitBytes(v)
		unit += "/s"
		pn, pu := splitBytes(p)
		peak = "峰值 " + pn + " " + pu + "/s"
		total = "总计 " + bytesText(sum)
		if t.Stale {
			value = "—"
			unit = "采样暂不可用"
		} else if !t.RateKnown {
			value = "—"
			unit = "采样中"
		}
	}
	peakLines := g.wrap(peak, 11, box.w-112)
	for j, line := range peakLines {
		g.label(dst, line, box.x+box.w-16-g.width(line, 11), box.y+16+float64(j)*14, 11, text3)
	}
	extra := float64(len(peakLines)-1) * 14
	g.weightedLabel(dst, value, box.x+16, box.y+36+extra, 25, 700, fg, false)
	g.label(dst, unit, box.x+21+g.weightedWidth(value, 25, 700, false), box.y+47+extra, 12, text2)
	g.label(dst, total, box.x+16, box.y+65.25+extra, 11, text3)
	r := trafficPlotRect(box, extra)
	if r.w <= 0 || r.h <= 0 {
		return
	}
	// Layout bounds are not paint bounds: preserve the stroke, round cap and
	// sample marker around the plot. Clip at the card, not a second tight box.
	canvas := r.inset(-trafficPaintMargin)
	w, h := max(1, int(math.Ceil(canvas.w*g.scale))), max(1, int(math.Ceil(canvas.h*g.scale)))
	cache := &g.trafficPlots[index]
	c := accent
	if index == 1 {
		c = green
	}
	key := trafficPlotKey{w: r.w, h: r.h, scale: g.scale, tint: c, known: t.Known}
	rebuild := cache.update(key, t.Points, index)
	resize := cache.image == nil || cache.image.Bounds().Dx() != w || cache.image.Bounds().Dy() != h
	if resize || rebuild {
		if resize {
			if cache.image != nil {
				cache.image.Dispose()
			}
			cache.image = ebiten.NewImage(w, h)
		}
		cache.image.Clear()
		if len(cache.points) == 0 {
			for x := (4 + trafficPaintMargin) * g.scale; x < float64(w)-(4+trafficPaintMargin)*g.scale; x += 9 * g.scale {
				vector.StrokeLine(cache.image, float32(x), float32((r.h-10+trafficPaintMargin)*g.scale), float32(min(x+4*g.scale, float64(w)-(4+trafficPaintMargin)*g.scale)), float32((r.h-10+trafficPaintMargin)*g.scale), float32(1.4*g.scale), white(.16), true)
			}
		} else {
			pts := cache.points
			fill, line := g.trafficScratch(w, h, pts)
			last := pts[len(pts)-1]
			cache.image.DrawRectShader(w, h, g.trafficShader, &ebiten.DrawRectShaderOptions{Images: [4]*ebiten.Image{fill, line}, Uniforms: map[string]any{"Size": []float32{float32(w), float32(h)}, "Tint": rgba(c)}})
			vector.FillCircle(cache.image, float32(last.x), float32(last.y), float32(3*g.scale), c, true)
		}
	}
	op := &ebiten.DrawImageOptions{}
	op.GeoM.Translate(canvas.x*g.scale, canvas.y*g.scale)
	g.clip(dst, box.inset(1)).DrawImage(cache.image, op)
}

type logLayout struct {
	id     uint64
	at     time.Time
	text   string
	lines  []string
	height float64
}
type logListCache struct {
	rows        map[uint64]logLayout
	width, size float64
	scale       float64
	version     uint64
	valid       bool
	ordered     []logLayout
	total       float64
	query       string
	viewport    float64
}

func (g *Game) logRows(cache *logListCache, width, size float64, scroll *float64) ([]logLayout, float64) {
	v := g.view
	query := ""
	if g.page == 3 {
		query = g.currentLogQuery()
	}
	if cache.query != query {
		cache.query = query
		cache.valid = false
		*scroll = 0
	}
	if cache.width != width || cache.size != size || cache.scale != g.scale {
		cache.rows = nil
		cache.width, cache.size = width, size
		cache.valid = false
		cache.scale = g.scale
	}
	if cache.valid && cache.version == v.LogVersion {
		return cache.ordered, cache.total
	}
	follow := !g.logsPaused && cache.viewport > 0 && (!cache.valid || cache.total-*scroll-cache.viewport <= 24)
	anchor := readAnchor(cache.ordered, *scroll, false, func(r logLayout) (uint64, float64) { return r.id, r.height })
	if cache.rows == nil {
		cache.rows = map[uint64]logLayout{}
	}
	logs := v.Logs
	rows := make([]logLayout, 0, len(logs))
	total := 0.0
	keep := map[uint64]bool{}
	for i := range logs {
		l := logs[i]
		message := l.DisplayText()
		if query != "" && !strings.Contains(strings.ToLower(message), query) {
			continue
		}
		r, ok := cache.rows[l.ID]
		if !ok || r.text != message {
			_, textWidth := g.logMessageLayout(width)
			r = logLayout{id: l.ID, at: l.At, text: message, lines: g.wrap(message, size, textWidth)}
			r.height = max(32, float64(len(r.lines))*(size+6)+12)
		}
		r.at = l.At
		cache.rows[l.ID] = r
		rows = append(rows, r)
		keep[l.ID] = true
		total += r.height
	}
	// Production logs append at the bottom. Pause and scrolling upward keep the
	// same record in view, even when the oldest bounded records are removed.
	if g.logsPaused && !anchor.valid && len(cache.ordered) > 0 {
		anchor = rowAnchor{id: cache.ordered[0].id, valid: true}
	}
	*scroll = restoreAnchor(rows, *scroll, false, anchor, func(r logLayout) (uint64, float64) { return r.id, r.height })
	if follow {
		*scroll = max(0, total-cache.viewport)
	}
	for id := range cache.rows {
		if !keep[id] {
			delete(cache.rows, id)
		}
	}
	cache.ordered, cache.total, cache.version, cache.valid = rows, total, v.LogVersion, true
	return rows, total
}

type rowAnchor struct {
	id     uint64
	offset float64
	valid  bool
}

func readAnchor[T any](rows []T, scroll float64, reverse bool, metrics func(T) (uint64, float64)) rowAnchor {
	if scroll <= 0 {
		return rowAnchor{}
	}
	y := 0.0
	for i := range rows {
		j := i
		if reverse {
			j = len(rows) - 1 - i
		}
		id, h := metrics(rows[j])
		if y+h > scroll {
			return rowAnchor{id, scroll - y, true}
		}
		y += h
	}
	return rowAnchor{}
}
func restoreAnchor[T any](rows []T, scroll float64, reverse bool, a rowAnchor, metrics func(T) (uint64, float64)) float64 {
	if !a.valid {
		return scroll
	}
	y := 0.0
	for i := range rows {
		j := i
		if reverse {
			j = len(rows) - 1 - i
		}
		id, h := metrics(rows[j])
		if id == a.id {
			return y + min(a.offset, max(0, h-1))
		}
		y += h
	}
	return scroll
}
