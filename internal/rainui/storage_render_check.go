package rainui

// Development-only whole-page comparison for graphics storage changes. The
// production Draw path is used at fixed clocks and fixture values; no controller
// Update, real accounts, network requests or process-memory results are involved.
import (
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"image"
	"math"
	"os"
	"path/filepath"
	"rain/internal/kernel"
	"rain/internal/platform"
	"time"

	"github.com/hajimehoshi/ebiten/v2"
)

type storageRenderCase struct {
	Name          string `json:"name"`
	Width, Height int
	DPR           float64
	Page          int
	Progress      float64
	Overlay       string
	Thinking      bool
}

type storageRenderCheck struct {
	window any
	g      *Game
	out    string
	cases  []storageRenderCase
	index  int
	err    error
	report []map[string]any
}

// CheckStorageFrames checks candidate-vs-baseline equivalence. Its output is
// deliberately not labelled an original-Rain visual acceptance result.
func CheckStorageFrames(out, appearanceDir string) error {
	if err := os.MkdirAll(out, 0700); err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "RainGo-storage-check-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	g, err := New(dir, Options{Check: true, AppearanceDir: appearanceDir})
	if err != nil {
		return err
	}
	defer g.Close()
	g.check = nil
	g.view.Memory = platform.MemorySample{}
	g.view.Logs, g.view.LogVersion = nil, 0
	g.view.Notice, g.view.NoticeUntil = "", time.Time{}
	for i := range g.view.State.Subscriptions {
		g.view.State.Subscriptions[i].UpdatedAt = time.Time{}
	}
	for i := range g.view.State.Nodes {
		g.view.State.Nodes[i].Name = fmt.Sprintf("东京 · %02d", i+1)
	}
	v := &storageRenderCheck{g: g, out: out}
	for _, dpr := range []float64{1, 1.25, 1.5, 2} {
		for _, width := range []int{1280, 900} {
			for _, scene := range []storageRenderCase{
				{Name: "overview", Page: 0},
				{Name: "thinking", Page: 0, Thinking: true},
				{Name: "nodes", Page: 1},
				{Name: "subscriptions-closed", Page: 2},
				{Name: "subscriptions-middle", Page: 2, Progress: .47},
				{Name: "subscriptions-open", Page: 2, Progress: 1},
				{Name: "settings", Page: 4},
				{Name: "card-blur", Page: 4, Overlay: "card-blur"},
				{Name: "wallpaper", Page: 4, Overlay: "wallpaper"},
				{Name: "ports", Page: 4, Overlay: "ports"},
			} {
				scene.Width, scene.Height, scene.DPR = width, 800, dpr
				if width == 900 {
					scene.Height = 600
				}
				scene.Name = fmt.Sprintf("%s-%d-%g", scene.Name, width, dpr)
				v.cases = append(v.cases, scene)
			}
		}
	}
	ebiten.SetWindowSize(512, 512)
	ebiten.SetWindowDecorated(false)
	hideAutomatedWindow()
	ebiten.SetRunnableOnUnfocused(true)
	ebiten.SetWindowMousePassthrough(true)
	if err = ebiten.RunGameWithOptions(v, &ebiten.RunGameOptions{ScreenTransparent: true, GraphicsLibrary: ebiten.GraphicsLibraryVulkan, InitUnfocused: true, SkipTaskbar: true}); err != nil {
		return err
	}
	if v.err != nil {
		return v.err
	}
	report := map[string]any{"vulkan": ebiten.ReadVulkanDebugInfo(), "cases": v.report, "window": v.window, "engine_draw_calls": 1, "production_account_data_used": false, "scope": "Fixed-fixture whole production Draw outputs replayed inside one engine frame to hold atlas migration time fixed; not original Rain acceptance, continuous playback or performance measurement"}
	b, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(out, "storage-frames.json"), b, 0600)
}

func (v *storageRenderCheck) Layout(w, h int) (int, int) { return 512, 512 }
func (v *storageRenderCheck) Update() error {
	if v.err != nil || v.index >= len(v.cases) {
		return ebiten.Termination
	}
	return nil
}
func (v *storageRenderCheck) Draw(screen *ebiten.Image) {
	if v.window == nil {
		v.window = automatedWindowEvidence()
	}
	// Atlas migration is driven by engine frames, rather than the isolated
	// fixture clock. Replay in one engine frame so a slower readback/compression
	// cannot change the allocation history being compared between processes.
	for v.err == nil && v.index < len(v.cases) {
		v.drawCase()
	}
}

func (v *storageRenderCheck) drawCase() {
	if v.err != nil || v.index >= len(v.cases) {
		return
	}
	c, g := v.cases[v.index], v.g
	g.setPage(c.Page)
	g.w, g.h, g.scale = float64(c.Width), float64(c.Height), c.DPR
	g.clock, g.pageElapsed = 3, 1
	g.navAt, g.navTarget, g.navElapsed = float64(c.Page), float64(c.Page), 1
	g.scroll = [5]float64{}
	g.subscriptionListScroll, g.recordScroll = 0, 0
	g.settingsCategory, g.settingsPosition, g.settingsTarget, g.settingsElapsed = 1, 1, 1, 1
	g.view.Modal, g.lastModal = "", ""
	g.modalAnim = overlayMotion{}
	if g.modalLayer != nil {
		g.modalLayer.Dispose()
		g.modalLayer = nil
	}
	if g.modalForeground != nil {
		g.modalForeground.Dispose()
		g.modalForeground = nil
	}
	g.wallpaperOpen = c.Overlay == "wallpaper"
	g.chromeControls = [4]chromeControlMotion{}
	g.wallpaperAnim = overlayMotion{}
	if g.wallpaperOpen {
		g.wallpaperAnim.value, g.wallpaperAnim.target = .73, 1
	}
	g.appearance.Shade, g.appearance.CardBlur = 0, 0
	if c.Overlay == "card-blur" {
		g.appearance.CardBlur = .53
	}
	g.view.Status = kernel.Status{Phase: kernel.Idle}
	if c.Thinking {
		g.view.Status.Phase = kernel.Starting
	}
	g.connection = connectionMotion{}
	g.orb = newOrb()
	for i := range g.orb.dots {
		g.orb.dots[i].r1 = float64(float32((float64(2*i) + .5) / 360))
		g.orb.dots[i].r2 = float64(float32((float64(2*i+1) + .5) / 360))
	}
	if c.Thinking {
		g.orb.set("thinking")
	}
	for frame := 1; frame <= 120; frame++ {
		g.orb.stepAt(float64(frame)/60*1000, 1.0/60, 14, 5, false)
	}
	g.heroWaveClock, g.heroWaveInitialized = 2.75, true
	opacity := float64(float32(.48))
	if c.Thinking {
		opacity = 1
	}
	g.heroWaveOpacity = sourceOpacityTween{calmTween: calmTween{value: opacity, target: opacity}}
	for i, sub := range g.view.State.Subscriptions {
		s := g.scene(sub.ID)
		s.value, s.target, s.from = 0, 0, 0
		if i == 0 {
			s.value, s.target, s.from = c.Progress, c.Progress, c.Progress
		}
		s.rainTime = 1.37
		s.ringGlow, s.badgeGlow = metalGlow{}, metalGlow{}
	}
	if c.Overlay == "ports" {
		g.openModal("ports", "")
		g.controller.Poll()
		g.view.Modal, g.lastModal = "ports", "ports"
		g.modalAnim = overlayMotion{kind: "ports", value: .83, target: 1}
		g.modalLayerDirty = true
	}
	g.updateTick++
	g.dirty, g.backgroundDirty, g.pointerDirty = true, true, true
	bounds := image.Rect(0, 0, int(math.Ceil(g.w*g.scale)), int(math.Ceil(g.h*g.scale)))
	target := newRenderSurface(bounds)
	defer target.Dispose()
	g.Draw(target)
	if g.heroNativeErr != nil {
		v.err = g.heroNativeErr
		return
	}
	pixels := make([]byte, bounds.Dx()*bounds.Dy()*4)
	target.ReadPixels(pixels)
	f, err := os.Create(filepath.Join(v.out, c.Name+".rgba.gz"))
	if err == nil {
		z := gzip.NewWriter(f)
		_, err = z.Write(pixels)
		if e := z.Close(); err == nil {
			err = e
		}
		if e := f.Close(); err == nil {
			err = e
		}
	}
	if err != nil {
		v.err = err
		return
	}
	v.report = append(v.report, map[string]any{"case": c, "bounds": bounds, "rgba_sha256": fmt.Sprintf("%x", sha256.Sum256(pixels)), "hits": len(g.hits)})
	v.index++
}
