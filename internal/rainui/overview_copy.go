package rainui

import (
	"fmt"
	"rain/internal/kernel"
	"rain/internal/model"
	"time"
)

type connectionCopy struct {
	mainWidth, statusSize, statusWidth, ipHeight, metaHeight, detailHeight float64
	blockWidth, statusTextWidth, ipLineHeight                              float64
	statusDetail                                                           string
	statusLines, detailLines                                               []string
	values                                                                 [3][]string
	widths                                                                 [3]float64
}

func (g *Game) connectionCopyLayout(heroWidth float64) connectionCopy {
	l := connectionCopy{mainWidth: heroWidth - 204, statusSize: 26}
	status, detail := g.heroStatusText()
	l.statusDetail = detail
	// Flex row: responsive left padding, 44px flag, 14px gap.
	// The IP line and tags both use the whole remaining block.
	l.blockWidth = max(1, l.mainWidth-cssFloor(clamp(g.w*.016, 4, 16))-58)
	l.statusWidth = l.blockWidth
	l.statusLines = wrapText(status, l.statusWidth, func(s string) float64 { return g.heroStatusWidth(s, l.statusSize) })
	for _, line := range l.statusLines {
		l.statusTextWidth = max(l.statusTextWidth, g.heroStatusWidth(line, l.statusSize))
	}
	l.detailLines = g.wrapWeighted(detail, 10.5, max(1, l.blockWidth-18), 600, false)
	if detail != "" {
		l.detailHeight = 8 + float64(len(l.detailLines))*cssFloor(10.5*1.4) + 6
	}
	l.ipLineHeight = max(24, float64(len(l.statusLines))*cssFloor(l.statusSize*1.24))
	l.ipHeight = max(96, l.ipLineHeight+l.detailHeight)
	name, country := "未选择节点", "—"
	if n, ok := g.view.ConnectionNode(); ok {
		name = n.Name
		if g.view.Status.Phase != kernel.Running {
			code, _ := g.nodeRegion(n)
			country = model.RegionDisplay(code)
		}
	}
	duration := "00:00:00"
	if g.view.Status.Phase == kernel.Running {
		elapsed := max(0, int(time.Since(g.view.Status.Since).Seconds()))
		duration = fmt.Sprintf("%02d:%02d:%02d", elapsed/3600, elapsed/60%60, elapsed%60)
		country = g.view.Exit.Country
		if country == "" {
			country = "未确认"
		}
	}
	widths := cssFlexTracks(max(3, l.mainWidth-46), 1.2, .85, 1)
	l.widths = [3]float64{widths[0], widths[1], widths[2]}
	l.values[0] = g.wrapWeighted(name, 12, l.widths[0], 620, false)
	l.values[1] = g.wrapWeighted(duration, 12, l.widths[1], 620, true)
	l.values[2] = g.wrapWeighted(country, 12, l.widths[2], 620, false)
	// Full source grid: 1px border + 6px padding, 14px label, 1px gap,
	// normal 16px value lines (14px for Cascadia). No alternate long-name grid.
	l.metaHeight = 14 + max(15+float64(len(l.values[0]))*16, 15+float64(len(l.values[1]))*14, 15+float64(len(l.values[2]))*16)
	return l
}
