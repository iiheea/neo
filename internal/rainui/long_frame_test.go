package rainui

import (
	"testing"
	"time"
)

func TestPageTimingAfterHistoryLimit(t *testing.T) {
	var p pageTimings
	start := time.Unix(1797119000, 123456700)
	for i := 0; i < 1500; i++ {
		page := i % 5
		at := start.Add(time.Duration(i) * time.Second)
		d := 33 * time.Millisecond
		if i >= 1495 {
			d += time.Duration(page+1) * time.Nanosecond
		}
		p.request((page+4)%5, page, at)
		p.complete(page, at.Add(time.Millisecond), at.Add(d))
	}
	if err := p.validateVisits(5); err != nil {
		t.Fatal(err)
	}
	if len(p.events) != 128 || len(p.byPage) != 5 || p.slow != 5 {
		t.Fatal("unbounded history or missing slow requests")
	}
	for page, s := range p.byPage {
		at := start.Add(time.Duration(1495+page) * time.Second)
		if s.Completed != 300 || s.Slow != 1 || s.Slowest.To != page || s.Slowest.RequestUTC != at.UnixMicro() || s.Slowest.EndUTC != at.Add(33*time.Millisecond).UnixMicro() || s.Slowest.Total <= 33 {
			t.Fatalf("page %d: %+v", page, s)
		}
	}
	p.request(4, 5, start.Add(time.Hour))
	p.complete(5, start.Add(time.Hour), start.Add(time.Hour+time.Millisecond))
	if p.validateVisits(5) == nil {
		t.Fatal("invalid late target accepted")
	}
}

func TestPageTimingLiveController(t *testing.T) {
	v := &runtimeCheck{start: time.Now().Add(-time.Hour), scene: "saved-stability", externallyDriven: true}
	g := &Game{measure: v}
	v.update(g)
	if v.step != 0 || g.quit || v.navigation.validateVisits(5) == nil {
		t.Fatal("live duration or empty navigation incorrectly accepted")
	}
	for _, page := range []int{1, 2, 3, 4, 0} {
		g.setPage(page)
		if v.navigation.started.IsZero() {
			t.Fatal("page request was not observed")
		}
		v.navigation.complete(page, time.Now(), time.Now())
	}
	if err := v.navigation.validateVisits(5); err != nil {
		t.Fatal(err)
	}
	g.setPage(1)
	if v.navigation.validateVisits(5) == nil {
		t.Fatal("unfinished request accepted")
	}
}

func TestPageTimingIdleSupersededAndLateStall(t *testing.T) {
	var p pageTimings
	start := time.Unix(1700000000, 0)
	p.request(0, 1, start)
	p.complete(0, start, start.Add(time.Second))
	if p.report()["pending"] != true || p.completed != 0 {
		t.Fatal("unrelated frame consumed the request")
	}
	for i := 0; i < 129; i++ {
		start = start.Add(time.Minute)
		p.request(1+i%2, 2-i%2, start)
		draw, end := start.Add(12*time.Millisecond), start.Add(33*time.Millisecond)
		if i == 128 {
			end = end.Add(time.Nanosecond)
		}
		p.complete(2-i%2, draw, end)
		p.complete(2-i%2, draw, end.Add(time.Second))
	}
	r := p.report()
	if r["requested"] != 130 || r["superseded"] != 1 || r["completed"] != 129 || r["pending"] != false || r["above_33_ms"] != 1 || len(p.events) != 128 || p.slowest.Total != 33.000001 || p.slowest.BeforeDraw != 12 || p.slowest.Draw != 21.000001 {
		t.Fatalf("bad timing: %+v", p.slowest)
	}
}

func TestLongFrameBoundaryAndLateStall(t *testing.T) {
	base := time.Unix(1700000000, 0)
	v := runtimeCheck{start: base, lastDraw: base, pacing: map[string]*framePacing{"overview": {}, "logs": {}}}
	g := Game{}
	record := func(name string, interval time.Duration) {
		p := v.pacing[name]
		v.previousDrawWork = 10 * time.Millisecond
		v.lastDrawComplete = v.lastDraw.Add(v.previousDrawWork)
		now := v.lastDraw.Add(interval)
		p.intervals = append(p.intervals, float64(interval)/float64(time.Millisecond))
		v.recordLongFrame(p, &g, name, now, 2)
		v.lastDraw = now
	}
	record("overview", 33*time.Millisecond)
	record("overview", 33*time.Millisecond+time.Nanosecond)
	for range 127 {
		record("overview", 33100*time.Microsecond)
	}
	record("overview", 215*time.Millisecond)
	g.page = 3
	record("logs", 67*time.Millisecond)
	record("logs", 40*time.Millisecond)
	if len(v.longFrameEvents) != 128 || v.longFrameEvents[0].Interval != 33.000001 || v.longFrameEvents[127].Interval != 33.1 {
		t.Fatal("incorrect duration threshold or unbounded chronology")
	}
	r := v.pacingReport()
	for _, tc := range []struct {
		name        string
		page, count int
		maximum     float64
	}{{"overview", 0, 129, 215}, {"logs", 3, 2, 67}} {
		row := r[tc.name].(map[string]any)
		e := row["slowest_long_frame"].(longFrameEvent)
		if row["above_33_ms"] != tc.count || row["maximum_ms"] != tc.maximum || e.Interval != tc.maximum || e.Page != tc.page || e.DrawWork != 10 || e.AfterDraw != tc.maximum-10 {
			t.Fatalf("%s: %+v", tc.name, row)
		}
	}
}
