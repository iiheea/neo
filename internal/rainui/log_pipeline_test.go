package rainui

import (
	"strings"
	"testing"

	"rain/internal/client"
)

func TestActualControllerLogReachesLayoutsAtEachDPIWithoutIdleRebuild(t *testing.T) {
	f, err := loadFonts()
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	c := client.New(t.TempDir(), false)
	defer c.Close()
	c.Poll()
	const message = "订阅更新失败，原节点已保留：远端返回 HTTP 503，请稍后重试"
	before := c.View()
	c.LogDetail(message)
	c.Poll()
	after := c.View()
	if !viewChangedOnPage(before, after, 0) || !viewChangedOnPage(before, after, 3) {
		t.Fatal("actual appended record did not invalidate the overview and log page")
	}
	for _, page := range []int{1, 2, 4} {
		if viewChangedOnPage(before, after, page) {
			t.Fatal("logging unnecessarily invalidated an unrelated page")
		}
	}
	for _, scale := range []float64{1, 1.25, 1.5, 2} {
		g := &Game{fonts: f, scale: scale, page: 3, view: after, fields: make(map[string]*editField)}
		var cache logListCache
		scroll := 0.0
		rows, _ := g.logRows(&cache, 300, 13, &scroll)
		if len(rows) != 1 || strings.Join(rows[0].lines, "") != message {
			t.Fatalf("DPI %g lost the operation message", scale)
		}
		for range 200 {
			same, _ := g.logRows(&cache, 300, 13, &scroll)
			if &same[0] != &rows[0] {
				t.Fatal("idle log list rebuilt instead of reusing its layout")
			}
		}
		g.logsPaused = true
		c.LogDetail("暂停跟随期间仍然记录新的错误")
		c.Poll()
		g.view = c.View()
		next, _ := g.logRows(&cache, 300, 13, &scroll)
		if len(next) != len(g.view.Logs) {
			t.Fatal("pause-follow dropped actual log records")
		}
	}
}
