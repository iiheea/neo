package rainui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hajimehoshi/ebiten/v2"
)

type operationDrawSample struct {
	Name              string
	Draws, BaseBuilds int
	PageBuilds        int
	Seconds           float64
	PixelChanged      bool
	IntervalsMS       []float64 `json:",omitempty"`
}

// Opt-in GPU diagnostic. It calls the production Update/Draw with check=nil,
// no pointer events, no worker progress, and no screenshot-triggered redraw.
// Pixel readback is a separate process/run and is never used for frame timing.
type operationDrawDiagnostic struct {
	*Game
	stage, ticks, category            int
	firstFrames, firstBase, firstPage int
	start, lastDraw                   time.Time
	intervals                         []float64
	firstPixels, lastPixels           []byte
	pixels                            bool
	samples                           []operationDrawSample
	window                            any
	err                               error
}

var operationDrawStages = []string{"checking", "working", "downloading", "pausing", "ended", "other-category", "suspended", "restored"}

func (v *operationDrawDiagnostic) applyStage() {
	g := v.Game
	g.testSuspended = false
	g.settingsCategory = v.category
	s := g.operation("up-xray")
	*s = operationState{phase: "downloading", percent: 1, hasPercent: true}
	switch operationDrawStages[v.stage] {
	case "checking", "working", "downloading", "pausing":
		s.phase = operationDrawStages[v.stage]
	case "ended":
		s.phase = "idle"
	case "other-category":
		g.settingsCategory = 0
	case "suspended":
		g.testSuspended = true
	}
	g.dirty = true
	v.ticks = 0
	v.lastDraw = time.Time{}
	v.intervals, v.firstPixels, v.lastPixels = nil, nil, nil
}

func (v *operationDrawDiagnostic) Update() error {
	if err := v.Game.Update(); err != nil {
		return err
	}
	v.ticks++
	if v.ticks == 120 {
		if v.window == nil {
			v.window = automatedWindowEvidence()
		}
		v.firstFrames, v.firstBase, v.firstPage = v.frames, v.baseBuilds, v.pageContentBuilds
		v.start, v.lastDraw = time.Now(), time.Time{}
	}
	if v.ticks < 360 {
		return nil
	}
	name := operationDrawStages[v.stage]
	s := operationDrawSample{Name: name, Draws: v.frames - v.firstFrames, BaseBuilds: v.baseBuilds - v.firstBase, PageBuilds: v.pageContentBuilds - v.firstPage,
		Seconds: time.Since(v.start).Seconds(), IntervalsMS: v.intervals,
		PixelChanged: len(v.firstPixels) > 0 && len(v.lastPixels) > 0 && !bytes.Equal(v.firstPixels, v.lastPixels)}
	v.samples = append(v.samples, s)
	active := name == "checking" || name == "working" || name == "downloading" || name == "pausing" || name == "restored"
	if active && s.Draws < 220 {
		v.err = fmt.Errorf("%s: only %d actual draws in 240 ticks", name, s.Draws)
	}
	if !active && s.Draws > 2 {
		v.err = fmt.Errorf("%s: stationary/suspended page drew %d times", name, s.Draws)
	}
	if s.BaseBuilds != 0 || s.PageBuilds != 0 {
		v.err = fmt.Errorf("%s: static settings rebuilt base=%d page=%d", name, s.BaseBuilds, s.PageBuilds)
	}
	if v.pixels && active && !s.PixelChanged {
		v.err = fmt.Errorf("%s: orb pixels did not change", name)
	}
	v.stage++
	if v.stage == len(operationDrawStages) {
		return ebiten.Termination
	}
	v.applyStage()
	return nil
}

func (v *operationDrawDiagnostic) Draw(screen *ebiten.Image) {
	before := v.frames
	v.Game.Draw(screen)
	if before == v.frames || v.ticks < 120 {
		return
	}
	if !v.pixels {
		now := time.Now()
		if !v.lastDraw.IsZero() {
			v.intervals = append(v.intervals, float64(now.Sub(v.lastDraw))/float64(time.Millisecond))
		}
		v.lastDraw = now
		return
	}
	first := v.ticks >= 180 && len(v.firstPixels) == 0
	last := v.ticks >= 300 && len(v.lastPixels) == 0
	if !first && !last {
		return
	}
	orb, visible := v.visibleOperationOrb(v.operation("up-xray"))
	if !visible {
		return
	}
	bounds := pixelBounds(orb, v.scale).Intersect(screen.Bounds())
	if bounds.Empty() {
		return
	}
	pixels := make([]byte, bounds.Dx()*bounds.Dy()*4)
	screen.SubImage(bounds).(*ebiten.Image).ReadPixels(pixels)
	if first {
		v.firstPixels = pixels
	} else {
		v.lastPixels = pixels
	}
}

func TestHiddenStationaryOperationDrawLoop(t *testing.T) {
	out := os.Getenv("RAIN_OPERATION_DRAW_CHECK_OUTPUT")
	if out == "" {
		t.Skip("requires an explicit isolated hidden GPU diagnostic output directory")
	}
	ebiten.SetWindowSize(1280, 800)
	ebiten.SetWindowDecorated(false)
	ebiten.SetWindowMousePassthrough(true)
	ebiten.SetScreenClearedEveryFrame(false)
	ebiten.SetRunnableOnUnfocused(true)
	ebiten.SetTPS(60)
	hideAutomatedWindow()
	g, err := New(t.TempDir(), Options{Measure: true})
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	g.measure, g.check = nil, nil
	g.setPage(4)
	category := -1
	for i, group := range sourceSettings() {
		for _, item := range group.Items {
			if item.Key == "up-xray" {
				category = i
			}
		}
	}
	if category <= 0 {
		t.Fatal("kernel category missing")
	}
	v := &operationDrawDiagnostic{Game: g, category: category, pixels: os.Getenv("RAIN_OPERATION_PIXEL_CHECK") == "1"}
	v.applyStage()
	err = ebiten.RunGameWithOptions(v, &ebiten.RunGameOptions{ScreenTransparent: true, GraphicsLibrary: ebiten.GraphicsLibraryVulkan, InitUnfocused: true, SkipTaskbar: true})
	report := map[string]any{"samples": v.samples, "pixel_readback": v.pixels, "pointer_events": false, "check_bypass": false,
		"network_requests": false, "scripted_suspend": true, "native_minimize_restore_tested": false,
		"window": v.window, "scope": "Real application draw loop in a permanently hidden window, not compositor presentation timing"}
	if v.err != nil {
		report["failure"] = v.err.Error()
	}
	if err != nil {
		report["run_error"] = err.Error()
	}
	if err := os.MkdirAll(out, 0700); err != nil {
		t.Fatal(err)
	}
	b, errJSON := json.MarshalIndent(report, "", "  ")
	if errJSON != nil {
		t.Fatal(errJSON)
	}
	if errWrite := os.WriteFile(filepath.Join(out, "operation-draw-report.json"), b, 0600); errWrite != nil {
		t.Fatal(errWrite)
	}
	if err != nil {
		t.Fatal(err)
	}
	if v.err != nil {
		t.Fatal(v.err)
	}
	if len(v.samples) != len(operationDrawStages) {
		t.Fatal("incomplete actual draw-loop samples")
	}
	for _, s := range v.samples {
		t.Logf("%s: draws=%d base-builds=%d page-builds=%d seconds=%.3f pixel-changed=%v", s.Name, s.Draws, s.BaseBuilds, s.PageBuilds, s.Seconds, s.PixelChanged)
	}
}
