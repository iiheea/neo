package rainui

// Isolated native wave renderer. Uses the actual production draw path and
// assets, without constructing pages, fonts, accounts or networking.
import (
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"

	"github.com/hajimehoshi/ebiten/v2"
)

type heroRenderCheck struct {
	g             *Game
	out           string
	index         int
	err           error
	extent        image.Point
	cacheEvidence []map[string]any
	maskCases     []heroMaskCase
	maskShader    *ebiten.Shader
}

type heroMaskCase struct {
	Name   string
	Width  int
	DPR    float64
	Hero   struct{ X, Y, W, H float64 }
	Scroll struct{ X, Y, W, H, ClientW, ClientH, ScrollW, ScrollH, Left, Top float64 }
}

func CheckHeroMotion(out string, dpr float64, maskSource string) error {
	if dpr < 1 || dpr > 2 || math.IsNaN(dpr) {
		return fmt.Errorf("wave reference DPR must be between 1 and 2")
	}
	if err := os.MkdirAll(out, 0700); err != nil {
		return err
	}
	code, err := resources.ReadFile("shaders/hero-wave.kage")
	if err != nil {
		return err
	}
	shader, err := ebiten.NewShader(code)
	if err != nil {
		return err
	}
	defer shader.Dispose()
	g := &Game{scale: dpr}
	defer func() {
		g.heroNative.close()
	}()
	v := &heroRenderCheck{g: g, out: out, maskShader: shader, extent: image.Pt(int(math.Ceil(821*dpr)), int(math.Ceil(184*dpr)))}
	if maskSource != "" {
		data, e := os.ReadFile(maskSource)
		if e != nil {
			return e
		}
		var ref struct{ Cases []heroMaskCase }
		if e = json.Unmarshal(data, &ref); e != nil {
			return e
		}
		if len(ref.Cases) != 16 {
			return fmt.Errorf("incomplete original mask cases")
		}
		seen := make(map[string]bool)
		for _, c := range ref.Cases {
			validWidth := c.Width == 1913 || c.Width == 1280 || c.Width == 1160 || c.Width == 900
			validDPR := c.DPR == 1 || c.DPR == 1.25 || c.DPR == 1.5 || c.DPR == 2
			if !validWidth || !validDPR || c.Name != fmt.Sprintf("mask-%d-%g", c.Width, c.DPR) || strings.ContainsAny(c.Name, "/\\") || seen[c.Name] {
				return fmt.Errorf("invalid or duplicate original mask case %q", c.Name)
			}
			for _, f := range []float64{c.Hero.X, c.Hero.Y, c.Hero.W, c.Hero.H, c.Scroll.X, c.Scroll.Y, c.Scroll.W, c.Scroll.H, c.Scroll.ClientW, c.Scroll.ClientH, c.Scroll.ScrollW, c.Scroll.ScrollH, c.Scroll.Left, c.Scroll.Top} {
				if math.IsNaN(f) || math.IsInf(f, 0) || math.Abs(f) > 8192 {
					return fmt.Errorf("invalid original mask dimensions: %s", c.Name)
				}
			}
			if c.Hero.W <= 0 || c.Hero.H <= 0 || c.Scroll.ClientW <= 0 || c.Scroll.ClientH <= 0 {
				return fmt.Errorf("empty original mask dimensions: %s", c.Name)
			}
			seen[c.Name] = true
		}
		v.maskCases = ref.Cases
	}
	ebiten.SetWindowSize(821, 184)
	ebiten.SetWindowDecorated(false)
	hideAutomatedWindow()
	ebiten.SetRunnableOnUnfocused(true)
	ebiten.SetWindowMousePassthrough(true)
	if err = ebiten.RunGameWithOptions(v, &ebiten.RunGameOptions{ScreenTransparent: true, GraphicsLibrary: ebiten.GraphicsLibraryVulkan, InitUnfocused: true, SkipTaskbar: true}); err != nil {
		return err
	}
	return v.err
}
func (v *heroRenderCheck) Layout(w, h int) (int, int) { return v.extent.X, v.extent.Y }
func (v *heroRenderCheck) Update() error {
	if v.index >= 4 || v.err != nil {
		return ebiten.Termination
	}
	return nil
}
func (v *heroRenderCheck) Draw(screen *ebiten.Image) {
	if v.index >= 4 || v.err != nil {
		return
	}
	if v.index == 0 {
		v.checkPausedCache()
		if v.err != nil {
			return
		}
		v.renderMaskCases()
		if v.err != nil {
			return
		}
	}
	f := []struct {
		name           string
		clock, opacity float64
	}{{"idle", 0, .48}, {"connecting-a", 0, 1}, {"connecting-b", 1.75, 1}, {"connecting-c", 3.8, 1}}[v.index]
	for _, mode := range []string{"wave", "back", "front"} {
		img := newRenderSurface(image.Rectangle{Max: v.extent})
		u := heroWaveUniforms(821, 184, v.g.scale, f.clock, f.opacity)
		if mode == "back" {
			u["LayerOpacity"] = []float32{float32(f.opacity), 0}
		}
		if mode == "front" {
			u["LayerOpacity"] = []float32{0, float32(f.opacity)}
		}
		v.g.paintHeroWave(img, rect{0, 0, 821, 184}, u)
		if v.g.heroNativeErr != nil {
			img.Dispose()
			v.err = v.g.heroNativeErr
			return
		}
		pixels := make([]byte, v.extent.X*v.extent.Y*4)
		img.ReadPixels(pixels)
		img.Dispose()
		name := mode + "-" + f.name
		if v.err = os.WriteFile(filepath.Join(v.out, name+".rgba"), pixels, 0600); v.err != nil {
			return
		}
		file, err := os.Create(filepath.Join(v.out, name+".png"))
		if err == nil {
			err = png.Encode(file, &image.RGBA{Pix: pixels, Stride: v.extent.X * 4, Rect: image.Rectangle{Max: v.extent}})
			closeErr := file.Close()
			if err == nil {
				err = closeErr
			}
		}
		if err != nil {
			v.err = err
			return
		}
	}
	if v.index == 0 {
		img := newRenderSurface(image.Rectangle{Max: v.extent})
		u := heroWaveUniforms(821, 184, v.g.scale, 0, 1)
		u["MaskOnly"] = float32(1)
		v.g.quad(img, rect{0, 0, 821, 184}, v.maskShader, [4]*ebiten.Image{}, u)
		pixels := make([]byte, v.extent.X*v.extent.Y*4)
		img.ReadPixels(pixels)
		img.Dispose()
		if v.err = os.WriteFile(filepath.Join(v.out, "stage-mask.rgba"), pixels, 0600); v.err != nil {
			return
		}
	}
	v.index++
	if v.index == 4 {
		data, err := json.MarshalIndent(map[string]any{"dpr": v.g.scale, "extent": v.extent, "paused_cache": v.cacheEvidence}, "", "  ")
		if err == nil {
			err = os.WriteFile(filepath.Join(v.out, "render.json"), data, 0600)
		}
		v.err = err
	}
}

func (v *heroRenderCheck) renderMaskCases() {
	scale := v.g.scale
	defer func() { v.g.scale = scale }()
	for _, c := range v.maskCases {
		v.g.scale = c.DPR
		r := rect{c.Hero.X, c.Hero.Y, c.Hero.W, c.Hero.H}
		x, y := math.Floor(r.x*c.DPR), math.Floor(r.y*c.DPR)
		w, h := int(math.Ceil((r.x+r.w)*c.DPR)-x), int(math.Ceil((r.y+r.h)*c.DPR)-y)
		origin := rect{c.Scroll.X - c.Scroll.Left, c.Scroll.Y - c.Scroll.Top, 0, 0}
		composited := c.Scroll.ScrollH > c.Scroll.ClientH || c.Scroll.ScrollW > c.Scroll.ClientW
		u := heroWaveRasterUniforms(r, origin, composited, c.DPR, 0, 1)
		heroWaveViewportUniforms(u, r, rect{c.Scroll.X, c.Scroll.Y, c.Scroll.ClientW, c.Scroll.ClientH}, c.DPR, composited)
		u["MaskOnly"] = float32(1)
		img := newRenderSurface(image.Rect(0, 0, w, h))
		local := rect{r.x - x/c.DPR, r.y - y/c.DPR, r.w, r.h}
		horizontal, vertical := u["MaskStage"].([]float32), u["MaskVertical"].([]float32)
		left, top := math.Floor(r.x*c.DPR+float64(horizontal[0])), math.Floor(r.y*c.DPR+float64(vertical[0]))
		right, bottom := math.Ceil(r.x*c.DPR+float64(horizontal[0]+horizontal[1])), math.Ceil(r.y*c.DPR+float64(vertical[0]+vertical[1]))
		paint := rect{(left - x) / c.DPR, (top - y) / c.DPR, (right - left) / c.DPR, (bottom - top) / c.DPR}
		u["DeviceOrigin"] = []float32{float32(local.x * c.DPR), float32(local.y * c.DPR)}
		v.g.quad(img, paint, v.maskShader, [4]*ebiten.Image{}, u)
		pixels := make([]byte, w*h*4)
		img.ReadPixels(pixels)
		img.Dispose()
		if v.err = os.WriteFile(filepath.Join(v.out, c.Name+".rgba"), pixels, 0600); v.err != nil {
			return
		}
	}
}

// Compare the production shader's paused output before/after reuse of an
// existing page image. Include fractional logical origins and transparent or
// opaque backing at the requested DPR; no scaled screenshots or fake frames.
func (v *heroRenderCheck) checkPausedCache() {
	for _, origin := range []image.Point{image.Pt(0, 0), image.Pt(7, 11)} {
		for _, opaque := range []bool{false, true} {
			var pixels [2][]byte
			for mode := range 2 {
				bounds := image.Rect(0, 0, v.extent.X+32, v.extent.Y+32)
				base, out := newRenderSurface(bounds), newRenderSurface(bounds)
				if opaque {
					base.Fill(image.Black)
				}
				r := rect{float64(origin.X) + .25, float64(origin.Y) + .5, 821, 184}
				wave := func(target *ebiten.Image) {
					v.g.paintHeroWave(target, r, heroWavePositionedUniforms(r, v.g.scale, 0, .48))
				}
				if mode == 0 {
					wave(base)
				}
				out.DrawImage(base, nil)
				if mode == 1 {
					wave(out)
				}
				if v.g.heroNativeErr != nil {
					base.Dispose()
					out.Dispose()
					v.err = v.g.heroNativeErr
					return
				}
				pixels[mode] = make([]byte, imageBytes(out))
				out.ReadPixels(pixels[mode])
				base.Dispose()
				out.Dispose()
			}
			changed := 0
			for i, b := range pixels[0] {
				if b != pixels[1][i] {
					changed++
				}
			}
			v.cacheEvidence = append(v.cacheEvidence, map[string]any{"origin": origin, "opaque": opaque, "changed_channels": changed})
			if changed != 0 {
				v.err = fmt.Errorf("paused wave cache changes %d channels at DPR %g", changed, v.g.scale)
				return
			}
		}
	}
}
