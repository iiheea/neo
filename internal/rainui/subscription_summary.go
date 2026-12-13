package rainui

import (
	"fmt"
	"rain/internal/model"
	"time"
)

type subscriptionSummary struct {
	amount            string
	known             bool
	size, extraHeight float64
	total, metadata   []string
}

func (g *Game) subscriptionSummary(s model.Subscription, w float64) subscriptionSummary {
	scene := g.scene(s.ID)
	count := g.subscriptionNodeCount(s.ID)
	key := subscriptionSummaryKey{width: w, scale: g.scale, quota: s.Quota, count: count}
	if scene.summaryValid && scene.summaryKey == key {
		return scene.summary
	}
	summary := g.measureSubscriptionSummary(s, w)
	scene.summaryKey, scene.summary, scene.summaryValid = key, summary, true
	return summary
}

type subscriptionSummaryKey struct {
	width, scale float64
	quota        model.SubscriptionQuota
	count        int
}

func (g *Game) measureSubscriptionSummary(s model.Subscription, w float64) subscriptionSummary {
	l := subscriptionSummary{amount: "未提供", size: 28}
	used, known := s.Quota.Used()
	l.known = known
	if known {
		l.amount = formatGBNumber(used)
	}
	// Reserve the unit and full disclosure scale. Use one face throughout the
	// expansion; transform its glyphs smoothly instead of changing font sizes.
	reserve := 0.0
	if known {
		reserve = g.width("GB", 14) + 5
	}
	for l.size > 18 && g.strongWidth(l.amount, l.size)*1.045 > w-42-reserve {
		l.size -= .25
	}
	l.size = float64(int(l.size*4)) / 4
	total := "未提供"
	if s.Quota.Total != nil && *s.Quota.Total > 0 {
		total = formatCounter(s.Quota.Total)
	}
	l.total = g.wrap("总量 "+total, 13, w-42)
	nodeText := fmt.Sprintf("%d 个节点", g.subscriptionNodeCount(s.ID))
	expires := "到期未提供"
	if s.Quota.Expire != nil && *s.Quota.Expire > 0 {
		expires = time.Unix(*s.Quota.Expire, 0).Local().Format("2006-01-02")
	}
	l.metadata = g.wrap(nodeText+"   "+expires, 13, w-42)
	l.extraHeight = float64(len(l.total)+len(l.metadata)-2) * 18
	if known {
		// In the original DOM the inline GB unit extends the amount line
		// from 33 to 40px; subsequent metadata and the footer move with it.
		l.extraHeight += 7
	}
	return l
}
