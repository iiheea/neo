package rainui

import (
	"math"
	"rain/internal/kernel"
	"testing"
	"time"
)

func TestTrafficMaskReuseAndMovingBreaks(t *testing.T) {
	var cache trafficMaskCache
	pts := make([]sparkPoint, 256)
	for i := range pts {
		pts[i] = sparkPoint{x: float64(i) * 2.5, y: 25 + 20*math.Sin(float64(i))}
	}
	cache.paths(pts, 58)
	cache.scale = 1
	if !cache.matches(pts, 1) || cache.matches(pts, 1.25) {
		t.Fatal("mask scale mismatch")
	}
	for _, i := range []int{1, 127, 255, 128, 2} {
		pts[i].gap = true
		if cache.matches(pts, 1) || sameTrafficBreaks(cache.points, pts) {
			t.Fatalf("missed gap at %d", i)
		}
		cache.paths(pts, 58)
		if !cache.matches(pts, 1) {
			t.Fatalf("uncacheable gap at %d", i)
		}
		if n := testing.AllocsPerRun(25, func() { cache.paths(pts, 58) }); n != 0 {
			t.Fatalf("stable segment allocation %v", n)
		}
		pts[i].gap = false
	}
	cache.paths(pts, 58)
	pts[128].y++
	if cache.matches(pts, 1) || !sameTrafficBreaks(cache.points, pts) {
		t.Fatal("changed value aliased the remembered geometry or dropped continuous scratch")
	}
	if !sameTrafficBreaks(pts[:255], pts) {
		t.Fatal("normal append changed segment indices")
	}
	pts[255].gap = true
	if sameTrafficBreaks(pts[:255], pts) || sameTrafficBreaks(pts, pts[:255]) {
		t.Fatal("trailing gap ignored")
	}
}

func TestTrafficPlotUpdatesByVisibleGeometry(t *testing.T) {
	start := time.Unix(1800000000, 0)
	points := []kernel.TrafficPoint{{At: start, Up: 1, Down: 100}, {At: start.Add(time.Second), Up: 2, Down: 40}, {At: start.Add(2 * time.Second), Up: 3, Down: 20}}
	key := trafficPlotKey{w: 240.1, h: 50, scale: 1, tint: accent, known: true}
	var plots [2]trafficPlot
	check := func(name string, up, down bool) {
		t.Helper()
		for i, want := range []bool{up, down} {
			if got := plots[i].update(key, points, i); got != want {
				t.Fatalf("%s, direction %d: redraw=%v, want %v", name, i, got, want)
			}
		}
	}
	check("initial", true, true)
	for i := range points {
		points[i].At = points[i].At.Add(time.Hour)
	}
	check("unchanged relative timeline", false, false)
	points[1].Down++
	check("download", false, true)
	points[2].Up++
	check("last upload point", true, false)
	points[1].At = points[1].At.Add(time.Millisecond)
	check("timing", true, true)
	points[1].Gap = true
	check("gap", true, true)
	key.w += .1
	check("same rounded width", true, true)
	key.scale = 1.25
	check("DPI", true, true)
	key.tint.G--
	check("color", true, true)
	key.known = false
	check("unknown", true, true)
	points[1].Down++
	check("still unknown", false, false)
	key.known = true
	check("reconnect", true, true)
	check("no change", false, false)
	if n := testing.AllocsPerRun(100, func() { plots[0].update(key, points, 0) }); n != 0 {
		t.Fatalf("stable geometry allocates %v times", n)
	}
	points = points[:1]
	check("only baseline", true, true)
	points = nil
	check("same dashed placeholder", false, false)
}
