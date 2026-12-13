package rainui

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"rain/internal/client"
	"rain/internal/kernel"
	"rain/internal/probe"
	"strings"
	"time"

	"github.com/hajimehoshi/ebiten/v2"
)

//go:embed testdata/orb-coverage-source.json
var orbCoverageSource []byte

func (v *visualCheck) checkRepairedOrbCoverage(g *Game) {
	var reference struct {
		Cases []struct {
			Name  string
			DPR   float32
			Paint struct {
				X, Y, R, Opacity float32
				Color            string
			}
			Bounds [4]int
			RGBA   []uint8
		}
	}
	if err := json.Unmarshal(orbCoverageSource, &reference); err != nil || len(reference.Cases) != 3 {
		v.failures = append(v.failures, "incomplete independent orb coverage evidence")
		return
	}
	for _, c := range reference.Cases {
		var r, gr, b uint8
		if _, err := fmt.Sscanf(c.Paint.Color, "rgb(%d,%d,%d)", &r, &gr, &b); err != nil {
			v.failures = append(v.failures, c.Name+": invalid source paint")
			continue
		}
		size := int(math.Round(182 * float64(c.DPR)))
		img := newRenderSurface(image.Rect(0, 0, size, size))
		vertices, indices := appendCanvasOval(nil, nil, c.Paint.X, c.Paint.Y, c.Paint.R, c.DPR, 54*c.DPR, 54*c.DPR, [4]float32{float32(r) / 255 * c.Paint.Opacity, float32(gr) / 255 * c.Paint.Opacity, float32(b) / 255 * c.Paint.Opacity, c.Paint.Opacity})
		img.DrawTrianglesShader32(vertices, indices, g.dotShader, nil)
		pixels := make([]byte, size*size*4)
		img.ReadPixels(pixels)
		img.Dispose()
		changed := 0
		if len(c.RGBA) != c.Bounds[2]*c.Bounds[3]*4 {
			v.failures = append(v.failures, c.Name+": incomplete source pixels")
			continue
		}
		for y := range c.Bounds[3] {
			for x := range c.Bounds[2] {
				for channel := range 4 {
					at := ((y+c.Bounds[1])*size+x+c.Bounds[0])*4 + channel
					want := (y*c.Bounds[2]+x)*4 + channel
					if pixels[at] != c.RGBA[want] {
						changed++
					}
				}
			}
		}
		if changed != 0 {
			v.failures = append(v.failures, fmt.Sprintf("%s: repaired orb coverage differs in %d channels", c.Name, changed))
		}
	}
}

func (v *visualCheck) heroSteps(g *Game) {
	ebiten.SetWindowSize(1913, 1008)
	g.appearance.Shade, g.appearance.CardBlur = 0, 0
	state := g.view.State
	state.SelectedID = state.Nodes[4].ID
	if err := g.controller.PreviewState(state); err != nil {
		v.failures = append(v.failures, err.Error())
	}
	g.controller.Poll()
	g.view = g.controller.View()
	g.setPage(0)
	status := func(g *Game, phase kernel.Phase, exit client.ExitView) {
		g.view.Status = kernel.Status{Phase: phase, Since: time.Now().Add(-time.Minute)}
		g.view.Exit = exit
		v.usageStatus = &client.View{Status: g.view.Status, Exit: exit}
		g.dirty = true
	}
	v.steps = []checkStep{
		{.6, "hero-zero-idle", nil},
		{1, "hero-zero-thinking", func(g *Game) { status(g, kernel.Starting, client.ExitView{}); g.orb.set("thinking") }},
		{1.8, "hero-zero-success", func(g *Game) {
			status(g, kernel.Running, client.ExitView{Exit: probe.Exit{IP: "203.0.113.123", Country: "US"}})
			g.orb.set("done")
			g.effectUntil = g.clock + 1
		}},
		{2.6, "hero-zero-connected", nil},
		{3, "hero-half-settings", func(g *Game) { g.appearance.Shade = .56; g.setPage(4) }},
		{3.7, "hero-zero-settings", func(g *Game) { g.appearance.Shade = 0; g.dirty = true }},
		{4.3, "hero-zero-subscription", func(g *Game) { g.setPage(2); g.toggleSubscription("preview-a") }},
		{5.2, "hero-zero-expanded", nil},
		{5.6, "", func(g *Game) { ebiten.SetWindowSize(900, 600); g.setPage(0) }},
		{6.3, "hero-small", nil},
		{6.8, "hero-no-wallpaper", func(g *Game) { g.removeWallpaper(); g.setPage(4) }},
		{7.4, "", func(g *Game) { v.finish(g) }},
	}
	v.stepReady = g.clock + v.steps[0].at
}

func (v *visualCheck) checkHeroCapture(g *Game, name string) {
	switch name {
	case "hero-zero-idle":
		if g.view.Status.Phase != kernel.Idle || g.view.Exit.IP != "" {
			v.failures = append(v.failures, name+": isolated idle state was overwritten")
		}
	case "hero-zero-thinking":
		if g.view.Status.Phase != kernel.Starting || g.orb.state != "thinking" {
			v.failures = append(v.failures, name+": isolated thinking state was overwritten")
		}
	case "hero-zero-success", "hero-zero-connected":
		if g.view.Status.Phase != kernel.Running || g.view.Exit.IP != "203.0.113.123" {
			v.failures = append(v.failures, name+": isolated connected state was overwritten")
		}
	}
	if strings.HasPrefix(name, "hero-zero-") && g.page == 0 {
		v.resourceEvidence = append(v.resourceEvidence, map[string]any{"name": name, "isolated_phase": g.view.Status.Phase, "isolated_documentation_ip": g.view.Exit.IP, "orb_state": g.orb.state, "wave_running": g.connectionWavesRunning()})
	}
	if g.pageElapsed < .28 {
		v.failures = append(v.failures, name+": captured before page entry finished")
	}
	if g.textShadowBytes > textShadowBudget || len(g.textShadows) > textShadowEntries {
		v.failures = append(v.failures, "text shadow cache exceeded its limit")
	}
	if name == "hero-no-wallpaper" {
		// Changed telemetry/log values must evict old glyph shadows. Repeated
		// text must reuse the same image. This never allocates full-page layers.
		scratch := ebiten.NewImage(400, 60)
		defer scratch.Dispose()
		old := g.textShadowMode
		g.textShadowMode = textShadowSubLabel
		defer func() { g.textShadowMode = old }()
		for i := range 360 {
			// Independent updates, not 360 simultaneously visible labels.
			g.cacheFrameStart = g.cacheClock + 1
			scratch.Clear()
			g.label(scratch, fmt.Sprintf("连续变化 %d ms", i), 12, 12, 12, text2)
			g.trimImageCaches()
		}
		before := g.textShadowBuilds
		for range 10 {
			g.label(scratch, "连续变化 359 ms", 12, 12, 12, text2)
		}
		if before != g.textShadowBuilds || len(g.textShadows) > textShadowEntries || g.textShadowBytes > textShadowBudget {
			v.failures = append(v.failures, "changing labels did not remain bounded or repeated text rebuilt")
		}
	}
	if name != "hero-zero-idle" {
		return
	}
	v.checkRepairedOrbCoverage(g)
	dir := g.options.CaptureDir
	os.MkdirAll(dir, 0700)
	write := func(name string, img *ebiten.Image) {
		pixels := make([]byte, img.Bounds().Dx()*img.Bounds().Dy()*4)
		img.ReadPixels(pixels)
		f, err := os.Create(filepath.Join(dir, name+".png"))
		if err == nil {
			err = png.Encode(f, &image.RGBA{Pix: pixels, Stride: img.Bounds().Dx() * 4, Rect: img.Bounds()})
			f.Close()
		}
		if err != nil {
			v.failures = append(v.failures, err.Error())
		}
	}
	for _, f := range []struct {
		name           string
		clock, opacity float64
	}{{"idle", 0, .48}, {"connecting-a", 0, 1}, {"connecting-b", 1.75, 1}, {"connecting-c", 3.8, 1}} {
		img := ebiten.NewImage(821, 184)
		u := heroWaveUniforms(821, 184, 1, f.clock, f.opacity)
		r := rect{0, 0, 821, 184}
		g.paintHeroWaveScene(img, r, r, rect{}, false, u)
		if g.heroNativeErr != nil {
			v.failures = append(v.failures, g.heroNativeErr.Error())
		}
		write("wave-"+f.name, img)
		img.Dispose()
	}
	// Pixel area, not just a finite-coordinate check: a subpixel particle must
	// retain the coverage of the source Canvas arc at different alignments.
	for _, radius := range []float64{1, 1.25, 1.5} {
		for _, offset := range []float64{0, .25, .5, .75} {
			img := ebiten.NewImage(8, 8)
			vertices, indices := appendCanvasOval(nil, nil, float32(4+offset), float32(4+offset), float32(radius), 1, 0, 0, [4]float32{1, 1, 1, 1})
			img.DrawTrianglesShader32(vertices, indices, g.dotShader, nil)
			write(fmt.Sprintf("dot-%.2f-%.2f", radius, offset), img)
			img.Dispose()
		}
	}
}
