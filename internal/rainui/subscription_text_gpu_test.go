package rainui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image/color"
	"os"
	"path/filepath"
	"testing"

	"github.com/hajimehoshi/ebiten/v2"
)

type subscriptionTextDiagnostic struct {
	g      *Game
	done   bool
	err    error
	cases  int
	window any
}

func (v *subscriptionTextDiagnostic) Layout(w, h int) (int, int) { return 1024, 320 }
func (v *subscriptionTextDiagnostic) Update() error {
	if v.done {
		return ebiten.Termination
	}
	return nil
}
func (v *subscriptionTextDiagnostic) Draw(screen *ebiten.Image) {
	if v.done {
		return
	}
	v.done = true
	v.window = automatedWindowEvidence()
	g := v.g
	cached, direct := ebiten.NewImage(1024, 320), ebiten.NewImage(1024, 320)
	defer cached.Dispose()
	defer direct.Dispose()
	a, b := make([]byte, 1024*320*4), make([]byte, 1024*320*4)
	// Keep the 13px type and 22px line pitch explicit in the independent
	// reference so an accidental reduction in the production style fails.
	f := subscriptionField{title: "订阅名称", lines: []string{"Rain example.test", "剩余流量 598.9 GB"}, height: 44}
	for _, scale := range []float64{1, 1.25, 1.5, 2} {
		g.scale = scale
		for _, offset := range []float64{0, .25, .5, .75} {
			box := rect{35 + offset, 0, 326, 220}
			y := 40 + offset
			scene := &subScene{}
			cached.Clear()
			direct.Clear()
			g.drawSubscriptionField(cached, scene, 0, f, box, y, 1)
			g.textShadowMode = textShadowSubLabel
			g.label(direct, f.title, box.x+21, y, 13, color.NRGBA{209, 219, 232, 255})
			g.textShadowMode = textShadowSubValue
			for j, line := range f.lines {
				g.label(direct, line, box.x+95, y+float64(j)*22, 13, color.NRGBA{239, 244, 251, 255})
			}
			cached.ReadPixels(a)
			direct.ReadPixels(b)
			changed := 0
			for i := range a {
				if a[i] != b[i] {
					changed++
				}
			}
			if changed != 0 {
				v.err = fmt.Errorf("DPR=%g offset=%g: %d cached text channels differ from direct final-position raster", scale, offset, changed)
				scene.releaseInfoParts()
				return
			}
			builds := g.subscriptionPartBuilds[0]
			layer := scene.fieldLayers[0]
			cached.Clear()
			g.drawSubscriptionField(cached, scene, 0, f, box, y, 1)
			cached.ReadPixels(a)
			if !bytes.Equal(a, b) || g.subscriptionPartBuilds[0] != builds || scene.fieldLayers[0] != layer {
				v.err = fmt.Errorf("stationary text rebuilt or changed")
				scene.releaseInfoParts()
				return
			}
			scene.releaseInfoParts()
			v.cases++
			// Settled action surfaces retain native text pixels and are reused.
			for _, progress := range []float64{0, 1} {
				summary := subscriptionSummary{amount: "598.9", size: 33}
				scene := &subScene{}
				cached.Clear()
				direct.Clear()
				g.drawSubscriptionAmount(cached, scene, summary, box.x, y, progress, 1)
				g.textShadowMode = textShadowSubValue
				g.strong(direct, summary.amount, box.x, y+17-33*progress*.045/2, summary.size*(1+progress*.045), color.NRGBA{239, 244, 251, 255})
				cached.ReadPixels(a)
				direct.ReadPixels(b)
				if !bytes.Equal(a, b) {
					v.err = fmt.Errorf("amount DPR=%g offset=%g progress=%g differs from native final-size glyphs", scale, offset, progress)
					scene.releaseInfoParts()
					return
				}
				builds, layer := g.subscriptionPartBuilds[2], scene.amountLayer
				cached.Clear()
				g.drawSubscriptionAmount(cached, scene, summary, box.x, y, progress, 1)
				cached.ReadPixels(a)
				if !bytes.Equal(a, b) || builds != g.subscriptionPartBuilds[2] || layer != scene.amountLayer {
					v.err = fmt.Errorf("settled amount rebuilt or changed")
					scene.releaseInfoParts()
					return
				}
				scene.releaseInfoParts()
				v.cases++
			}
		}
	}
}

// Explicit opt-in: real production cached text versus direct production glyph
// raster at the final device position. No desktop or formal account access.
func TestHiddenSubscriptionCachedTextPixels(t *testing.T) {
	out := os.Getenv("RAIN_SUBSCRIPTION_TEXT_CHECK_OUTPUT")
	if out == "" {
		t.Skip("explicit hidden GPU diagnostic only")
	}
	ebiten.SetWindowSize(1024, 320)
	ebiten.SetWindowDecorated(false)
	ebiten.SetWindowMousePassthrough(true)
	ebiten.SetRunnableOnUnfocused(true)
	hideAutomatedWindow()
	g, err := New(t.TempDir(), Options{Check: true})
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	v := &subscriptionTextDiagnostic{g: g}
	err = ebiten.RunGameWithOptions(v, &ebiten.RunGameOptions{ScreenTransparent: true, GraphicsLibrary: ebiten.GraphicsLibraryVulkan, InitUnfocused: true, SkipTaskbar: true})
	report := map[string]any{"passed": err == nil && v.err == nil, "cases": v.cases, "window": v.window, "scope": "Cached fields and collapsed/expanded amounts at 4 DPRs and 4 subpixel origins versus direct native glyphs, plus stationary cache reuse; not full UI acceptance"}
	if v.err != nil {
		report["failure"] = v.err.Error()
	}
	if err != nil {
		report["run_error"] = err.Error()
	}
	if e := os.MkdirAll(out, 0700); e != nil {
		t.Fatal(e)
	}
	data, _ := json.MarshalIndent(report, "", "  ")
	if e := os.WriteFile(filepath.Join(out, "subscription-text.json"), data, 0600); e != nil {
		t.Fatal(e)
	}
	if err != nil {
		t.Fatal(err)
	}
	if v.err != nil {
		t.Fatal(v.err)
	}
}
