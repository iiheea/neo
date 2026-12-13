package rainui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"rain/internal/platform"
	"time"

	"github.com/hajimehoshi/ebiten/v2"
)

// A small focused check of real sampling in the actual GPU loop. It never
// opens an interactive window, uses accounts or changes the network.
func (v *visualCheck) memorySteps(g *Game) {
	ebiten.SetWindowSize(1280, 800)
	g.setPage(0)
	os.MkdirAll(g.options.CaptureDir, 0700)
	pid, _ := json.Marshal(map[string]any{"pid": os.Getpid(), "metric": "private working set"})
	os.WriteFile(filepath.Join(g.options.CaptureDir, "process.json"), pid, 0600)
	v.steps = []checkStep{
		{3, "memory-overview", nil},
		{4, "memory-details", func(g *Game) { g.openModal("kernel", "") }},
		{5, "", func(g *Game) { g.controller.CloseModal(); g.minimizeWindow() }},
		{7.5, "", func(g *Game) {
			if g.controller.View().Memory.Host.Known {
				v.failures = append(v.failures, "suspended memory sample remained exposed")
			}
			g.restoreWindow()
		}},
		{8.5, "memory-resumed", nil},
		{9, "", func(g *Game) { ebiten.SetWindowSize(900, 600); g.scroll[0] = 500; g.dirty = true }},
		{10, "memory-small", nil},
		{11, "", func(g *Game) { g.setPage(4) }},
		{13.5, "", func(g *Game) {
			if g.controller.View().Memory.Host.Known {
				v.failures = append(v.failures, "unused page retained exposed memory sampling")
			}
			g.openModal("kernel", "")
		}},
		{14.5, "memory-settings-details", nil},
		{15, "", func(g *Game) { g.closeModal(); g.setPage(0) }},
		{16, "memory-return-overview", nil},
		{18, "", func(g *Game) { v.finish(g) }},
	}
	v.stepReady = g.clock + v.steps[0].at
}

func (v *visualCheck) checkMemoryCapture(g *Game, name string) {
	s := g.view.Memory
	p := presentMemory(s)
	if !s.Host.Known || !p.complete || s.SampledAt.IsZero() || time.Since(s.SampledAt) > 3*time.Second {
		v.failures = append(v.failures, name+": missing or stale actual memory")
	}
	if s.KernelProcesses != 0 || p.kernel != "未运行" {
		v.failures = append(v.failures, name+": unrelated kernel included")
	}
	if g.pageElapsed < .28 {
		v.failures = append(v.failures, name+": page transition incomplete")
	}
	u := platform.UsageNow()
	v.memoryEvidence = append(v.memoryEvidence, map[string]any{"name": name, "pid": os.Getpid(), "sample": s, "display_total": p.total, "display_host": p.host, "display_kernel": p.kernel, "independent_diagnostic": u})
}
