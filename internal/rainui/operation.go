package rainui

import (
	"fmt"
	"github.com/hajimehoshi/ebiten/v2"
	"image/color"
	"math"
	"regexp"
	"strings"
)

// Source: tools/operation-ui/src/operation-feedback.js. UI state is independent
// of the network. A preview never represents a simulated result as real.
type operationState struct {
	phase, message                            string
	started                                   float64
	until                                     float64
	result                                    float64
	opacity, fromHeight, fromOpacity, elapsed float64
	resultShown                               bool
	bounds                                    rect
	buttonBounds, clip                        rect
	percent                                   int
	hasPercent, installing                    bool
	resume                                    bool
	previewDeadline, resultStarted            float64
	seenBuild                                 int
}

func (g *Game) operation(id string) *operationState {
	if g.operations == nil {
		g.operations = map[string]*operationState{}
	}
	s := g.operations[id]
	if s == nil {
		s = &operationState{}
		g.operations[id] = s
	}
	return s
}
func (s *operationState) busy() bool {
	return s.phase == "checking" || s.phase == "working" || s.phase == "downloading" || s.phase == "pausing"
}
func (g *Game) beginOperation(id string) {
	if g.operation(id).phase == "downloading" {
		g.pauseMaintenance(id)
		return
	}
	for _, s := range g.operations {
		if s.busy() {
			return
		}
	}
	s := g.operation(id)
	available := s.phase == "available" || s.phase == "ready" || s.resume
	s.phase = "working"
	if id == "app-update" || id == "up-xray" || id == "up-sing" || id == "up-mihomo" {
		s.phase = "checking"
	}
	if available {
		s.phase = "downloading"
	}
	s.started = g.clock
	s.previewDeadline = 0
	if g.options.Preview || g.options.Check {
		s.previewDeadline = g.clock + 1.2
	}
	s.message = ""
	s.result = 0
	s.opacity, s.resultShown = 0, false
	if !s.resume {
		s.hasPercent = false
	}
	s.installing = false
	g.dirty = true
	if !g.options.Preview && !g.options.Check {
		if id == "diagnostics" {
			g.startDiagnostics()
		} else {
			g.startMaintenance(id, available)
		}
	}
}

// Presentation receives outcomes from its caller. It never infers success from
// elapsed time, a progress message, or a button animation.
func (g *Game) finishOperation(id, phase, message string) {
	s := g.operation(id)
	s.phase, s.message, s.previewDeadline = phase, message, 0
	s.resultStarted, s.elapsed = g.clock, 0
	s.fromHeight, s.fromOpacity = s.result, s.opacity
	s.resultShown = false
	if phase == "error" {
		s.until = g.clock + 6
	} else {
		s.result, s.opacity = 1, 0
	}
	g.dirty = true
}

var operationPercent = regexp.MustCompile(`(\d+(?:\.\d+)?)\s*%`)

func (g *Game) operationProgress(id, message string) {
	s := g.operation(id)
	if s.phase != "downloading" {
		return
	}
	s.message = message
	s.installing = false
	for _, word := range []string{"安装", "校验", "解压", "切换"} {
		s.installing = s.installing || strings.Contains(message, word)
	}
	s.hasPercent = false
	if match := operationPercent.FindStringSubmatch(message); !s.installing && len(match) > 1 {
		var value float64
		if _, err := fmt.Sscan(match[1], &value); err == nil {
			s.percent, s.hasPercent = int(math.Round(clamp(value, 0, 100))), true
		}
	}
	g.dirty = true
}

func (s *operationState) label(title string) string {
	switch s.phase {
	case "checking":
		return "检查中"
	case "working":
		return "处理中"
	case "downloading":
		if s.hasPercent {
			return fmt.Sprintf("%d%% · 暂停", s.percent)
		}
		if s.installing {
			return "安装中"
		}
		return "暂停下载"
	case "pausing":
		return "暂停中"
	case "paused":
		if s.hasPercent {
			return fmt.Sprintf("继续 · %d%%", s.percent)
		}
		return "继续下载"
	case "available":
		return "下载并安装"
	case "ready":
		return "安装更新"
	case "error":
		if s.resume {
			return "继续下载"
		}
		return "重试"
	default:
		return title
	}
}

func (s *operationState) stepResult(now, dt float64, held bool) bool {
	if s.message == "" {
		changed := s.result != 0 || s.opacity != 0
		s.result, s.opacity = 0, 0
		return changed
	}
	before, beforeOpacity := s.result, s.opacity
	if s.phase != "error" {
		s.result = 1
		s.opacity = cssEase(clamp((now-s.resultStarted)/.22, 0, 1))
		return before != s.result || beforeOpacity != s.opacity
	}
	shown := now < s.until || held
	if shown != s.resultShown {
		s.resultShown = shown
		s.fromHeight, s.fromOpacity, s.elapsed = s.result, s.opacity, 0
	}
	s.elapsed += dt
	if shown {
		s.result = mix(s.fromHeight, 1, resultEase(s.elapsed/.22))
		s.opacity = mix(s.fromOpacity, 1, resultEase((s.elapsed-.22)/.18))
	} else {
		s.opacity = mix(s.fromOpacity, 0, resultEase(s.elapsed/.18))
		s.result = mix(s.fromHeight, 0, resultEase((s.elapsed-.18)/.22))
	}
	return before != s.result || beforeOpacity != s.opacity
}

func (g *Game) stepOperations(dt float64) {
	for id, s := range g.operations {
		if s.busy() && s.previewDeadline > 0 && g.clock >= s.previewDeadline {
			g.finishOperation(id, "error", "界面预览未执行此操作")
		}
		visible := g.page == 4 && s.seenBuild == g.baseBuilds
		held := visible && ((g.pointerActive && s.bounds.contains(g.mouseX, g.mouseY)) || g.keyboardFocus == "operation"+id)
		if s.stepResult(g.clock, dt, held) {
			if g.page == 4 {
				g.dirty = true
			}
		}
	}
}
func (g *Game) operationResult(id string, width float64) ([]string, float64, float64) {
	s := g.operation(id)
	if s.message == "" {
		return nil, 0, 0
	}
	message := s.message
	if s.phase == "error" {
		message = errorSummary(message)
	}
	lines := g.wrap(message, 12, max(1, width-10))
	full := float64(len(lines))*14.5 + 5
	return lines, full * s.result, s.opacity
}

func operationResultColors(phase string) (color.NRGBA, color.NRGBA) {
	ink := color.NRGBA{160, 169, 182, 255}
	dot := ink
	switch phase {
	case "error":
		ink, dot = color.NRGBA{227, 161, 161, 255}, color.NRGBA{239, 133, 133, 255}
	case "latest", "available", "done":
		dot = color.NRGBA{117, 217, 175, 255}
	}
	return ink, dot
}

// CSS ease used by the source's success-result keyframe.
func cssEase(t float64) float64 {
	if t <= 0 {
		return 0
	}
	if t >= 1 {
		return 1
	}
	lo, hi := 0.0, 1.0
	for range 18 {
		u := (lo + hi) / 2
		x := 3*(1-u)*(1-u)*u*.25 + 3*(1-u)*u*u*.25 + u*u*u
		if x < t {
			lo = u
		} else {
			hi = u
		}
	}
	u := (lo + hi) / 2
	return 3*(1-u)*(1-u)*u*.1 + 3*(1-u)*u*u + u*u*u
}

// Source's cubic-bezier(.2,.8,.2,1); reversal starts at the displayed values.
func resultEase(t float64) float64 {
	if t <= 0 {
		return 0
	}
	if t >= 1 {
		return 1
	}
	lo, hi := 0.0, 1.0
	for range 18 {
		u := (lo + hi) / 2
		x := 3*(1-u)*(1-u)*u*.2 + 3*(1-u)*u*u*.2 + u*u*u
		if x < t {
			lo = u
		} else {
			hi = u
		}
	}
	u := (lo + hi) / 2
	return 3*(1-u)*(1-u)*u*.8 + 3*(1-u)*u*u + u*u*u
}
func (g *Game) drawOperationButton(dst *ebiten.Image, id, title string, r rect) {
	s := g.operation(id)
	s.bounds, s.buttonBounds, s.clip, s.seenBuild = r, r, g.hitClip, g.baseBuilds
	label := s.label(title)
	m := g.control("operation" + id)
	rim := .13
	ink := color.NRGBA{233, 237, 242, 255}
	locked := false
	for _, other := range g.operations {
		if other != s && other.busy() {
			locked = true
			break
		}
	}
	if locked {
		ink.A = uint8(float64(ink.A) * .63)
	}
	if s.phase == "error" && !locked {
		rim = .25
		ink = color.NRGBA{240, 209, 209, 255}
	}
	tint := []float32{1, 1, 1, float32(mix(.055, .095, m.hover))}
	border := []float32{1, 1, 1, float32(mix(rim, .25, m.hover))}
	if s.busy() {
		tint[3] = .045
		border[3] = .15
	}
	if s.phase == "error" && !locked {
		border = []float32{248.0 / 255, 113.0 / 255, 113.0 / 255, .25}
	}
	if locked {
		tint[3] *= .63
		border[3] *= .63
	}
	interactive := !locked && (!s.busy() || s.phase == "downloading" && !s.installing)
	visual := r
	if interactive {
		visual = scaleRect(r, 1-.05*m.press, 1-.05*m.press)
	}
	g.subscriptionPanel(dst, visual, visual.h/2, tint, border)
	if s.busy() {
		g.centerWeight(dst, label, rect{r.x + 32, r.y, r.w - 38, r.h}, 13, 560, ink)
	} else {
		g.centerWeight(dst, label, visual, 13, 560, ink)
	}
	if interactive {
		g.addHit("operation"+id, r, func() {
			if id == "reset-def" {
				g.openModal("resetSettings", "")
			} else {
				g.beginOperation(id)
			}
		})
	}
}

// Busy particles are a small dynamic pass. Their time never invalidates the
// cached settings text, card surfaces or switch backdrops.
func (g *Game) visibleOperationOrb(s *operationState) (rect, bool) {
	if g.page != 4 || s == nil || !s.busy() || s.seenBuild != g.baseBuilds {
		return rect{}, false
	}
	r := s.buttonBounds
	if r.w <= 0 || r.h <= 0 {
		return rect{}, false
	}
	orb := rect{r.x + 7, r.y + (r.h-20)/2, 20, 20}
	view := g.content
	if s.clip.w > 0 {
		x, y := max(view.x, s.clip.x), max(view.y, s.clip.y)
		view = rect{x, y, min(view.x+view.w, s.clip.x+s.clip.w) - x, min(view.y+view.h, s.clip.y+s.clip.h) - y}
	}
	return orb, view.w > 0 && view.h > 0 && orb.intersects(view)
}

func (g *Game) drawSettingsOperations(dst *ebiten.Image) {
	for _, s := range g.operations {
		orb, visible := g.visibleOperationOrb(s)
		if !visible {
			continue
		}
		layer := dst
		if s.clip.w > 0 {
			layer = g.clip(dst, s.clip)
		}
		g.drawOperationOrb(layer, orb, s.phase)
	}
}
