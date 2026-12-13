package rainui

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/hajimehoshi/ebiten/v2"
	"rain/internal/platform"
)

// This check renders the real Rain pages and submits their screen image through
// the native shared presenter while the HWND remains hidden. It performs no
// capture or readback itself. The original color sampler remains independently
// counted. No desktop-composition or pixel-fidelity claim is made here.
type presentationCheck struct {
	start       time.Time
	stage       int
	stageFrames int
	stageStart  time.Time
	samples     []presentationSample
	failures    []string
	complete    bool
}

type presentationSample struct {
	Name                    string                        `json:"name"`
	Frames                  int                           `json:"drawn_frames"`
	Seconds                 float64                       `json:"seconds"`
	Window                  platform.AutomatedWindowState `json:"window"`
	Driver                  map[string]any                `json:"vulkan"`
	Usage                   platform.Usage                `json:"process"`
	MaterialSampleReadbacks uint64                        `json:"material_sample_readbacks"`
}

func newPresentationCheck(g *Game) *presentationCheck {
	p := &presentationCheck{start: time.Now()}
	p.stageStart = p.start
	if err := g.controller.PreviewState(isolatedVisualState(false)); err != nil {
		p.failures = append(p.failures, err.Error())
	}
	g.controller.Poll()
	g.view = g.controller.View()
	return p
}

var presentationStages = [...]string{
	"overview", "orb-thinking", "nodes", "subscriptions-collapsed",
	"subscriptions-expanded", "settings", "logs", "without-wallpaper",
	"small-subscriptions", "wide-overview",
}

func (p *presentationCheck) update(g *Game) error {
	if time.Since(p.start) > 45*time.Second {
		return fmt.Errorf("hidden presentation check timed out at stage %d", p.stage)
	}
	// A static page correctly stops repainting. Require a real changed frame
	// and a settled stage, rather than demanding unnecessary redraws.
	if g.frames <= p.stageFrames || time.Since(p.stageStart) < 1250*time.Millisecond {
		return nil
	}
	window, err := platform.AutomatedWindowStateNow()
	if err != nil {
		return err
	}
	driver := ebiten.ReadVulkanDebugInfo()
	if err = validatePresentationSample(driver, p.lastPresents()); err != nil {
		return err
	}
	if driver["image_readbacks"] != g.metalSampleReadbacks || driver["image_readback_bytes"] != g.metalSampleReadbacks*96*96*4 {
		return fmt.Errorf("unexpected image readback beyond the original 96x96 metal color sampling: material=%d driver=%v", g.metalSampleReadbacks, driver)
	}
	if driver["shared_width"] != uint64(window.Right-window.Left) || driver["shared_height"] != uint64(window.Bottom-window.Top) {
		return fmt.Errorf("shared texture does not match the actual window after resize: driver=%v window=%+v", driver, window)
	}
	p.samples = append(p.samples, presentationSample{
		Name: presentationStages[p.stage], Frames: g.frames,
		Seconds: time.Since(p.start).Seconds(), Window: window,
		Driver: driver, Usage: platform.UsageNow(), MaterialSampleReadbacks: g.metalSampleReadbacks,
	})
	p.stage++
	p.stageFrames = g.frames
	p.stageStart = time.Now()
	if p.stage == len(presentationStages) {
		p.complete = true
		g.quit = true
		return nil
	}
	switch p.stage {
	case 1:
		g.orb.set("thinking")
	case 2:
		g.setPage(1)
	case 3:
		g.setPage(2)
	case 4:
		g.toggleSubscription("preview-a")
	case 5:
		g.setPage(4)
	case 6:
		g.setPage(3)
	case 7:
		g.removeWallpaper()
		g.setPage(0)
	case 8:
		ebiten.SetWindowSize(900, 600)
		g.setPage(2)
	case 9:
		ebiten.SetWindowSize(1280, 800)
		g.setPage(0)
	}
	return nil
}

func (p *presentationCheck) lastPresents() uint64 {
	if len(p.samples) == 0 {
		return 0
	}
	return p.samples[len(p.samples)-1].Driver["gpu_shared_presents"].(uint64)
}

func validatePresentationSample(driver map[string]any, previous uint64) error {
	if driver["active"] != true || driver["hidden_present_test_enabled"] != true || driver["opengl_fallback"] != false {
		return fmt.Errorf("native hidden presentation is inactive: %v", driver)
	}
	presents, ok := driver["gpu_shared_presents"].(uint64)
	if !ok || presents <= previous {
		return fmt.Errorf("real Rain frames did not reach shared presentation: got %v, previous %d", driver["gpu_shared_presents"], previous)
	}
	if driver["presentation_readbacks"] != uint64(0) || driver["layered_presents"] != uint64(0) {
		return fmt.Errorf("unexpected presentation readback or layered presentation: %v", driver)
	}
	if driver["shared_width"] == uint64(0) || driver["shared_height"] == uint64(0) {
		return fmt.Errorf("shared presentation texture has no extent")
	}
	return nil
}

func (p *presentationCheck) finish(g *Game, runErr error) error {
	if runErr != nil {
		p.failures = append(p.failures, runErr.Error())
	}
	if !p.complete || len(p.samples) != len(presentationStages) {
		p.failures = append(p.failures, "hidden presentation did not complete all real page stages")
	}
	finalDriver := ebiten.ReadVulkanDebugInfo()
	if finalDriver["closed"] != true || finalDriver["resources_released"] != true {
		p.failures = append(p.failures, "native Vulkan driver resources were not released before window teardown")
	}
	identity, identityErr := checkExecutableIdentity()
	if identityErr != nil {
		p.failures = append(p.failures, identityErr.Error())
	}
	dir := g.options.CaptureDir
	if dir == "" {
		dir = filepath.Join(g.dir, "presentation-check")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return errors.Join(runErr, err)
	}
	report := map[string]any{
		"passed": len(p.failures) == 0, "failures": p.failures, "samples": p.samples,
		"frames": g.frames, "time": time.Now().Format(time.RFC3339),
		"actual_executable": identity,
		"vulkan":            finalDriver, "screenshots": false,
		"production_data_used": false, "network_used": false, "state_saved": false,
		"desktop_composition_acceptance": false, "original_pixel_acceptance": false,
		"low_resource_acceptance": false,
		"scope":                   "Real Rain Draw -> screen framebuffer -> Vulkan shared GPU texture -> DXGI Present with permanently hidden HWND. Presentation does no CPU image readback; original 96x96 metal color sampling is counted separately. Hidden submission does not prove desktop transparency or compositor presentation.",
	}
	data, err := json.MarshalIndent(report, "", "  ")
	if err == nil {
		err = os.WriteFile(filepath.Join(dir, "report.json"), data, 0600)
	}
	if len(p.failures) > 0 {
		err = errors.Join(err, errors.New(p.failures[0]))
	}
	return err
}
