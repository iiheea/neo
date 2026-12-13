package rainui

import (
	"fmt"
	"image/color"
	"math"
	"strconv"
	"time"

	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/text/v2"
	"rain/internal/model"
)

type overviewSubscription struct {
	name, expires, percent, quota string
	fill                          float64
}

type overviewSubscriptionLayout struct {
	title, name, expires, track, fill, stats, percent, quota rect
	nameLines, quotaLines                                    []string
}

func (g *Game) layoutOverviewSubscription(box rect, data overviewSubscription) overviewSubscriptionLayout {
	left, right := box.x+15, box.x+box.w-15
	width := right - left
	measure := func(s string, size float64, weight int, tabular bool) float64 {
		return math.Ceil(g.fonts.cssTextWidth(s, size, weight, tabular)*64) / 64
	}
	expiresWidth := measure(data.expires, 11, 400, true)
	nameWidth := max(1, width-expiresWidth-8)
	name := g.wrapWeighted(data.name, 14, nameWidth, 660, false)
	titleHeight := float64(len(name)) * 19
	l := overviewSubscriptionLayout{nameLines: name, title: rect{left, box.y + 37, width, titleHeight}}
	l.name = rect{left, l.title.y, min(nameWidth, measure(data.name, 14, 660, false)), titleHeight}
	l.expires = rect{right - expiresWidth, l.title.y + 3, expiresWidth, 15}
	l.track = rect{left, l.title.y + titleHeight + 12, width, 8}
	l.fill = rect{left + 2, l.track.y + 2, cssFloor((width - 4) * data.fill), 4}
	quotaWidth, percentWidth := measure(data.quota, 11, 400, true), measure(data.percent, 13, 700, true)
	l.stats = rect{left, l.track.y + 8, width, 17}
	l.percent = rect{left, l.stats.y, percentWidth, 17}
	if percentWidth+quotaWidth <= width {
		l.quota = rect{right - quotaWidth, l.stats.y + 2, quotaWidth, 15}
	} else {
		l.quotaLines = g.wrap(data.quota, 11, width)
		l.quota = rect{left, l.stats.y + 17, width, float64(len(l.quotaLines)) * 15}
		l.stats.h += l.quota.h
	}
	return l
}

// liquid-app.js getPrimarySub and liquid-native.js applyDashboard. The source
// card describes the primary subscription, independently of the chosen node.
func overviewSubscriptionData(state model.State, now time.Time) overviewSubscription {
	var selected *model.Subscription
	for i := range state.Subscriptions {
		s := &state.Subscriptions[i]
		if s.ID == state.PrimarySubscriptionID && !s.Disabled {
			selected = s
			break
		}
	}
	if selected == nil {
		for i := range state.Subscriptions {
			if !state.Subscriptions[i].Disabled {
				selected = &state.Subscriptions[i]
				break
			}
		}
	}
	if selected == nil && len(state.Subscriptions) > 0 {
		selected = &state.Subscriptions[0]
	}
	data := overviewSubscription{name: "暂无订阅", expires: "到期未提供", percent: "配额未提供", quota: "—"}
	if selected == nil {
		return data
	}
	data.name = selected.Name
	if selected.Quota.Expire != nil && *selected.Quota.Expire > 0 {
		date := time.Unix(*selected.Quota.Expire, 0).In(now.Location())
		end := time.Date(date.Year(), date.Month(), date.Day(), 23, 59, 59, 0, now.Location())
		data.expires = fmt.Sprintf("剩 %d 天", max(0, int(math.Ceil(end.Sub(now).Hours()/24))))
	}
	// HtmlDesktopBridge.cs publishes used/cap rounded to one decimal. Raw
	// binary fractions otherwise produce a long tail that crowds this card.
	gb := func(v float64) string { return strconv.FormatFloat(math.RoundToEven(v/1073741824*10)/10, 'f', -1, 64) }
	used, known := selected.Quota.Used()
	q := selected.Quota
	data.quota = "用量未提供"
	if q.Total != nil && *q.Total > 0 {
		data.quota = "总量 " + gb(float64(*q.Total)) + " GB"
		if known {
			pct := math.Floor(used/float64(*q.Total)*100 + .5)
			data.percent = fmt.Sprintf("%.0f%% 已用", pct)
			data.quota = gb(used) + " / " + gb(float64(*q.Total)) + " GB"
			data.fill = clamp(pct, 4, 100) / 100
		}
	} else if known {
		data.quota = "已用 " + gb(used) + " GB"
	}
	return data
}

func (g *Game) overviewNumber(dst *ebiten.Image, s string, x, y, size float64, weight int, c color.NRGBA) {
	op := &text.DrawOptions{}
	op.GeoM.Translate(x*g.scale, y*g.scale)
	c = g.themeColor(c)
	op.ColorScale.ScaleWithColor(c)
	face := g.fonts.tabular(size*g.scale, weight)
	g.drawTextShadow(dst, s, face, fontKey{fontSizeKey(size * g.scale), weight, false}, op, c.A)
	g.drawSourceText(dst, s, face, fontKey{fontSizeKey(size * g.scale), weight, false}, c, op)
}

func (g *Game) drawOverviewSubscription(dst *ebiten.Image, box rect, data overviewSubscription) {
	l := g.layoutOverviewSubscription(box, data)
	for i, line := range l.nameLines {
		g.weightedLabel(dst, line, l.name.x, l.name.y+float64(i)*19, 14, 660, fg, false)
	}
	g.overviewNumber(dst, data.expires, l.expires.x, l.expires.y, 11, 400, text3)
	g.panel(dst, l.track, 4, white(.08), .08)
	if data.fill > 0 {
		// Original updateSquiggleWave resolves percentage width against the
		// track's content box after its 1px border and 1px inner padding.
		g.quad(dst, l.fill, g.usageShader, [4]*ebiten.Image{}, map[string]any{"Size": []float32{float32(l.fill.w * g.scale), float32(l.fill.h * g.scale)}, "Mode": float32(1), "Scale": float32(g.scale)})
	}
	g.overviewNumber(dst, data.percent, l.percent.x, l.percent.y, 13, 700, fg)
	if len(l.quotaLines) == 0 {
		g.overviewNumber(dst, data.quota, l.quota.x, l.quota.y, 11, 400, text2)
	} else {
		for i, line := range l.quotaLines {
			g.overviewNumber(dst, line, l.quota.x, l.quota.y+float64(i)*15, 11, 400, text2)
		}
	}
	if g.options.GeometryCheck && g.check != nil {
		for selector, r := range map[string]rect{".prof-title-line": l.title, "#dash-sub-name": l.name, "#dash-sub-days": l.expires, ".sub-progress-track": l.track, "#dash-sub-fill": l.fill, ".prof-stats-line": l.stats, "#dash-sub-pct": l.percent, "#dash-sub-quota": l.quota} {
			g.check.recordGeometry(selector, r)
		}
	}
}
