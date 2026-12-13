package rainui

// Port of index.html's profiles-grid and subscription-records.js/.css.
// Values are supplied by the independent controller, never by visual fixtures
// outside an explicitly isolated preview.
import (
	"encoding/csv"
	"fmt"
	"image/color"
	"math"
	"os"
	"rain/internal/model"
	"rain/internal/platform"
	"strconv"
	"strings"
	"time"

	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/text/v2"
)

func formatGBNumber(v float64) string {
	raw := strconv.FormatFloat(math.Round(v/1073741824*10)/10, 'f', -1, 64)
	whole, decimal, hasDecimal := strings.Cut(raw, ".")
	for i := len(whole) - 3; i > 0; i -= 3 {
		whole = whole[:i] + "," + whole[i:]
	}
	if hasDecimal {
		return whole + "." + decimal
	}
	return whole
}
func formatGB(v float64) string { return formatGBNumber(v) + " GB" }

// Usage is measured in bytes. Choose labels separately so real traffic is not
// erased by rounding to a fraction of a GB before computing the bar height.
const usageChartMaximum = float64(60 * (1 << 30))

func usageChartHeight(value, _, height float64) float64 {
	if value <= 0 || math.IsNaN(value) || height <= 0 {
		return 0
	}
	return height * min(1, value/usageChartMaximum)
}

func usageUnit(value float64) (string, float64) {
	unit, divisor := "B", 1.0
	for _, next := range []string{"KB", "MB", "GB", "TB", "PB", "EB"} {
		if value < divisor*1024 {
			break
		}
		unit, divisor = next, divisor*1024
	}
	return unit, divisor
}

// Separate from subscription quota formatting: even one measured byte must
// remain nonzero in a usage summary or tooltip.
func formatUsage(value float64) string {
	unit, divisor := usageUnit(value)
	number := strconv.FormatFloat(max(0, value)/divisor, 'f', 2, 64)
	number = strings.TrimRight(strings.TrimRight(number, "0"), ".")
	return number + " " + unit
}

func (g *Game) usageChartTitle() string {
	return "近 30 日流量 · 60 GB / 天"
}

func formatCounter(v *int64) string {
	if v == nil {
		return "未提供"
	}
	return formatGB(float64(*v))
}
func subscriptionUsageText(q model.SubscriptionQuota) string {
	if used, ok := q.Used(); ok {
		value := formatGB(used)
		if q.Total != nil && *q.Total > 0 {
			value += " / " + formatCounter(q.Total)
		}
		return value
	}
	return "用量未提供"
}
func (g *Game) strongWidth(v string, size float64) float64 {
	return text.Advance(v, g.fonts.bold(size*g.scale)) / g.scale
}

func usageDays(records []model.DailyUsage, now time.Time) [30]model.DailyUsage {
	return realUsageWindow(records, now).days
}

// Presence is separate from the value: a measured zero is not a missing day.
type usageWindow struct {
	days              [30]model.DailyUsage
	present           [30]bool
	known             bool
	weekKnown         bool
	week, month, peak float64
}
type usageChartCache struct {
	value             usageWindow
	version, revision uint64
	date              string
	valid             bool
}

func realUsageWindow(records []model.DailyUsage, now time.Time) usageWindow {
	var out usageWindow
	first := now.AddDate(0, 0, -29).Format("2006-01-02")
	today := now.Format("2006-01-02")
	byDate := make(map[string]model.DailyUsage, len(records))
	for _, d := range records {
		if d.Date < first || d.Date > today {
			continue
		}
		if at, err := time.Parse("2006-01-02", d.Date); err != nil || at.Format("2006-01-02") != d.Date {
			continue
		}
		byDate[d.Date] = d
	}
	for i := range out.days {
		key := now.AddDate(0, 0, i-29).Format("2006-01-02")
		d, ok := byDate[key]
		out.days[i], out.present[i] = d, ok
		out.days[i].Date = key
		if !ok {
			continue
		}
		out.known = true
		value := float64(d.Upload) + float64(d.Download)
		out.month += value
		out.peak = max(out.peak, value)
		if i >= 23 {
			out.weekKnown = true
			out.week += value
		}
	}
	return out
}
func (g *Game) usageWindow() *usageWindow {
	c := &g.usageCache
	now := time.Now()
	date := now.Format("2006-01-02")
	if !c.valid || c.version != g.view.Telemetry.UsageVersion || c.revision != g.view.Revision || c.date != date {
		c.value = realUsageWindow(g.view.State.DailyUsage, now)
		c.date, c.version, c.revision, c.valid = date, g.view.Telemetry.UsageVersion, g.view.Revision, true
	}
	return &c.value
}
func (g *Game) usageSummary() string {
	w := g.usageWindow()
	if !w.known {
		return "最近 7 天 无 · 最近 30 天 无"
	}
	week := "无"
	if w.weekKnown {
		week = formatUsage(w.week)
	}
	return "最近 7 天 " + week + " · 最近 30 天 " + formatUsage(w.month)
}

func (g *Game) subscriptionUsageHeader(width float64) (float64, bool) {
	available := width - 32
	title := g.usageChartTitle()
	if g.strongWidth(title, 14)+8+g.width(g.usageSummary(), 13) <= available {
		return 16, false
	}
	return float64(len(g.wrapStrong(title, 14, available)))*16 + 6 + float64(len(g.wrap(g.usageSummary(), 13, available)))*15, true
}

func (g *Game) drawSubscriptionUsage(dst *ebiten.Image, r rect) {
	g.subscriptionParentGlass(dst, r)
	title := g.usageChartTitle()
	lines := g.wrapStrong(title, 14, r.w-32)
	for i, line := range lines {
		g.strong(dst, line, r.x+16, r.y+14+float64(i)*16, 14, text2)
	}
	data := g.usageWindow()
	summary := g.usageSummary()
	_, wrapped := g.subscriptionUsageHeader(r.w)
	summaryLines := g.wrap(summary, 13, r.w-32)
	x, y := r.x+r.w-16-g.width(summary, 13), r.y+14.5
	if wrapped {
		x, y = r.x+16, r.y+14+float64(len(lines))*16+6
	}
	for i, line := range summaryLines {
		g.label(dst, line, x, y+float64(i)*15, 13, text3)
	}
	chart := rect{r.x + 16, r.y + r.h - 14 - 76, r.w - 80, 76}
	gap := 4.0
	bw := (chart.w - 29*gap) / 30
	hovered := -1
	visibleBars := 0
	if !data.known {
		g.center(dst, "无", chart, 14, text3)
		return
	}
	for _, gb := range []float64{0, 20, 40, 60} {
		y := chart.y + chart.h*(1-gb/60)
		g.line(dst, chart.x, y, chart.x+chart.w, y, .6, alpha(text2, .14))
		g.weightedLabel(dst, fmt.Sprintf("%.0f", gb), chart.x+chart.w+9, y-7, 14, 600, text2, false)
	}
	for i, d := range data.days {
		if !data.present[i] {
			continue
		}
		v := float64(d.Upload) + float64(d.Download)
		slot := rect{chart.x + float64(i)*(bw+gap), chart.y, bw, chart.h}
		id := fmt.Sprintf("usageDay%d", i)
		m := g.control(id)
		highlight := m.hover
		g.addHit(id, slot, nil)
		if g.hovered == id {
			hovered = i
		}
		h := usageChartHeight(v, data.peak, chart.h)
		if h > 0 {
			visibleBars++
			g.quad(dst, rect{slot.x, slot.y + slot.h - h, slot.w, h}, g.usageShader, g.usageImages(), map[string]any{"Size": []float32{float32(bw * g.scale), float32(h * g.scale)}, "Highlight": float32(highlight), "ChartHeight": float32(chart.h * g.scale)})

		}
	}
	if visibleBars == 0 {
		g.center(dst, "0 B", chart, 14, text3)
	}
	if hovered >= 0 {
		d := data.days[hovered]
		message := d.Date + " · " + formatUsage(float64(d.Upload)+float64(d.Download))
		if float64(d.Upload)+float64(d.Download) > usageChartMaximum {
			message += " · 超过 60 GB"
		}
		w := min(r.w-12, g.width(message, 13)+20)
		x := clamp(g.mouseX-w/2, r.x+6, r.x+r.w-w-6)
		tip := rect{x, chart.y - 30, w, 25}
		g.panel(dst, tip, 9, color.NRGBA{15, 20, 28, 235}, .18)
		g.center(dst, message, tip, 13, fg)
	}
}

func (g *Game) drawSubscriptionPlan(dst *ebiten.Image, r rect) {
	g.subscriptionParentGlass(dst, r)
	g.subscriptionPanel(dst, r, 16, []float32{0, 0, 0, 0}, []float32{1, 1, 1, .10})
	parts, _ := g.subscriptionPlanLayout(r.w)
	for i := range parts {
		parts[i].x += r.x
		parts[i].y += r.y
	}
	g.strong(dst, "自动更新", parts[0].x, parts[0].y+(parts[0].h-16)/2, 14, fg)
	g.focusSwitch(dst, "subscriptionAutoUpdate", parts[1], g.view.State.Settings.AutoUpdate, func() { s := g.view.State.Settings; s.AutoUpdate = !s.AutoUpdate; g.controller.SaveSettings(s) })
	caption := fmt.Sprintf("每 %d 小时", g.view.State.Settings.UpdateHours())
	chip := parts[2]
	g.panel(dst, chip, 6, color.NRGBA{255, 255, 255, 10}, .1)
	g.centerWeight(dst, caption, chip, 12.5, 600, text2)
	g.addHit("subscriptionInterval", chip.inset(-3), func() {
		g.openModal("subscriptionInterval", "")
		g.setField("interval", strconv.Itoa(g.view.State.Settings.UpdateHours()))
	})
	for i, line := range g.wrap(g.subscriptionPlanStamp(), 13, parts[3].w) {
		g.label(dst, line, parts[3].x, parts[3].y+float64(i)*15, 13, text3)
	}
}

func (g *Game) subscriptionPlanStamp() string {
	last, next := time.Time{}, time.Time{}
	for _, s := range g.view.State.Subscriptions {
		if s.UpdatedAt.After(last) {
			last = s.UpdatedAt
		}
		if s.Disabled {
			continue
		}
		base := s.UpdatedAt
		if s.AttemptedAt.After(base) {
			base = s.AttemptedAt
		}
		due := base.Add(time.Duration(g.view.State.Settings.UpdateHours()) * time.Hour)
		if next.IsZero() || due.Before(next) {
			next = due
		}
	}
	stamp := func(t time.Time) string {
		if t.IsZero() || t.Year() < 2000 {
			return "—"
		}
		return t.Format("01-02 15:04")
	}
	nextText := "—"
	if g.view.State.Settings.AutoUpdate {
		nextText = stamp(next)
		if !next.IsZero() && next.Before(time.Now()) {
			nextText = "等待更新"
		}
	}
	return "上次 " + stamp(last) + " · 下次 " + nextText
}

// CSS flex: padding 10px 16px, gap 14px, align-items:center, flex-wrap.
func (g *Game) subscriptionPlanLayout(width float64) ([4]rect, float64) {
	widths := []float64{g.strongWidth("自动更新", 14), 36, g.strongWidth(fmt.Sprintf("每 %d 小时", g.view.State.Settings.UpdateHours()), 12.5) + 16, g.width(g.subscriptionPlanStamp(), 13)}
	heights := []float64{16, 20, 20, 15}
	var parts [4]rect
	x, y, rowH := 16.0, 10.0, 20.0
	rowStart := 0
	finishRow := func(end int) {
		for i := rowStart; i < end; i++ {
			parts[i].y = y + (rowH-parts[i].h)/2
		}
	}
	for i, w := range widths {
		w = min(w, width-32)
		h := heights[i]
		if i == 3 {
			h = float64(len(g.wrap(g.subscriptionPlanStamp(), 13, w))) * 15
		}
		if x > 16 && x+w > width-16 {
			finishRow(i)
			y += rowH + 14
			x = 16
			rowH = h
			rowStart = i
		}
		parts[i] = rect{x, y, w, h}
		rowH = max(rowH, h)
		x += w + 14
	}
	finishRow(4)
	return parts, y + rowH + 10
}

type recordMotion struct{ value, from, target, elapsed float64 }

func (m *recordMotion) toggle() { m.from, m.target, m.elapsed = m.value, 1-m.target, 0 }
func (m *recordMotion) step(dt float64) bool {
	if m.value == m.target {
		return false
	}
	m.elapsed += dt
	t := clamp(m.elapsed/.3, 0, 1)
	e := 4 * t * t * t
	if t >= .5 {
		e = 1 - math.Pow(-2*t+2, 3)/2
	}
	m.value = mix(m.from, m.target, e)
	if t == 1 {
		m.value = m.target
	}
	return true
}

type recordLayout struct {
	record                model.SubscriptionRecord
	width, header, detail float64
	name, stamp           []string
	fields                []subscriptionField
}

func recordFields(r model.SubscriptionRecord) [][2]string {
	stamp := func(t time.Time) string {
		if t.IsZero() {
			return "—"
		}
		return t.Format("2006/01/02 15:04:05")
	}
	http := "—"
	if r.HTTP > 0 {
		http = strconv.Itoa(r.HTTP)
	}
	missing := func(v string) string {
		if v == "" {
			return "—"
		}
		return v
	}
	nodes, elapsed := strconv.Itoa(r.NodeCount), recordElapsed(r)
	if r.End.IsZero() {
		nodes = "—"
	}
	return [][2]string{{"开始时间", stamp(r.Start)}, {"结束时间", stamp(r.End)}, {"触发方式", missing(r.Trigger)}, {"HTTP 状态", http}, {"节点数", nodes}, {"耗时", elapsed}, {"占位判定", "—"}, {"来源", missing(r.Host)}, {"错误详情", missing(r.Error)}, {"解析失败原因", missing(r.ParseError)}}
}
func recordElapsed(r model.SubscriptionRecord) string {
	if r.End.IsZero() {
		return "—"
	}
	return fmt.Sprintf("%.2f s", float64(r.ElapsedMS)/1000)
}
func (g *Game) recordLayout(r model.SubscriptionRecord, width float64) recordLayout {
	if g.recordLayouts == nil {
		g.recordLayouts = map[string]recordLayout{}
	}
	if l, ok := g.recordLayouts[r.ID]; ok && l.width == width && l.record == r {
		return l
	}
	l := recordLayout{record: r, width: width}
	stampWidth := max(0, width-20) * .42
	badgeWidth := g.weightedWidth(r.Result, 12, 700, false) + 12
	l.name = g.wrapWeighted(r.Name, 14, max(20, width-20-badgeWidth-16-stampWidth), 700, false)
	l.stamp = g.wrap(r.Start.Format("01-02 15:04")+" · "+recordElapsed(r), 12, stampWidth)
	l.header = max(40, 12+max(float64(len(l.name))*17.4, float64(len(l.stamp))*14.5))
	l.detail = 20
	for _, pair := range recordFields(r) {
		lines := g.wrap(pair[1], 13, max(20, width-20-74-10))
		h := max(18, float64(len(lines))*18)
		l.fields = append(l.fields, subscriptionField{pair[0], lines, h})
		l.detail += h + 7
	}
	l.detail -= 7
	g.recordLayouts[r.ID] = l
	return l
}

func (g *Game) drawSubscriptionRecords(dst *ebiten.Image, r rect) {
	g.subscriptionParentGlass(dst, r)
	g.strong(dst, "更新记录", r.x+16, r.y+16, 14, text2)
	g.button(dst, "exportSubscriptionRecords", "导出", rect{r.x + r.w - 66, r.y + 10, 50, 28}, g.exportSubscriptionRecords, false)
	// Source: 1px card border, 16px padding, then 5px scroll padding
	// and the stable scrollbar gutter. It also reserves the 42% time column.
	body := rect{r.x + 17, r.y + 51, r.w - 49, max(0, r.h-65)}
	g.recordViewport = intersectRect(body, g.content)
	if g.records == nil {
		g.records = map[string]*recordMotion{}
	}
	records := g.view.State.SubscriptionRecords
	if active := g.view.ActiveSubscriptionRecord; active != nil {
		records = append([]model.SubscriptionRecord{*active}, records...)
	}
	// Prepending preserves the first visible record when the reader scrolled.
	first := ""
	if len(records) > 0 {
		first = records[0].ID
	}
	if g.recordFirst != "" && first != g.recordFirst && g.recordScroll > 1 {
		shift := 0.0
		found := false
		for _, rec := range records {
			if rec.ID == g.recordFirst {
				found = true
				break
			}
			l := g.recordLayout(rec, body.w)
			shift += l.header + 8
		}
		if found {
			g.recordScroll += shift
		}
	}
	g.recordFirst = first
	total := 0.0
	live := map[string]bool{}
	for _, rec := range records {
		live[rec.ID] = true
		m := g.records[rec.ID]
		if m == nil {
			m = &recordMotion{}
			g.records[rec.ID] = m
		}
		l := g.recordLayout(rec, body.w)
		total += l.header + m.value*l.detail + 8
	}
	for id := range g.records {
		if !live[id] {
			delete(g.records, id)
			delete(g.recordLayouts, id)
		}
	}
	g.recordHeight = total
	g.recordScroll = clamp(g.recordScroll, 0, max(0, total-body.h))
	layer := g.clip(dst, body)
	previous := g.hitClip
	g.hitClip = g.recordViewport
	defer func() { g.hitClip = previous }()
	y := body.y - g.recordScroll
	for _, rec := range records {
		m := g.records[rec.ID]
		l := g.recordLayout(rec, body.w)
		h := l.header + m.value*l.detail
		box := rect{body.x, y, body.w, h}
		head := rect{box.x, box.y, box.w, l.header}
		if box.intersects(g.recordViewport) {
			g.panel(layer, box, 14, color.NRGBA{255, 255, 255, 11}, .095)
			if g.hovered == "subRecord"+rec.ID {
				g.panel(layer, head, 14, color.NRGBA{255, 255, 255, 15}, 0)
			}
			c := red
			if rec.Result == "成功" {
				c = accent
			}
			if rec.Result == "进行中" {
				c = yellow
			}
			badgeWidth := g.weightedWidth(rec.Result, 12, 700, false) + 12
			badge := rect{box.x + 10, head.y + (head.h-17)/2, badgeWidth, 17}
			g.panel(layer, badge, 6, alpha(c, .12), 0)
			g.centerWeight(layer, rec.Result, badge, 12, 700, c)
			for i, line := range l.name {
				g.weightedLabel(layer, line, box.x+10+badgeWidth+8, head.y+(head.h-float64(len(l.name))*17.4)/2+float64(i)*17.4, 14, 700, fg, false)
			}
			sw := max(0, body.w-20) * .42
			sx := body.x + body.w - 10 - sw
			for i, line := range l.stamp {
				g.label(layer, line, sx+sw-g.width(line, 12), head.y+(head.h-float64(len(l.stamp))*14.5)/2+float64(i)*14.5, 12, text3)
			}
			g.addHit("subRecord"+rec.ID, head, func() { m.toggle(); g.dirty = true })
			if m.value > 0 {
				clip := g.clip(layer, rect{body.x, y + l.header, body.w, m.value * l.detail})
				g.line(clip, body.x+10, y+l.header, body.x+body.w-10, y+l.header, 1, alpha(text2, .07))
				fy := y + l.header + 10
				for _, f := range l.fields {
					g.label(clip, f.title, body.x+10, fy, 13, alpha(text3, m.value))
					for j, line := range f.lines {
						g.label(clip, line, body.x+94, fy+float64(j)*18, 13, alpha(text2, m.value))
					}
					fy += f.height + 7
				}
			}
		}
		y += h + 8
	}
	if len(records) == 0 {
		g.label(layer, "暂无更新记录", body.x, body.y+18, 14, text3)
	}
	g.scrollbar(layer, body, total, g.recordScroll)
}

func (g *Game) saveExport(name, filter string, content []byte) {
	path, err := platform.SaveFile(0, name, filter)
	if err == nil && path != "" {
		err = os.WriteFile(path, content, 0600)
	}
	if err != nil {
		g.controller.Notice("导出失败："+err.Error(), true)
	} else if path != "" {
		g.controller.Notice("已导出", false)
	}
}
func (g *Game) exportUsage() {
	var b strings.Builder
	b.WriteString("\ufeff")
	w := csv.NewWriter(&b)
	w.Write([]string{"日期", "上传字节", "下载字节", "合计 GB", "采样状态"})
	data := g.usageWindow()
	for i, d := range data.days {
		up, down, total, status := "", "", "", "无采样数据"
		if data.present[i] {
			up = strconv.FormatUint(d.Upload, 10)
			down = strconv.FormatUint(d.Download, 10)
			total = strconv.FormatFloat((float64(d.Upload)+float64(d.Download))/1073741824, 'f', 6, 64)
			status = "已采样"
		}
		w.Write([]string{d.Date, up, down, total, status})
	}
	w.Flush()
	g.saveExport("Rain-usage.csv", "CSV (*.csv)\x00*.csv\x00\x00", []byte(b.String()))
}
func (g *Game) exportSubscriptionRecords() {
	var b strings.Builder
	for i, r := range g.view.State.SubscriptionRecords {
		if i > 0 {
			b.WriteString("\r\n\r\n")
		}
		fmt.Fprintf(&b, "订阅：%s\r\n结果：%s", r.Name, r.Result)
		for _, f := range recordFields(r) {
			fmt.Fprintf(&b, "\r\n%s：%s", f[0], f[1])
		}
	}
	g.saveExport("Rain-subscription-records.txt", "文本 (*.txt)\x00*.txt\x00\x00", []byte(b.String()))
}
