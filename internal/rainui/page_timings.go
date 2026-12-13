package rainui

import (
	"fmt"
	"time"
)

// Measure from navigation, not the previous frame: a static page may have
// been idle for minutes. Draw completion does not imply compositor display.
type pageTiming struct {
	RequestUTC int64   `json:"request_unix_us"`
	EndUTC     int64   `json:"draw_end_unix_us"`
	From       int     `json:"from"`
	To         int     `json:"to"`
	BeforeDraw float64 `json:"before_draw_ms"`
	Draw       float64 `json:"draw_ms"`
	Total      float64 `json:"request_to_draw_end_ms"`
}

type pageTimingSummary struct {
	Completed int        `json:"completed"`
	Slow      int        `json:"above_33_ms"`
	Slowest   pageTiming `json:"slowest"`
}

type pageTimings struct {
	started                                time.Time
	from, to                               int
	requested, superseded, completed, slow int
	slowest                                pageTiming
	events                                 []pageTiming
	byPage                                 []pageTimingSummary
	invalidPage                            bool
}

func (p *pageTimings) request(from, to int, at time.Time) {
	if !p.started.IsZero() {
		p.superseded++
	}
	p.requested++
	p.from, p.to, p.started = from, to, at
}

func (p *pageTimings) complete(page int, draw, end time.Time) {
	if p.started.IsZero() || p.to != page || draw.Before(p.started) || end.Before(draw) {
		return
	}
	const ms = float64(time.Millisecond)
	duration := end.Sub(p.started)
	// Match the external sampler by wall time only. Keep the acceptance
	// threshold on monotonic elapsed time, including fractional milliseconds.
	e := pageTiming{RequestUTC: p.started.UnixMicro(), EndUTC: end.UnixMicro(), From: p.from, To: page, BeforeDraw: float64(draw.Sub(p.started)) / ms,
		Draw: float64(end.Sub(draw)) / ms, Total: float64(duration) / ms}
	p.started = time.Time{}
	p.completed++
	if duration > 33*time.Millisecond {
		p.slow++
	}
	if p.completed == 1 || e.Total > p.slowest.Total {
		p.slowest = e
	}
	if len(p.events) < 128 {
		p.events = append(p.events, e)
	}
	if p.byPage == nil {
		p.byPage = make([]pageTimingSummary, len(pageNames))
	}
	if page < 0 || page >= len(p.byPage) {
		p.invalidPage = true
		return
	}
	s := &p.byPage[page]
	s.Completed++
	if duration > 33*time.Millisecond {
		s.Slow++
	}
	if s.Completed == 1 || e.Total > s.Slowest.Total {
		s.Slowest = e
	}
}

func (p *pageTimings) validateVisits(pages int) error {
	if p.invalidPage {
		return fmt.Errorf("invalid navigation target beyond retained events")
	}
	if pages <= 0 || p.completed < pages || p.requested != p.completed || p.superseded != 0 || !p.started.IsZero() {
		return fmt.Errorf("missing page draws: %d requested, %d completed, %d superseded", p.requested, p.completed, p.superseded)
	}
	// The scripted path must visit every page in the first complete cycle.
	seen := make([]bool, pages)
	for _, e := range p.events {
		if e.To < 0 || e.To >= pages {
			return fmt.Errorf("unexpected page %d", e.To)
		}
		seen[e.To] = true
	}
	for page, drawn := range seen {
		if !drawn {
			return fmt.Errorf("no navigation draw for page %d", page)
		}
	}
	return nil
}

func (p *pageTimings) report() map[string]any {
	r := map[string]any{"requested": p.requested, "superseded": p.superseded,
		"by_page": p.byPage, "retained_events": len(p.events),
		"completed": p.completed, "pending": !p.started.IsZero(), "above_33_ms": p.slow,
		"events": p.events, "scope": "setPage to first Draw completion, excludes display wait"}
	if p.completed > 0 {
		r["slowest"] = p.slowest
	}
	return r
}
