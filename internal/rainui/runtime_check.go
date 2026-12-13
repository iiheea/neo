package rainui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"rain/internal/client"
	"rain/internal/kernel"
	"rain/internal/platform"
	"runtime"
	"runtime/pprof"
	"sort"
	"time"

	"github.com/hajimehoshi/ebiten/v2"
)

// This diagnostic uses isolated fixtures and the real draw loop, without GPU
// readback, retained screenshots, production nodes, forced GC or trimming.
type runtimeSample struct {
	SubscriptionRainBuilds, MetalMaterialBuilds                         int
	BaseBuilds, BackgroundBuilds, InformationBuilds, CardBackdropBuilds int
	PageContentBuilds                                                   int
	HeroWaveBuilds                                                      int
	WaveRasterBuilds, WaveMaskBuilds, WaveCompositions                  int
	HeroWaveClock                                                       float64
	HeroWaveBaked, ConnectionWavesRunning                               bool
	At                                                                  float64        `json:"seconds"`
	Name                                                                string         `json:"name"`
	Frames                                                              int            `json:"drawn_frames"`
	Usage                                                               platform.Usage `json:"process"`
	HeapAllocated                                                       uint64         `json:"go_heap_allocated_bytes"`
	HeapInUse                                                           uint64         `json:"go_heap_in_use_bytes"`
	HeapReserved                                                        uint64         `json:"go_heap_reserved_bytes"`
	TotalAllocated                                                      uint64         `json:"go_total_allocated_bytes"`
	Collections                                                         uint32         `json:"go_collection_count"`
	FontFaces, TextMasks, Controls                                      int
	GPUImageBytes                                                       int64                 `json:"engine_gpu_image_bytes"`
	GPUImageStats                                                       any                   `json:"gpu_image_allocation_stats"`
	QueueBufferBytesReleased                                            uint64                `json:"command_queue_buffer_bytes_released"`
	Images                                                              imageInventorySummary `json:"image_inventory"`
	Vulkan                                                              map[string]any        `json:"vulkan"`
}
type runtimeCheck struct {
	lastDraw         time.Time
	lastDrawTick     uint64
	lastDrawStage    int
	lastDrawPage     int
	lastDrawAnimated bool
	lastDrawComplete time.Time
	previousDrawWork time.Duration
	longFrameEvents  []longFrameEvent
	navigation       pageTimings
	externallyDriven bool
	pacing           map[string]*framePacing

	start           time.Time
	scene           string
	warmupOffset    float64
	step            int
	samples         []runtimeSample
	stabilityVisits int
}

func (v *runtimeCheck) sample(g *Game, name string) {
	var memory runtime.MemStats
	runtime.ReadMemStats(&memory)
	var graphics ebiten.DebugInfo
	ebiten.ReadDebugInfo(&graphics)
	var rasterBuilds, maskBuilds, compositions int
	if native := g.heroNative; native != nil {
		rasterBuilds, maskBuilds, compositions = native.cache.builds, native.maskBuilds, native.compositions
	}
	v.samples = append(v.samples, runtimeSample{
		SubscriptionRainBuilds: g.subscriptionRainBuilds, MetalMaterialBuilds: g.metalMaterialBuilds,
		BaseBuilds: g.baseBuilds, BackgroundBuilds: g.backgroundBuilds, InformationBuilds: g.informationBuilds, CardBackdropBuilds: g.cardBackdropBuilds,
		PageContentBuilds: g.pageContentBuilds,
		HeroWaveBuilds:    g.heroWaveBuilds,
		WaveRasterBuilds:  rasterBuilds, WaveMaskBuilds: maskBuilds, WaveCompositions: compositions,
		HeroWaveClock: g.heroWaveClock, HeroWaveBaked: g.heroWaveBaked, ConnectionWavesRunning: g.connectionWavesRunning(),
		At: time.Since(v.start).Seconds(), Name: name, Frames: g.frames, Usage: platform.UsageNow(),
		HeapAllocated: memory.HeapAlloc, HeapInUse: memory.HeapInuse, HeapReserved: memory.HeapSys,
		TotalAllocated: memory.TotalAlloc, Collections: memory.NumGC,
		FontFaces: len(g.fonts.weighted), TextMasks: len(g.masks), Controls: len(g.controls),
		GPUImageBytes: graphics.TotalGPUImageMemoryUsageInBytes, GPUImageStats: graphics.GPUImageMemoryStats,
		QueueBufferBytesReleased: graphics.CommandQueueBufferBytesReleased, Images: g.imageInventorySummary(),
		Vulkan: ebiten.ReadVulkanDebugInfo(),
	})
}
func (v *runtimeCheck) applyScenario(next *client.View) {
	// Memory/log snapshots must not silently end the explicitly isolated
	// starting-state animation that this scenario is measuring.
	if v.scene == "overview" && v.step >= 2 {
		next.Status.Phase = kernel.Starting
	}
}

func (v *runtimeCheck) update(g *Game) {
	if v.externallyDriven {
		return
	}
	t := time.Since(v.start).Seconds()
	if v.scene == "saved-stability" {
		v.updateSavedStability(g, t)
		return
	}
	if v.step == 0 {
		if t < 2 || g.frames < 120 {
			return
		}
		v.warmupOffset = t - 2
	}
	t -= v.warmupOffset
	if v.scene == "overview" {
		v.updateOverview(g, t)
		return
	}
	// Warm up each scene first; then measure it without image encoding.
	switch v.step {
	case 0:
		if t >= 2 {
			v.sample(g, "collapsed-start")
			v.step++
		}
	case 1:
		if t >= 6 {
			v.sample(g, "collapsed-end")
			g.scene("preview-a").to(1)
			g.dirty = true
			v.step++
		}
	case 2:
		if t >= 7 {
			v.sample(g, "expanded-start")
			v.step++
		}
	case 3:
		if t >= 11 {
			v.sample(g, "expanded-end")
			g.setPage(4)
			v.step++
		}
	case 4:
		if t >= 12 {
			v.sample(g, "static-start")
			v.step++
		}
	case 5:
		if t >= 16 {
			v.sample(g, "static-end")
			v.step++
		}
	default:
		// Every navigation is separated by real rendered frames. Calling all
		// five setPage functions in one tick would not exercise every page.
		if v.step < 56 && t >= 16+float64(v.step-6)*.35 {
			g.setPage((v.step - 6) % 5)
			v.step++
		} else if v.step == 56 && t >= 35 {
			v.sample(g, "after-50-page-visits")
			g.setPage(4)
			v.step++
		} else if v.step == 57 && t >= 41 {
			v.sample(g, "settled")
			g.minimizeWindow()
			v.step++
		} else if v.step == 58 && t >= 45 {
			v.sample(g, "minimized")
			g.restoreWindow()
			g.setPage(2)
			v.step++
		} else if v.step == 59 && t >= 48 {
			v.sample(g, "resumed")
			v.finish(g)
		}
	}
}

// This longer pass keeps the saved account read-only and never starts network
// jobs. It measures one continuously running process rather than restarting
// the process between navigation cycles. It is not an overnight soak test.
func (v *runtimeCheck) updateSavedStability(g *Game, t float64) {
	if v.step == 0 {
		v.sample(g, "saved-start")
		v.step = 1
	}
	if g.updateTick%60 == 0 {
		v.stabilityVisits++
		if g.page == 2 && len(g.view.State.Subscriptions) > 0 {
			index := (v.stabilityVisits / len(pageNames)) % len(g.view.State.Subscriptions)
			g.toggleSubscription(g.view.State.Subscriptions[index].ID)
		}
	}
	if t >= float64(v.step*10) {
		v.sample(g, fmt.Sprintf("saved-%ds", v.step*10))
		v.step++
	}
	if t >= float64(g.options.StabilitySeconds) {
		v.sample(g, "saved-end")
		v.finish(g)
	}
}

func (v *runtimeCheck) updateOverview(g *Game, t float64) {
	// Exercise the actual overview orb and waves continuously, with the same
	// isolated data, sampling and 60TPS update loop as the ordinary UI.
	switch v.step {
	case 0:
		if t >= 2 {
			v.sample(g, "overview-idle-start")
			v.step++
		}
	case 1:
		if t >= 6 {
			v.sample(g, "overview-idle-end")
			g.orb.set("thinking")
			g.view.Status.Phase = kernel.Starting
			g.dirty = true
			v.step++
		}
	case 2:
		if t >= 7 {
			v.sample(g, "overview-thinking-start")
			v.step++
		}
	case 3:
		if t >= 11 {
			v.sample(g, "overview-thinking-end")
			v.finish(g)
		}
	}
}
func (v *runtimeCheck) finish(g *Game) {
	dir := g.options.CaptureDir
	if dir == "" {
		dir = filepath.Join(g.dir, "runtime-check")
	}
	report := map[string]any{"animation_pacing": v.pacingReport(), "window": automatedWindowEvidence(), "suspend_resume_kind": "scripted suspend/resume; native minimize/restore not tested in hidden checks", "time": time.Now().Format(time.RFC3339), "samples": v.samples,
		"page_visits": 50, "screenshots": false, "forced_gc": false, "warmup_rendered_frames": 120, "warmup_extra_seconds": v.warmupOffset,
		"production_account_data_used": false, "note": "Short isolated UI measurement; not full network/long-term stability acceptance. CPU seconds are cumulative process CPU time; commit is not resident RAM."}
	report["shared_presentation_measured"] = g.options.MeasurePresentation
	if g.options.MeasurePresentation {
		var failure string
		if err := validateRuntimePresentation(v.samples); err != nil {
			failure = err.Error()
		}
		report["shared_presentation_checks"] = map[string]any{"passed": failure == "", "failure": failure,
			"scope": "Shared texture and DXGI calls to a permanently hidden HWND; not display-compositor timing."}
	}
	report["scenario"] = v.scene
	report["long_frame_events"] = v.longFrameEvents
	report["page_transitions"] = v.navigation.report()
	if v.scene == "overview" {
		report["page_visits"] = 0
		report["suspend_resume_kind"] = "not exercised in overview-only scenario"
	}
	checks, waveChecks := runtimeScenarioChecks(v.scene, v.samples)
	if v.scene == "saved-stability" {
		report["production_account_data_used"] = true
		report["page_visits"] = v.stabilityVisits
		report["network_actions"] = false
		report["saved_nodes"], report["saved_subscriptions"] = len(g.view.State.Nodes), len(g.view.State.Subscriptions)
		report["suspend_resume_kind"] = "not exercised in saved-data stability pass"
		checks = map[string]any{"passed": v.stabilityVisits >= g.options.StabilitySeconds/2 && g.controller.VerifyLoadedState() == nil, "saved_account_unchanged": g.controller.VerifyLoadedState() == nil}
		waveChecks = nil
	}
	report["scenario_checks"] = checks
	if waveChecks != nil {
		report["native_wave_cache_checks"] = waveChecks
	}

	if err := os.MkdirAll(dir, 0700); err == nil {
		if b, err := json.MarshalIndent(report, "", "  "); err == nil {
			os.WriteFile(filepath.Join(dir, "runtime-report.json"), b, 0600)
		}
		// Diagnostic-only heap capture. WriteHeapProfile samples the existing
		// heap; it does not request a collection or trim the working set.
		if f, err := os.Create(filepath.Join(dir, "heap.pprof")); err == nil {
			pprof.WriteHeapProfile(f)
			f.Close()
		}
	}
	g.quit = true
}

func validateRuntimePresentation(samples []runtimeSample) error {
	if len(samples) == 0 {
		return fmt.Errorf("no presentation samples")
	}
	var previous uint64
	for _, sample := range samples {
		if err := validatePresentationSample(sample.Vulkan, 0); err != nil {
			return fmt.Errorf("%s: %w", sample.Name, err)
		}
		presents := sample.Vulkan["gpu_shared_presents"].(uint64)
		if presents < previous {
			return fmt.Errorf("%s: presentation counter went backwards", sample.Name)
		}
		// Static and suspended stages correctly keep the completed count.
		previous = presents
	}
	return nil
}

// Timing is collected without ReadPixels/PNG encoding. Draw intervals describe
// the application loop, not proof of display-compositor presentation quality.
type framePacing struct {
	intervals                []float64
	CatchupDraws, LongFrames int
	MaxMotionStep            float64
	Slowest                  longFrameEvent
}

type longFrameEvent struct {
	Seconds   float64 `json:"seconds"`
	Scene     string  `json:"scene"`
	Page      int     `json:"page"`
	Interval  float64 `json:"interval_ms"`
	Updates   uint64  `json:"updates"`
	PageTime  float64 `json:"page_elapsed"`
	DrawWork  float64 `json:"previous_draw_work_ms"`
	AfterDraw float64 `json:"after_draw_gap_ms"`
}

// Preserve the first 128 events for chronology, and each scene's worst event
// independently so a later stall retains both work and post-draw timings.
func (v *runtimeCheck) recordLongFrame(p *framePacing, g *Game, name string, now time.Time, ticks uint64) {
	interval := now.Sub(v.lastDraw)
	if interval <= 33*time.Millisecond {
		return
	}
	p.LongFrames++
	event := longFrameEvent{Seconds: now.Sub(v.start).Seconds(), Scene: name, Page: g.page,
		Interval: float64(interval) / float64(time.Millisecond), Updates: ticks, PageTime: g.pageElapsed,
		DrawWork: float64(v.previousDrawWork) / float64(time.Millisecond), AfterDraw: float64(now.Sub(v.lastDrawComplete)) / float64(time.Millisecond)}
	if event.Interval > p.Slowest.Interval {
		p.Slowest = event
	}
	if len(v.longFrameEvents) < 128 {
		v.longFrameEvents = append(v.longFrameEvents, event)
	}
}

func (v *runtimeCheck) draw(g *Game) {
	now := time.Now()
	stage := v.step
	saved := v.scene == "saved-stability"
	if stage == 1 || stage == 3 || saved {
		if !v.lastDraw.IsZero() && ((!saved && v.lastDrawStage == stage) || (saved && v.lastDrawPage == g.page && v.lastDrawAnimated)) {
			name := "collapsed"
			if stage == 3 {
				name = "expanded"
			}
			if v.scene == "overview" {
				name = "overview-idle"
				if stage == 3 {
					name = "overview-thinking"
				}
			}
			if saved {
				name = fmt.Sprintf("saved-page-%d", g.page)
			}
			if v.pacing == nil {
				v.pacing = map[string]*framePacing{}
			}
			p := v.pacing[name]
			if p == nil {
				p = &framePacing{}
				v.pacing[name] = p
			}
			elapsed := float64(now.Sub(v.lastDraw)) / float64(time.Millisecond)
			p.intervals = append(p.intervals, elapsed)
			ticks := g.updateTick - v.lastDrawTick
			if ticks > 1 {
				p.CatchupDraws++
			}
			v.recordLongFrame(p, g, name, now, ticks)
			p.MaxMotionStep = max(p.MaxMotionStep, float64(ticks)/60)
		}
	}
	v.lastDraw, v.lastDrawTick, v.lastDrawStage = now, g.updateTick, stage
	v.lastDrawPage, v.lastDrawAnimated = g.page, g.hasVisibleAnimation()
}

// Diagnostic scenes only. Separate the application's CPU drawing work from
// engine/GPU work and waiting after Draw returns; neither is a present time.
func (v *runtimeCheck) drawComplete() {
	v.lastDrawComplete = time.Now()
	v.previousDrawWork = v.lastDrawComplete.Sub(v.lastDraw)
	v.navigation.complete(v.lastDrawPage, v.lastDraw, v.lastDrawComplete)
}

func (v *runtimeCheck) pacingReport() map[string]any {
	out := map[string]any{}
	for name, p := range v.pacing {
		values := append([]float64(nil), p.intervals...)
		sort.Float64s(values)
		if len(values) == 0 {
			continue
		}
		quantile := func(q float64) float64 { return values[int(float64(len(values)-1)*q)] }
		out[name] = map[string]any{"interval_count": len(values), "p50_ms": quantile(.5), "p95_ms": quantile(.95), "p99_ms": quantile(.99), "maximum_ms": values[len(values)-1], "above_33_ms": p.LongFrames, "draws_with_multiple_updates": p.CatchupDraws, "largest_motion_step_seconds": p.MaxMotionStep, "scope": "Application draw intervals, not compositor present timestamps"}
		if p.LongFrames > 0 {
			out[name].(map[string]any)["slowest_long_frame"] = p.Slowest
		}
	}
	return out
}
func automatedWindowEvidence() any {
	state, err := platform.AutomatedWindowStateNow()
	if err != nil {
		return map[string]any{"error": err.Error()}
	}
	return state
}

// A clock can advance while GPU contention drops rendered frames. Require the
// actual four-second samples and frame counts before accepting resource data.
func runtimeScenarioChecks(scene string, samples []runtimeSample) (map[string]any, map[string]any) {
	checks := map[string]any{"passed": false, "minimum_drawn_frames": 220}
	var waveChecks map[string]any
	names := [4]string{"collapsed-start", "collapsed-end", "expanded-start", "expanded-end"}
	if scene == "overview" {
		names = [4]string{"overview-idle-start", "overview-idle-end", "overview-thinking-start", "overview-thinking-end"}
		waveChecks = map[string]any{"passed": false}
	}
	if len(samples) < 4 || (scene == "overview" && len(samples) != 4) {
		checks["failure"] = "missing or unexpected scenario samples"
		return checks, waveChecks
	}
	for i, name := range names {
		if samples[i].Name != name {
			checks["failure"] = "scenario samples are missing or out of order"
			return checks, waveChecks
		}
	}
	first := samples[1].Frames - samples[0].Frames
	second := samples[3].Frames - samples[2].Frames
	firstSeconds := samples[1].At - samples[0].At
	secondSeconds := samples[3].At - samples[2].At
	checks["first_elapsed_seconds"], checks["second_elapsed_seconds"] = firstSeconds, secondSeconds
	valid := first >= 220 && second >= 220 && firstSeconds >= 3.8 && firstSeconds <= 4.25 && secondSeconds >= 3.8 && secondSeconds <= 4.25
	if scene != "overview" {
		checks["collapsed_drawn_frames"], checks["expanded_drawn_frames"] = first, second
		checks["passed"] = valid
		return checks, nil
	}
	idle := samples[1].HeroWaveBuilds - samples[0].HeroWaveBuilds
	thinking := samples[3].HeroWaveBuilds - samples[2].HeroWaveBuilds
	clock := samples[3].HeroWaveClock - samples[2].HeroWaveClock
	checks["idle_drawn_frames"], checks["thinking_drawn_frames"] = first, second
	checks["paused_wave_draws"], checks["thinking_wave_draws"], checks["thinking_clock_seconds"] = idle, thinking, clock
	checks["passed"] = valid && idle == 0 && thinking >= second-1 && thinking <= second+1 && clock > 3.8 && samples[3].ConnectionWavesRunning && !samples[3].HeroWaveBaked
	raster := samples[3].WaveRasterBuilds - samples[2].WaveRasterBuilds
	masks := samples[3].WaveMaskBuilds - samples[2].WaveMaskBuilds
	compositions := samples[3].WaveCompositions - samples[2].WaveCompositions
	waveChecks["thinking_raster_builds"], waveChecks["thinking_mask_builds"], waveChecks["thinking_compositions"] = raster, masks, compositions
	waveChecks["passed"] = valid && raster == 0 && masks == 0 && compositions >= second-1 && compositions <= second+1
	return checks, waveChecks
}
