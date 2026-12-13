package rainui

// This is a development-only check of the background layer of the complete
// original page. It uses the production surface shader, not a replacement CPU
// renderer, and does not construct a controller or access account data.
import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"os"
	"path/filepath"

	"github.com/hajimehoshi/ebiten/v2"
)

type surfaceSourceCase struct {
	Name         string                               `json:"name"`
	DPR          float64                              `json:"dpr"`
	FullViewport bool                                 `json:"fullViewport"`
	Background   uint8                                `json:"background"`
	Box          struct{ X, Y, W, H, Radius float64 } `json:"box"`
	Crop         struct{ X, Y, W, H int }             `json:"crop"`
	Tint         []float32                            `json:"tint"`
}

type surfaceSourceCheck struct {
	window     any
	g          *Game
	renderer   string
	targetMode string
	pass       *surfacePassCandidate
	input, out string
	cases      []surfaceSourceCase
	index      int
	err        error
	report     []map[string]any
}

// CheckSurfaceSource preserves all failures. It never changes the source image,
// uses a pixel tolerance, or promotes this layer-only check to full-page parity.
func CheckSurfaceSource(input, out string) error {
	renderer := os.Getenv("RAIN_SURFACE_CANDIDATE")
	if renderer == "" {
		renderer = "production"
	}
	if renderer != "production" && renderer != "snapped" && renderer != "mesh" && renderer != "snapped-mesh" && renderer != "snapped-linear" && renderer != "snapped-linear-cubed" && renderer != "snapped-linear-staged" && renderer != "three-pass" && renderer != "three-pass-color" && renderer != "three-pass-uv" && renderer != "three-pass-inner" && renderer != "analytic" {
		return fmt.Errorf("unknown surface diagnostic candidate %q", renderer)
	}
	targetMode := os.Getenv("RAIN_SURFACE_TARGET")
	if targetMode == "" {
		targetMode = "viewport"
	}
	if targetMode != "viewport" && targetMode != "subimage" && targetMode != "owner" {
		return fmt.Errorf("unknown surface target mode %q", targetMode)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		return fmt.Errorf("surface output must be a new directory: %s", out)
	}
	data, err := os.ReadFile(filepath.Join(input, "surface-source.json"))
	if err != nil {
		return err
	}
	var manifest struct {
		CausalIntervention bool                `json:"causalIntervention"`
		FullDOM            bool                `json:"fullDOM"`
		Cases              []surfaceSourceCase `json:"cases"`
	}
	if err = json.Unmarshal(data, &manifest); err != nil {
		return err
	}
	if manifest.CausalIntervention {
		return fmt.Errorf("causal CSS interventions are not unmodified original acceptance references")
	}
	if !manifest.FullDOM || len(manifest.Cases) == 0 {
		return fmt.Errorf("missing complete original DOM surface cases")
	}
	seen := map[string]bool{}
	for _, c := range manifest.Cases {
		if c.Name == "" || filepath.Base(c.Name) != c.Name || seen[c.Name] || c.Crop.W < 1 || c.Crop.H < 1 || c.Crop.W > 8192 || c.Crop.H > 8192 || len(c.Tint) != 4 {
			return fmt.Errorf("invalid surface case %q", c.Name)
		}
		for _, value := range []float64{c.DPR, c.Box.X, c.Box.Y, c.Box.W, c.Box.H, c.Box.Radius} {
			if math.IsNaN(value) || math.IsInf(value, 0) {
				return fmt.Errorf("nonfinite surface geometry")
			}
		}
		if c.DPR < 1 || c.DPR > 2 || c.Box.W <= 0 || c.Box.H <= 0 || c.Box.Radius < 0 {
			return fmt.Errorf("invalid surface geometry")
		}
		seen[c.Name] = true
	}
	if err = os.MkdirAll(out, 0700); err != nil {
		return err
	}
	code, err := resources.ReadFile("shaders/source-glass.kage")
	if err != nil {
		return err
	}
	if renderer == "snapped-linear" || renderer == "snapped-linear-cubed" || renderer == "snapped-linear-staged" {
		old := []byte("mask:=1-smoothstep(-.5,.5,d)")
		if bytes.Count(code, old) != 1 {
			return fmt.Errorf("candidate requires exactly one unchanged production coverage expression")
		}
		replacement := "mask:=clamp(.5-d,0,1)"
		if renderer == "snapped-linear-cubed" {
			replacement += ";mask=mask*mask*mask"
		}
		code = bytes.Replace(code, old, []byte(replacement), 1)
		if renderer == "snapped-linear-staged" {
			oldReturn := []byte("return col*mask*opacity")
			if bytes.Count(code, oldReturn) != 1 {
				return fmt.Errorf("staged candidate requires exactly one unchanged return expression")
			}
			code = bytes.Replace(code, oldReturn, []byte("col=floor(col*mask*255+.5)/255;return col*mask*mask*opacity"), 1)
		}
	}
	surfaceShaderDigest := fmt.Sprintf("%x", sha256.Sum256(code))
	shader, err := ebiten.NewShader(code)
	if err != nil {
		return err
	}
	defer shader.Dispose()
	g := &Game{sourceGlassShader: shader}
	if renderer == "analytic" || renderer == "production" {
		code, err := resources.ReadFile("shaders/source-card-paint.kage")
		if err != nil {
			return err
		}
		g.sourceCardPaintShader, err = ebiten.NewShader(code)
		if err != nil {
			return err
		}
		defer g.sourceCardPaintShader.Dispose()
		surfaceShaderDigest = fmt.Sprintf("%x", sha256.Sum256(code))
	}
	if renderer == "mesh" || renderer == "snapped-mesh" {
		code, err := resources.ReadFile("shaders/dots.kage")
		if err != nil {
			return err
		}
		dot, err := ebiten.NewShader(code)
		if err != nil {
			return err
		}
		defer dot.Dispose()
		g.dotShader = dot
	}
	var pass *surfacePassCandidate
	if renderer == "three-pass" || renderer == "three-pass-color" || renderer == "three-pass-uv" || renderer == "three-pass-inner" {
		pass, err = newSurfacePassCandidate(renderer != "three-pass", renderer == "three-pass-uv", renderer == "three-pass-inner")
		if err != nil {
			return err
		}
		defer pass.dispose()
	}
	v := &surfaceSourceCheck{g: g, input: input, out: out, cases: manifest.Cases, renderer: renderer, targetMode: targetMode, pass: pass}
	ebiten.SetWindowSize(64, 64)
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
	passed := true
	for _, r := range v.report {
		if r["changed_channels"].(int) != 0 {
			passed = false
		}
	}
	report := map[string]any{"vulkan": ebiten.ReadVulkanDebugInfo(), "renderer": v.renderer, "passed": passed, "production_renderer": v.renderer == "production", "scope": "Selected diagnostic renderer versus actual original background layer; only renderer=production is current product. Not full-page, interaction, desktop or resource acceptance", "window": v.window, "cases": v.report}
	report["reference_directory"] = input
	report["target_mode"] = v.targetMode
	report["reference_manifest_sha256"] = fmt.Sprintf("%x", sha256.Sum256(data))
	report["compiled_surface_shader_sha256"] = surfaceShaderDigest
	if pass != nil {
		report["candidate_pass_shader_sha256"] = pass.shaderDigest
		report["candidate_stored_paint"] = pass.paintStored != 0
		report["candidate_vertex_uv"] = pass.vertexUV
		report["candidate_inner_clip"] = pass.innerClip != 0
	}
	encoded, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(out, "surface-comparison.json"), encoded, 0600); err != nil {
		return err
	}
	if !passed {
		return fmt.Errorf("strict original surface pixel check failed; see surface-comparison.json")
	}
	return nil
}
func (v *surfaceSourceCheck) Layout(w, h int) (int, int) { return 64, 64 }
func (v *surfaceSourceCheck) Update() error {
	if v.err != nil || v.index >= len(v.cases) {
		return ebiten.Termination
	}
	return nil
}
func (v *surfaceSourceCheck) Draw(screen *ebiten.Image) {
	if v.window == nil {
		v.window = automatedWindowEvidence()
	}
	if v.err != nil || v.index >= len(v.cases) {
		return
	}
	c := v.cases[v.index]
	file, err := os.Open(filepath.Join(v.input, c.Name+".png"))
	if err != nil {
		v.err = err
		return
	}
	original, err := png.Decode(file)
	file.Close()
	if err != nil {
		v.err = err
		return
	}
	bounds := image.Rect(0, 0, c.Crop.W, c.Crop.H)
	sourceRegion := bounds.Add(image.Pt(c.Crop.X, c.Crop.Y))
	if !c.FullViewport || !sourceRegion.In(original.Bounds()) {
		v.err = fmt.Errorf("reference must contain the full viewport and crop %s: %v vs %v", c.Name, original.Bounds(), sourceRegion)
		return
	}
	expected := image.NewRGBA(bounds)
	draw.Draw(expected, bounds, original, sourceRegion.Min, draw.Src)
	for i := 3; i < len(expected.Pix); i += 4 {
		if expected.Pix[i] != 255 {
			v.err = fmt.Errorf("reference must be opaque to avoid PNG premultiplication ambiguity: %s", c.Name)
			return
		}
	}
	target := newRenderSurface(original.Bounds())
	target.Fill(color.RGBA{c.Background, c.Background, c.Background, 255})
	paintTarget := target
	if v.targetMode == "subimage" {
		paintTarget = target.SubImage(sourceRegion).(*ebiten.Image)
	} else if v.targetMode == "owner" {
		paintTarget = newRenderSurface(sourceRegion)
		paintTarget.Fill(color.RGBA{c.Background, c.Background, c.Background, 255})
	}
	v.g.scale = c.DPR
	r := rect{c.Box.X, c.Box.Y, c.Box.W, c.Box.H}
	if v.renderer == "snapped" || v.renderer == "snapped-mesh" || v.renderer == "snapped-linear" || v.renderer == "snapped-linear-cubed" || v.renderer == "snapped-linear-staged" || v.renderer == "three-pass" || v.renderer == "three-pass-color" || v.renderer == "three-pass-uv" || v.renderer == "three-pass-inner" {
		right, bottom := math.Round(r.x+r.w), math.Round(r.y+r.h)
		r.x, r.y = math.Round(r.x), math.Round(r.y)
		r.w, r.h = right-r.x, bottom-r.y
	}
	if v.renderer == "analytic" || v.renderer == "production" {
		v.g.paintSourceCardBackground(paintTarget, r, c.Box.Radius, c.Tint)
	} else if v.pass != nil {
		v.pass.paint(paintTarget, r, c.Box.Radius, c.DPR, c.Tint)
	} else if v.renderer == "mesh" || v.renderer == "snapped-mesh" {
		v.g.paintSurfaceMeshCandidate(paintTarget, r, c.Box.Radius, c.Tint)
	} else {
		v.g.subscriptionPanel(paintTarget, r, c.Box.Radius, c.Tint, []float32{0, 0, 0, 0})
	}
	if v.targetMode == "owner" {
		op := &ebiten.DrawImageOptions{}
		op.GeoM.Translate(float64(sourceRegion.Min.X), float64(sourceRegion.Min.Y))
		target.DrawImage(paintTarget, op)
		paintTarget.Dispose()
	}
	viewportPixels := make([]byte, original.Bounds().Dx()*original.Bounds().Dy()*4)
	target.ReadPixels(viewportPixels)
	target.Dispose()
	pixels := make([]byte, c.Crop.W*c.Crop.H*4)
	for y := range c.Crop.H {
		start := ((c.Crop.Y+y)*original.Bounds().Dx() + c.Crop.X) * 4
		copy(pixels[y*c.Crop.W*4:(y+1)*c.Crop.W*4], viewportPixels[start:start+c.Crop.W*4])
	}
	changed, changedPixels, maxError := 0, 0, 0
	for i := 0; i < len(pixels); i += 4 {
		different := false
		for channel := range 4 {
			delta := int(pixels[i+channel]) - int(expected.Pix[i+channel])
			if delta < 0 {
				delta = -delta
			}
			if delta > 0 {
				changed++
				different = true
			}
			maxError = max(maxError, delta)
		}
		if different {
			changedPixels++
		}
	}
	v.report = append(v.report, map[string]any{"name": c.Name, "changed_channels": changed, "changed_pixels": changedPixels, "max_error": maxError, "width": c.Crop.W, "height": c.Crop.H})
	output, err := os.Create(filepath.Join(v.out, c.Name+".png"))
	if err == nil {
		err = png.Encode(output, &image.RGBA{Pix: pixels, Stride: c.Crop.W * 4, Rect: bounds})
		if closeErr := output.Close(); err == nil {
			err = closeErr
		}
	}
	if err != nil {
		v.err = err
		return
	}
	v.index++
}
