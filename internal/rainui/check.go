package rainui

import (
	"encoding/json"
	"fmt"
	"github.com/hajimehoshi/ebiten/v2"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"rain/internal/client"
	"rain/internal/model"
	"rain/internal/platform"
	"time"
)

type checkStep struct {
	at     float64
	name   string
	action func(*Game)
}
type visualCheck struct {
	start               time.Time
	steps               []checkStep
	index               int
	stepReady           float64
	pending             string
	captureAfter        float64
	captures            []string
	failures            []string
	samples             map[string]platform.Usage
	cardWallpaper       []byte
	firstCollapsed      []byte
	lastCollapsed       []byte
	firstExpanded       []byte
	secondExpanded      []byte
	disclosureTrace     []disclosureFrame
	disclosureLast      time.Time
	disclosurePanels    [2]rect
	disclosurePanelSet  bool
	memoryEvidence      []map[string]any
	resourceEvidence    []map[string]any
	geometryEvidence    []map[string]any
	geometryRects       map[string][]geometryBox
	geometryWidth       int
	connectivityLayouts map[float64]dashboardLayout
	usageStatus         *client.View
	feedbackFixture     map[string]client.SubscriptionResult
	telemetryFixture    *client.View
	telemetryEvidence   []map[string]any
}

func newVisualCheck(g *Game) *visualCheck {
	v := &visualCheck{start: time.Now(), samples: map[string]platform.Usage{}}
	v.steps = []checkStep{
		{1, "00-overview", nil},
		{2, "01-orb-thinking", func(g *Game) { g.orb.set("thinking") }},
		{3.3, "02-orb-success", func(g *Game) { g.orb.set("done"); g.effectUntil = g.clock + 2 }},
		{4.5, "03-nodes-long-name", func(g *Game) { g.setPage(1) }},
		{5.5, "04-subscriptions-collapsed-a", func(g *Game) { g.setPage(2) }},
		{6.3, "05-subscriptions-collapsed-b", nil},
		{6.6, "", func(g *Game) { g.scene("preview-a").to(1); g.dirty = true }},
		{7.4, "06-subscriptions-expanded-a", nil},
		{8.2, "07-subscriptions-expanded-b", nil},
		{8.5, "", func(g *Game) { g.scene("preview-a").to(0); g.dirty = true }},
		{8.7, "", func(g *Game) { g.scene("preview-a").to(1); g.dirty = true }},
		{9.4, "08-subscriptions-reversed", nil},
		{10, "08a-subscription-actions", func(g *Game) { g.scrollSubscriptionsToEnd() }},
		{11, "09-settings", func(g *Game) { g.setPage(4) }},
		{12, "10-dialog", func(g *Game) { g.openModal("subscription", "") }},
		{13, "11-logs", func(g *Game) { g.controller.CloseModal(); g.setPage(3) }},
		{14, "", func(g *Game) { ebiten.SetWindowSize(900, 600); g.setPage(2); g.scroll[2] = 0 }},
		{15, "12-small-subscriptions", nil},
		{16, "", func(g *Game) { v.samples["before_minimize"] = platform.UsageNow(); g.minimizeWindow() }},
		{17.5, "", func(g *Game) { v.samples["minimized"] = platform.UsageNow(); g.restoreWindow(); g.dirty = true }},
		{19, "13-resumed", nil},
		{20, "14-small-nodes", func(g *Game) { g.setPage(1) }},
		{21, "15-small-settings", func(g *Game) { g.setPage(4) }},
		{22, "16-without-wallpaper", func(g *Game) { g.removeWallpaper(); g.dirty = true }},
		{23, "", func(g *Game) {
			for i := range 5 {
				g.setPage(i)
			}
			v.samples["after_navigation"] = platform.UsageNow()
		}},
		{24, "", func(g *Game) { g.check.finish(g) }},
	}
	if err := g.controller.PreviewState(isolatedVisualState(true)); err != nil {
		v.failures = append(v.failures, err.Error())
	}
	g.controller.Poll()
	g.view = g.controller.View()
	v.samples["start"] = platform.UsageNow()
	return v
}

// The stress fixture belongs to automated checks. Interactive previews use
// ordinary display names, while still using reserved, non-routable addresses.
func isolatedVisualState(stress bool) model.State {
	s := model.Default()
	s.Subscriptions = []model.Subscription{{ID: "preview-a", Name: "Rain · Tokyo", URL: "https://example.invalid/tokyo", UpdatedAt: time.Now().Add(-time.Hour)}, {ID: "preview-b", Name: "Rain · Seattle", URL: "https://example.invalid/seattle", UpdatedAt: time.Now().Add(-3 * time.Hour)}}
	for i := range 9 {
		name := fmt.Sprintf("东京 · %02d", i+1)
		if stress && i == 0 {
			name = "这是一个用于验证中文和very-long-node-name布局的长节点名称，完整内容应在右侧自然换行"
		}
		sub := "preview-a"
		if i > 3 {
			sub = "preview-b"
		}
		s.Nodes = append(s.Nodes, model.Node{Name: name, Protocol: "vless", Server: "192.0.2.1", Port: 443, UUID: fmt.Sprintf("00000000-0000-4000-8000-%012d", i+1), SubscriptionID: sub, Network: "tcp", Security: "tls", SNI: "example.invalid"})
	}
	return s
}

func (v *visualCheck) subscriptionSteps(g *Game) {
	g.setPage(2)
	v.steps = []checkStep{
		{.7, "04-subscriptions-collapsed-a", nil},
		{1, "05-subscriptions-collapsed-b", nil},
		{1.2, "", func(g *Game) { g.toggleSubscription("preview-a") }},
		{1.9, "06-subscriptions-expanded-a", nil},
		{2.3, "07-subscriptions-expanded-b", nil},
		{2.5, "", func(g *Game) { g.toggleSubscription("preview-a") }},
		{2.65, "", func(g *Game) { g.toggleSubscription("preview-a") }},
		{3.2, "08-subscriptions-reversed", nil},
		{3.5, "08a-subscription-actions", func(g *Game) { g.scrollSubscriptionsToEnd() }},
		{4, "", func(g *Game) { g.setPage(4) }},
		{4.35, "", func(g *Game) { g.setPage(2); g.scroll[2] = 0 }},
		{4.9, "13-resumed", nil},
		{5.3, "", func(g *Game) { ebiten.SetWindowSize(900, 600); g.dirty = true }},
		{6, "14-small-expanded", nil},
		{6.4, "15-small-actions", func(g *Game) { g.scroll[2] = max(0, g.totalHeight-g.content.h); g.dirty = true }},
		{7, "", func(g *Game) { g.toggleSubscription("preview-a") }},
		{7.7, "16-small-collapsed", nil},
		{8.2, "", func(g *Game) { g.check.finish(g) }},
	}
	v.stepReady = g.clock + v.steps[0].at
}
func (v *visualCheck) update(g *Game, dt float64) error {
	t := time.Since(v.start).Seconds()
	limit := 35.0
	if g.options.MotionCheck || g.options.SubscriptionCheck || g.options.ShellCheck || g.options.TelemetryCheck || g.options.ControlsCheck || g.options.OverlayCheck || g.options.UsageCheck || g.options.DisclosureCheck || g.options.HeroCheck || g.options.MemoryCheck || g.options.ResourceCheck || g.options.ConnectionCheck || g.options.GeometryCheck {
		limit = 90
	}
	// Hidden captures read back four times the pixels at 200% DPI. Allow
	// that bounded work to finish without changing production animation timing.
	if g.options.CheckScale > 1 && !g.options.TimingOnly {
		limit *= g.options.CheckScale * g.options.CheckScale
	}
	if t > limit {
		v.failures = append(v.failures, "自检超时")
		v.finish(g)
		return ebiten.Termination
	}
	// GPU readback can be slower than the gap between scripted steps. Never
	// overwrite a queued capture before Draw has actually produced it.
	if v.pending != "" {
		return nil
	}
	ready := t
	deadline := 0.0
	if v.index < len(v.steps) {
		deadline = v.steps[v.index].at
	}
	if g.options.MotionCheck || g.options.SubscriptionCheck || g.options.ShellCheck || g.options.TelemetryCheck || g.options.ControlsCheck || g.options.OverlayCheck || g.options.UsageCheck || g.options.DisclosureCheck || g.options.HeroCheck || g.options.ResourceCheck || g.options.ConnectionCheck || g.options.GeometryCheck {
		ready, deadline = g.clock, v.stepReady
	}
	if v.index < len(v.steps) && ready >= deadline {
		step := v.steps[v.index]
		v.index++
		if (g.options.MotionCheck || g.options.SubscriptionCheck || g.options.ShellCheck || g.options.TelemetryCheck || g.options.ControlsCheck || g.options.OverlayCheck || g.options.UsageCheck || g.options.DisclosureCheck || g.options.HeroCheck || g.options.ResourceCheck || g.options.ConnectionCheck || g.options.GeometryCheck) && v.index < len(v.steps) {
			v.stepReady = g.clock + v.steps[v.index].at - step.at
		}
		if step.action != nil {
			step.action(g)
		}
		if g.options.TelemetryCheck {
			v.rememberTelemetryFixture(g.view)
		}
		v.pending = step.name
		v.captureAfter = g.clock + .35
		if g.options.ShellCheck && step.name == "shell-node-switch-mid" {
			v.captureAfter = g.clock + .08
		}
		if step.action == nil {
			v.captureAfter = g.clock
		}
		if (g.options.MotionCheck || g.options.UsageCheck || g.options.ConnectionCheck || g.options.GeometryCheck) && step.action != nil {
			v.captureAfter = g.clock + .06
		}
		if g.options.DisclosureCheck && step.action != nil {
			v.captureAfter = g.clock + .08
		}
		if !g.options.ResourceCheck {
			g.dirty = true
		}
	}
	return nil
}
func (v *visualCheck) capture(g *Game, screen *ebiten.Image) {
	if v.pending == "" || g.clock < v.captureAfter {
		return
	}
	if g.options.ConnectivityCheck && g.modalAnim.value != g.modalAnim.target {
		return
	}
	if g.options.GeometryCheck && (g.w != float64(v.geometryWidth) || (g.page == 0 && g.heroBounds.w != func() float64 {
		w := g.content.w - 12
		if g.w > 1160 {
			return (w - 24) / 2
		}
		return w
	}())) {
		return // SetWindowSize is asynchronous; never label the previous viewport as this case.
	}
	if g.options.MemoryCheck && g.pageElapsed < .28 {
		return // Warm-up must not turn a transition frame into review evidence.
	}
	name := v.pending
	if g.options.GlassControlsCheck {
		v.checkGlassControlCapture(g, name)
	}
	v.checkConnectivityCapture(g, name)
	if g.options.TelemetryCheck {
		v.checkTelemetryCapture(g, name)
	}
	if g.options.GeometryCheck {
		v.captureGeometry(g, name)
	}
	if g.options.ConnectionCheck {
		v.checkConnectionCapture(g, name)
	}
	if g.options.DisclosureCheck {
		v.checkDisclosureCapture(g, name)
	}
	if g.options.HeroCheck {
		v.checkHeroCapture(g, name)
	}
	if g.options.MemoryCheck {
		v.checkMemoryCapture(g, name)
	}
	if g.options.UsageCheck {
		v.checkUsageCapture(g, name)
	}
	if g.options.MotionCheck {
		v.checkMotionCapture(g, name)
	}
	v.pending = ""
	if g.options.ShellCheck {
		v.checkShellCapture(g, name)
	}
	if g.options.SubscriptionCheck {
		if name == "06-subscriptions-expanded-a" || name == "07-subscriptions-expanded-b" || name == "08a-subscription-actions" || name == "14-small-expanded" || name == "15-small-actions" {
			if s := g.scene("preview-a"); s.value != 1 || s.target != 1 {
				v.failures = append(v.failures, name+": card not fully expanded")
			}
		}
		if name == "16-small-collapsed" && g.scene("preview-a").value != 0 {
			v.failures = append(v.failures, name+": card not fully collapsed")
		}
	}
	dir := g.options.CaptureDir
	if g.options.TimingOnly {
		v.captures = append(v.captures, name)
		return
	}
	if dir == "" {
		dir = filepath.Join(g.dir, "visual-check")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		v.failures = append(v.failures, err.Error())
		return
	}
	pixels := make([]byte, screen.Bounds().Dx()*screen.Bounds().Dy()*4)
	screen.ReadPixels(pixels)
	path := filepath.Join(dir, name+".png")
	f, err := os.Create(path)
	if err == nil {
		err = png.Encode(f, &image.RGBA{Pix: pixels, Stride: screen.Bounds().Dx() * 4, Rect: screen.Bounds()})
		ce := f.Close()
		if err == nil {
			err = ce
		}
	}
	if err != nil {
		v.failures = append(v.failures, err.Error())
	} else {
		v.captures = append(v.captures, path)
	}
	switch name {
	case "04-subscriptions-collapsed-a":
		v.firstCollapsed = pixels
	case "05-subscriptions-collapsed-b":
		v.lastCollapsed = pixels
	case "06-subscriptions-expanded-a":
		v.firstExpanded = pixels
	case "07-subscriptions-expanded-b":
		v.secondExpanded = pixels
	}
}
func different(a, b []byte) int {
	n := 0
	for i := range min(len(a), len(b)) {
		if a[i] != b[i] {
			n++
		}
	}
	return n
}
func (v *visualCheck) finish(g *Game) {
	identity, identityErr := checkExecutableIdentity()
	if identityErr != nil {
		v.failures = append(v.failures, identityErr.Error())
	}
	collapsed, expanded := different(v.firstCollapsed, v.lastCollapsed), different(v.firstExpanded, v.secondExpanded)
	if collapsed < 100 && !g.options.GlassControlsCheck && !g.options.ThemeCheck && !g.options.TimingOnly && !g.options.HeroCheck && !g.options.MemoryCheck && !g.options.ResourceCheck && !g.options.ConnectionCheck && !g.options.GeometryCheck {
		v.failures = append(v.failures, "收起状态未检测到足够的画面变化")
	}
	if expanded < 100 && !g.options.GlassControlsCheck && !g.options.ThemeCheck && !g.options.TimingOnly && !g.options.HeroCheck && !g.options.MemoryCheck && !g.options.ResourceCheck && !g.options.ConnectionCheck && !g.options.GeometryCheck {
		v.failures = append(v.failures, "展开状态未检测到足够的画面变化")
	}
	expected := 0
	for _, step := range v.steps {
		if step.name != "" {
			expected++
		}
	}
	if len(v.captures) != expected {
		v.failures = append(v.failures, "缺少自检画面")
	}
	dir := g.options.CaptureDir
	if dir == "" {
		dir = filepath.Join(g.dir, "visual-check")
	}
	os.MkdirAll(dir, 0700)
	report := map[string]any{"window": automatedWindowEvidence(), "suspend_resume_kind": "scripted suspend/resume; native minimize/restore not tested in hidden checks", "time": time.Now().Format(time.RFC3339), "passed": len(v.failures) == 0, "failures": v.failures, "captures": v.captures, "frames": g.frames, "collapsed_changed_channels": collapsed, "expanded_changed_channels": expanded, "samples": v.samples, "production_data_used": false, "state_saved": false, "capture_kind": "native GPU render buffer; desktop compositor transparency still requires window capture"}
	report["vulkan"] = ebiten.ReadVulkanDebugInfo()
	report["actual_executable"] = identity
	if g.options.ResourceCheck {
		report["cache_checks"], report["screenshots"] = v.resourceEvidence, false
		report["gpu_readback_for_pixel_parity"] = true
	}
	if g.options.GeometryCheck {
		report["geometry"] = v.geometryEvidence
	}
	if g.options.TelemetryCheck {
		report["telemetry_checks"] = v.telemetryEvidence
	}
	if g.options.MemoryCheck {
		report["memory"] = v.memoryEvidence
		report["memory_metric"] = "resident private working set; MB display divides by 1048576; excludes shared RAM, swapped/committed pages and GPU memory"
	}
	if g.options.HeroCheck {
		report["isolated_states"] = v.resourceEvidence
		report["text_shadow_bytes"], report["text_shadow_entries"], report["text_shadow_builds"] = g.textShadowBytes, len(g.textShadows), g.textShadowBuilds
	}
	if g.options.DisclosureCheck {
		report["transition_trace"] = v.disclosureTrace
		report["modal_layer_builds"] = g.modalLayerBuilds
		report["modal_backdrop_builds"] = g.modalBackdropBuilds
		report["node_layout_builds"] = g.nodeSheetLayoutBuilds
		report["node_content_builds"] = g.nodeSheetContentBuilds
		report["screenshots"] = !g.options.TimingOnly
		report["timing_scope"] = "Hidden draw intervals include screenshot readback; not presentation smoothness measurements"
		if g.options.TimingOnly {
			report["timing_scope"] = "Hidden draw intervals without GPU readback or image encoding; not desktop presentation timestamps"
		}
	}
	b, _ := json.MarshalIndent(report, "", "  ")
	os.WriteFile(filepath.Join(dir, "report.json"), b, 0600)
	g.quit = true
}
