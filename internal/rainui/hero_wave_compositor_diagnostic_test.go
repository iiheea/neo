package rainui

import (
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hajimehoshi/ebiten/v2"
)

// Source metadata is diagnostic input, not reference pixels. Native curves,
// coverage and paint are constructed by waveRasterImage. The trace identifies
// the actual backing tile sampled by a cropped browser capture; it may differ
// from the browser's regular live maximum-animation-scale cache.
type waveCompositorCase struct {
	Name            string
	DPR             float64
	Hero, Stage     struct{ X, Y, W, H float64 }
	Scroll          struct{ X, Y, ClientW, ClientH, ScrollW, ScrollH float64 }
	Size            [2]int
	Layers          []waveCompositorLayer
	Mask            *waveCompositorLayer
	PassToRoot      [16]float32
	ReferenceOrigin [2]float32
}
type waveCompositorDiagnostic struct {
	cases                           []waveCompositorCase
	directory                       string
	raster, layer, mask, maskSample *ebiten.Shader
	index, exact                    int
	err                             error
	cache                           waveRasterCache
	cacheChecked                    bool
	product                         *nativeHeroWaves
}

func waveMaskColorizer() []float32 {
	if os.Getenv("RAIN_WAVE_MATRIX_OPAQUE_MASK") != "" {
		return []float32{0, 1, 0, 1}
	}
	middle, threshold, stop := float32(128.0/255), float32(.36), float32(.72)
	first := middle / threshold
	second := (1 - middle) / (stop - threshold)
	return []float32{first, 0, second, middle - threshold*second}
}

// Probe only: the memory footprint restricts reused cc resource dimensions.
// A unique 64px-grid candidate is useful evidence, not an independently
// recorded image size. Ambiguous cases retain the declared tile dimensions.
func waveResourceProbeSize(tile image.Rectangle, memory int) []float32 {
	result := []float32{float32(tile.Dx()), float32(tile.Dy())}
	if os.Getenv("RAIN_WAVE_RESOURCE_PROBE") == "" || memory <= 0 {
		return result
	}
	var matches [][2]int
	for h := ((tile.Dy() + 63) / 64) * 64; h <= memory/(4*tile.Dx()); h += 64 {
		if memory%(4*h) != 0 {
			continue
		}
		w := memory / (4 * h)
		if w >= tile.Dx() && w%64 == 0 {
			matches = append(matches, [2]int{w, h})
		}
	}
	if len(matches) == 1 {
		result = []float32{float32(matches[0][0]), float32(matches[0][1])}
	}
	return result
}

func waveDrawDiagnosticMask(dst *ebiten.Image, shader *ebiten.Shader, stage, size []float32, scale float32) {
	waveDrawMask(dst, shader, stage, size, scale, waveMaskColorizer())
}

func TestWaveCompositorOriginalMatrix(t *testing.T) {
	directory := os.Getenv("RAIN_WAVE_MATRIX")
	if directory == "" {
		t.Skip("requires opt-in original full-DOM compositor evidence")
	}
	manifest := "compositor-inputs.json"
	if os.Getenv("RAIN_WAVE_MATRIX_UNMASKED") != "" {
		manifest = "compositor-unmasked-inputs.json"
	}
	data, err := os.ReadFile(filepath.Join(directory, manifest))
	if err != nil {
		t.Fatal(err)
	}
	v := &waveCompositorDiagnostic{directory: directory}
	defer v.cache.dispose()
	defer func() { v.product.close() }()
	if err = json.Unmarshal(data, &v.cases); err != nil || len(v.cases) == 0 {
		t.Fatal("incomplete compositor evidence", err)
	}
	if os.Getenv("RAIN_WAVE_MATRIX_WHITE") != "" {
		if os.Getenv("RAIN_WAVE_MASK_REFERENCE") == "" {
			t.Fatal("white mask diagnostic requires its own white original reference")
		}
		kept := v.cases[:0]
		for _, c := range v.cases {
			if strings.HasPrefix(c.Name, "wave-a-") {
				kept = append(kept, c)
			}
		}
		v.cases = kept
	}
	for i := range v.cases {
		f, e := os.Open(filepath.Join(directory, v.cases[i].Name+".png"))
		if e != nil {
			t.Fatal(e)
		}
		config, e := png.DecodeConfig(f)
		f.Close()
		if e != nil {
			t.Fatal(e)
		}
		v.cases[i].Size = [2]int{config.Width, config.Height}
	}
	code, err := resources.ReadFile("shaders/hero-wave-raster.kage")
	if err != nil {
		t.Fatal(err)
	}
	if v.raster, err = ebiten.NewShader(code); err != nil {
		t.Fatal(err)
	}
	defer v.raster.Dispose()
	v.layer = waveLoadTestShader(t, "hero-wave-layer.kage")
	defer v.layer.Dispose()
	v.mask = waveLoadTestShader(t, "hero-wave-mask.kage")
	defer v.mask.Dispose()
	v.maskSample = waveLoadTestShader(t, "hero-wave-mask-sample.kage")
	defer v.maskSample.Dispose()
	ebiten.SetWindowSize(16, 16)
	ebiten.SetWindowDecorated(false)
	hideAutomatedWindow()
	ebiten.SetRunnableOnUnfocused(true)
	ebiten.SetWindowMousePassthrough(true)
	if err = ebiten.RunGameWithOptions(v, &ebiten.RunGameOptions{ScreenTransparent: true, GraphicsLibrary: ebiten.GraphicsLibraryOpenGL, InitUnfocused: true, SkipTaskbar: true}); err != nil {
		t.Fatal(err)
	}
	if v.err != nil {
		t.Fatal(v.err)
	}
	cache := &v.cache
	if v.product != nil {
		cache = &v.product.cache
	}
	t.Logf("full_source_wave_compositors exact=%d total=%d native_raster_builds=%d tile_paints=%d retained_rgba_bytes=%d", v.exact, len(v.cases), cache.builds, cache.paints, cache.bytes())
	if v.exact != len(v.cases) {
		t.Fail()
	}
}

func TestWaveGeneratedTileCoverage(t *testing.T) {
	directory := os.Getenv("RAIN_WAVE_MATRIX")
	if directory == "" {
		t.Skip("requires independent original compositor metadata")
	}
	data, err := os.ReadFile(filepath.Join(directory, "compositor-inputs.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []waveCompositorCase
	if err = json.Unmarshal(data, &cases); err != nil || len(cases) == 0 {
		t.Fatal("incomplete independent original metadata", err)
	}
	for _, c := range cases {
		for _, layer := range c.Layers {
			var first waveRecordedQuad
			for _, tile := range layer.Tiles {
				if len(tile.Quads) > 0 {
					first = tile.Quads[0]
					break
				}
			}
			generated := waveLayerQuads(layer, first.Clip, first.Pass, c.PassToRoot)
			for i, tile := range layer.Tiles {
				if len(tile.Quads) == 0 {
					continue
				}
				if len(tile.Quads) != 1 || len(generated) != len(layer.Tiles) {
					t.Fatal("unexpected original tile count")
				}
				got, want := generated[i], tile.Quads[0]
				for name, pair := range map[string][2][4]int{"rect": {got.Rect, want.Rect}, "visible": {got.Visible, want.Visible}, "layer": {got.LayerRect, want.LayerRect}} {
					if pair[0] != pair[1] {
						t.Errorf("%s front=%v tile=%d %s: got %v want %v", c.Name, layer.Front, i, name, pair[0], pair[1])
					}
				}
				if got.Texture != want.Texture {
					t.Errorf("%s front=%v tile=%d texture %v want %v", c.Name, layer.Front, i, got.Texture, want.Texture)
				}
				// Screen-space trace matrices lose local transform precision.
				// Their generated composition is accepted separately by complete
				// zero-tolerance RGBA checks, not by a numerical matrix tolerance.
			}
		}
	}
}

func TestWaveGeneratedRasterTiles(t *testing.T) {
	directory := os.Getenv("RAIN_WAVE_MATRIX")
	if directory == "" {
		t.Skip("requires independent original raster metadata")
	}
	data, err := os.ReadFile(filepath.Join(directory, "compositor-inputs.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []waveCompositorCase
	if err = json.Unmarshal(data, &cases); err != nil || len(cases) == 0 {
		t.Fatal("incomplete original raster metadata", err)
	}
	for _, c := range cases {
		_, wave := heroWaveLayout(c.Hero.W, c.Hero.H)
		for _, l := range c.Layers {
			raster := l.Tiles[0].Raster
			// Full viewports keep these small SVGs in a compact single tile.
			// Do not read the expected tile dimensions to generate the result.
			// Cropped captures have a different viewport policy and are tested
			// through their independently supplied tiles, not this assertion.
			spec, tr := waveRasterTiles(wave.w, wave.h, float64(raster[0]), float64(raster[1]), l.Front, image.Pt(16384, 16384))
			if tr != l.TilingRect || len(spec.tiles) != len(l.Tiles) {
				t.Errorf("%s front=%v tiling=%v want=%v; tile_count=%d want=%d", c.Name, l.Front, tr, l.TilingRect, len(spec.tiles), len(l.Tiles))
				continue
			}
			for i, tile := range l.Tiles {
				if spec.tiles[i] != image.Rect(tile.Rect[0], tile.Rect[1], tile.Rect[0]+tile.Rect[2], tile.Rect[1]+tile.Rect[3]) {
					t.Errorf("%s front=%v tile=%d: got %v want %v", c.Name, l.Front, i, spec.tiles[i], tile.Rect)
				}
			}
		}
	}
}
func (v *waveCompositorDiagnostic) Layout(int, int) (int, int) { return 16, 16 }
func (v *waveCompositorDiagnostic) Update() error {
	if v.err != nil || v.index >= len(v.cases) {
		return ebiten.Termination
	}
	return nil
}
func (v *waveCompositorDiagnostic) Draw(*ebiten.Image) {
	if v.err != nil || v.index >= len(v.cases) {
		return
	}
	c := v.cases[v.index]
	v.index++
	if os.Getenv("RAIN_WAVE_PRODUCT_PATH") != "" {
		v.drawProduct(c)
		return
	}
	_, wave := heroWaveLayout(c.Hero.W, c.Hero.H)
	origin := [2]float32{}
	outputSize := c.Size
	for _, l := range c.Layers {
		for _, tile := range l.Tiles {
			if len(tile.Quads) > 0 {
				q := tile.Quads[0]
				outputSize = [2]int{q.Pass[2], q.Pass[3]}
				if c.PassToRoot[0] != 0 {
					origin = [2]float32{float32(q.Pass[0])*c.PassToRoot[0] + c.PassToRoot[3], float32(q.Pass[1])*c.PassToRoot[5] + c.PassToRoot[7]}
					origin[0] -= c.ReferenceOrigin[0]
					origin[1] -= c.ReferenceOrigin[1]
				} else if os.Getenv("RAIN_WAVE_MATRIX_UNMASKED") == "" {
					origin = [2]float32{float32(q.Pass[0]) - float32(math.Round(c.Hero.X*c.DPR)), float32(q.Pass[1]) - float32(math.Round(c.Hero.Y*c.DPR))}
				}
				break
			}
		}
	}
	dst := newRenderSurface(image.Rect(0, 0, outputSize[0], outputSize[1]))
	defer dst.Dispose()
	r := rect{c.Hero.X, c.Hero.Y, c.Hero.W, c.Hero.H}
	composited := c.Scroll.ScrollW > c.Scroll.ClientW || c.Scroll.ScrollH > c.Scroll.ClientH
	u := heroWaveRasterUniforms(r, rect{c.Scroll.X, c.Scroll.Y, 0, 0}, composited, c.DPR, 0, 1)
	h, vert := u["MaskStage"].([]float32), u["MaskVertical"].([]float32)
	stage, size := []float32{h[0], vert[0]}, []float32{h[1], vert[1]}
	// The cropped screenshot origin is a rounded device pixel. Mask raster
	// geometry is still positioned in the document's device coordinates.
	stage[0] += float32(c.Hero.X*c.DPR - math.Round(c.Hero.X*c.DPR))
	stage[1] += float32(c.Hero.Y*c.DPR - math.Round(c.Hero.Y*c.DPR))
	stage[0] -= origin[0]
	stage[1] -= origin[1]
	for _, l := range c.Layers {
		for _, tile := range l.Tiles {
			if len(tile.Quads) > 0 && tile.Quads[0].RoundedClip[4] > 0 {
				q := tile.Quads[0]
				stage = []float32{q.RoundedClip[0] - float32(q.Pass[0]), q.RoundedClip[1] - float32(q.Pass[1])}
				size = []float32{q.RoundedClip[2], q.RoundedClip[3]}
				break
			}
		}
	}
	opacity := float32(1)
	maskedFlag := float32(1)
	unmasked := os.Getenv("RAIN_WAVE_MATRIX_UNMASKED") != ""
	if unmasked {
		maskedFlag = 0
	}
	if len(c.Name) >= 9 && c.Name[:9] == "wave-idle" {
		opacity = 122.0 / 255
	}
	for _, l := range c.Layers {
		if !unmasked {
			l.TargetOrigin = [2]float32{float32(math.Round(c.Hero.X * c.DPR)), float32(math.Round(c.Hero.Y * c.DPR))}
		}
		if len(l.Tiles) == 0 {
			v.err = fmt.Errorf("%s: no source raster tiles", c.Name)
			return
		}
		tile := l.Tiles[0]
		tr := image.Rect(tile.Rect[0], tile.Rect[1], tile.Rect[0]+tile.Rect[2], tile.Rect[1]+tile.Rect[3])
		spec := waveRasterSpec{width: wave.w, height: wave.h, scale: float64(tile.Raster[0]), scaleY: float64(tile.Raster[1]), front: l.Front, extent: image.Pt(int(math.Ceil(float64(l.Bounds.Width)*float64(tile.Raster[0]))), int(math.Ceil(float64(l.Bounds.Height)*float64(tile.Raster[1])))), tiles: []image.Rectangle{tr}}
		for _, other := range l.Tiles[1:] {
			spec.tiles = append(spec.tiles, image.Rect(other.Rect[0], other.Rect[1], other.Rect[0]+other.Rect[2], other.Rect[1]+other.Rect[3]))
		}
		cached, err := v.cache.raster(spec, v.raster)
		if err != nil {
			v.err = err
			return
		}
		if !v.cacheChecked {
			v.cacheChecked = true
			if err := waveCheckCacheLifecycle(spec, v.raster); err != nil {
				v.err = err
				return
			}
		}
		// Every transformed frame must reuse the same tiles when paint geometry
		// is unchanged. The caller's spec buffers are not cache-owned.
		builds, paints := v.cache.builds, v.cache.paints
		for range 120 {
			again, e := v.cache.raster(spec, v.raster)
			if e != nil || again != cached || v.cache.builds != builds || v.cache.paints != paints {
				v.err = fmt.Errorf("%s: repeated wave frame repainted its source tiles: %v", c.Name, e)
				return
			}
		}
		var generated []waveRecordedQuad
		if os.Getenv("RAIN_WAVE_GENERATED_QUADS") != "" {
			var first waveRecordedQuad
			for _, tile := range l.Tiles {
				if len(tile.Quads) > 0 {
					first = tile.Quads[0]
					break
				}
			}
			generated = waveLayerQuads(l, first.Clip, first.Pass, c.PassToRoot)
		}
		img, err := waveRasterImage(spec, v.raster)
		if err != nil {
			v.err = err
			return
		}
		if output := os.Getenv("RAIN_WAVE_MATRIX_OUT"); output != "" {
			os.MkdirAll(output, 0700)
			b := img.Bounds()
			pixels := make([]byte, b.Dx()*b.Dy()*4)
			img.ReadPixels(pixels)
			kind := "back"
			if l.Front {
				kind = "front"
			}
			f, e := os.Create(filepath.Join(output, c.Name+"-"+kind+"-raster.png"))
			if e != nil {
				v.err = e
				img.Dispose()
				return
			}
			e = png.Encode(f, &image.RGBA{Pix: pixels, Stride: b.Dx() * 4, Rect: b})
			f.Close()
			if e != nil {
				v.err = e
				img.Dispose()
				return
			}
		}
		for tileIndex, tile := range l.Tiles {
			tr := image.Rect(tile.Rect[0], tile.Rect[1], tile.Rect[0]+tile.Rect[2], tile.Rect[1]+tile.Rect[3])
			if cached.tiles[tileIndex].bounds != tr {
				v.err = fmt.Errorf("%s: cached source tile moved", c.Name)
				img.Dispose()
				return
			}
			single := cached.tiles[tileIndex].image
			if output := os.Getenv("RAIN_WAVE_MATRIX_OUT"); output != "" {
				b := single.Bounds()
				pixels := make([]byte, b.Dx()*b.Dy()*4)
				single.ReadPixels(pixels)
				kind := "back"
				if l.Front {
					kind = "front"
				}
				f, e := os.Create(filepath.Join(output, fmt.Sprintf("%s-%s-tile-%d.png", c.Name, kind, tr.Min.Y)))
				if e != nil {
					v.err = e
					img.Dispose()
					return
				}
				e = png.Encode(f, &image.RGBA{Pix: pixels, Stride: b.Dx() * 4, Rect: image.Rect(0, 0, b.Dx(), b.Dy())})
				f.Close()
				if e != nil {
					v.err = e
					img.Dispose()
					return
				}
			}
			recorded := tile.Quads
			if len(recorded) == 0 {
				recorded = []waveRecordedQuad{{}}
			}
			for _, q := range recorded {
				if generated != nil {
					native := generated[tileIndex]
					native.RoundedClip, native.Opacity = q.RoundedClip, q.Opacity
					q = native
				}
				textureSize := waveResourceProbeSize(tr, tile.Memory)
				if tile.ResourceSize[0] > 0 && tile.ResourceSize[1] > 0 {
					textureSize = tile.ResourceSize[:]
				}
				vertices := waveDiagnosticQuad(l, tile.Raster, tr, stage, size)
				clamp := waveDiagnosticTextureClamp(l, tile.Raster, tr)
				aa, edge := float32(0), float32(0)
				if q.Pass[2] > 0 {
					waveDrawTile(dst, single, q, textureSize, stage, size, float32(16*c.DPR), opacity, maskedFlag, v.layer)
					continue
				} else if len(vertices) > 0 {
					aa = waveDiagnosticRightAA(l, tile.Raster, tr, vertices)
					edge = vertices[2].DstX
				}
				if len(vertices) == 0 {
					continue
				}
				dst.DrawTrianglesShader32(vertices, []uint32{0, 1, 2, 2, 1, 3}, v.layer, &ebiten.DrawTrianglesShaderOptions{Images: [4]*ebiten.Image{single}, Uniforms: map[string]any{"TileOrigin": []float32{0, 0}, "TileSize": textureSize, "TextureClamp": clamp, "Stage": stage, "StageSize": size, "Radius": float32(16 * c.DPR), "Opacity": opacity, "Masked": maskedFlag, "RightAA": aa, "RightEdge": edge}})
			}
		}
		img.Dispose()
		if output := os.Getenv("RAIN_WAVE_MATRIX_OUT"); output != "" {
			b := dst.Bounds()
			p := make([]byte, b.Dx()*b.Dy()*4)
			dst.ReadPixels(p)
			kind := "back"
			if l.Front {
				kind = "combined"
			}
			f, e := os.Create(filepath.Join(output, c.Name+"-"+kind+"-layer.png"))
			if e != nil {
				v.err = e
				return
			}
			e = png.Encode(f, &image.RGBA{Pix: p, Stride: b.Dx() * 4, Rect: b})
			f.Close()
			if e != nil {
				v.err = e
				return
			}
		}
	}
	masked := newRenderSurface(dst.Bounds())
	defer masked.Dispose()
	if unmasked {
		masked.DrawImage(dst, nil)
	} else {
		// The original mask paint chunk outsets by two CSS pixels then rounds
		// its bounds outward. Its own raster origin is preserved at composition.
		left := math.Floor(c.Stage.X - 2)
		top := math.Floor(c.Stage.Y - 2)
		width := math.Ceil(c.Stage.X+c.Stage.W+2) - left
		height := math.Ceil(c.Stage.Y+c.Stage.H+2) - top
		mask := newRenderSurface(image.Rect(0, 0, int(math.Ceil(width*c.DPR)), int(math.Ceil(height*c.DPR))))
		maskOrigin := []float32{float32(left*c.DPR-math.Round(c.Hero.X*c.DPR)) - origin[0], float32(top*c.DPR-math.Round(c.Hero.Y*c.DPR)) - origin[1]}
		maskStage := []float32{float32((math.Round(c.Stage.X) - left) * c.DPR), float32((math.Round(c.Stage.Y) - top) * c.DPR)}
		waveDrawDiagnosticMask(mask, v.mask, maskStage, size, float32(c.DPR))
		if output := os.Getenv("RAIN_WAVE_MATRIX_OUT"); output != "" {
			os.MkdirAll(output, 0700)
			b := mask.Bounds()
			p := make([]byte, b.Dx()*b.Dy()*4)
			mask.ReadPixels(p)
			f, e := os.Create(filepath.Join(output, c.Name+"-mask-raster.png"))
			if e != nil {
				v.err = e
				mask.Dispose()
				return
			}
			e = png.Encode(f, &image.RGBA{Pix: p, Stride: b.Dx() * 4, Rect: b})
			f.Close()
			if e != nil {
				v.err = e
				mask.Dispose()
				return
			}
		}
		game := Game{scale: 1}
		white := float32(0)
		if os.Getenv("RAIN_WAVE_MATRIX_WHITE") != "" {
			white = 1
		}
		if c.Mask != nil {
			for _, tile := range c.Mask.Tiles {
				tr := image.Rect(tile.Rect[0], tile.Rect[1], tile.Rect[0]+tile.Rect[2], tile.Rect[1]+tile.Rect[3])
				single := newRenderSurface(image.Rect(0, 0, tr.Dx(), tr.Dy()))
				maskStage := []float32{stage[0] - c.Mask.Transform[3] + origin[0] + c.ReferenceOrigin[0] - float32(tr.Min.X), stage[1] - c.Mask.Transform[7] + origin[1] + c.ReferenceOrigin[1] - float32(tr.Min.Y)}
				waveDrawDiagnosticMask(single, v.mask, maskStage, size, float32(c.DPR))
				for _, q := range tile.Quads {
					textureSize := waveResourceProbeSize(tr, tile.Memory)
					if tile.ResourceSize[0] > 0 && tile.ResourceSize[1] > 0 {
						textureSize = tile.ResourceSize[:]
					}
					waveDrawMaskTile(masked, dst, single, q, textureSize, stage, size, float32(16*c.DPR), white, v.maskSample)
				}
				single.Dispose()
			}
		} else {
			game.quad(masked, rect{0, 0, float64(outputSize[0]), float64(outputSize[1])}, v.maskSample, [4]*ebiten.Image{dst, mask}, map[string]any{"MaskOrigin": maskOrigin, "White": white, "Stage": stage, "StageSize": size, "Radius": float32(16 * c.DPR), "OutputSize": []float32{float32(c.Hero.W*c.DPR + c.Hero.X*c.DPR - math.Round(c.Hero.X*c.DPR)), float32(c.Hero.H*c.DPR + c.Hero.Y*c.DPR - math.Round(c.Hero.Y*c.DPR))}})
		}
		mask.Dispose()
	}
	name := c.Name
	if unmasked {
		name = "unmasked" + name[4:]
	}
	final := newRenderSurface(image.Rect(0, 0, c.Size[0], c.Size[1]))
	defer final.Dispose()
	op := &ebiten.DrawImageOptions{Blend: ebiten.BlendCopy}
	op.GeoM.Translate(float64(origin[0]), float64(origin[1]))
	final.DrawImage(masked, op)
	pixels := make([]byte, c.Size[0]*c.Size[1]*4)
	final.ReadPixels(pixels)
	if output := os.Getenv("RAIN_WAVE_MATRIX_OUT"); output != "" {
		if err := os.MkdirAll(output, 0700); err != nil {
			v.err = err
			return
		}
		f, err := os.Create(filepath.Join(output, name+".png"))
		if err != nil {
			v.err = err
			return
		}
		err = png.Encode(f, &image.RGBA{Pix: pixels, Stride: c.Size[0] * 4, Rect: final.Bounds()})
		f.Close()
		if err != nil {
			v.err = err
			return
		}
	}
	referenceDirectory := v.directory
	if os.Getenv("RAIN_WAVE_MATRIX_WHITE") != "" {
		referenceDirectory = os.Getenv("RAIN_WAVE_MASK_REFERENCE")
		name = "mask" + strings.TrimPrefix(c.Name, "wave-a")
	}
	f, err := os.Open(filepath.Join(referenceDirectory, name+".png"))
	if err != nil {
		v.err = err
		return
	}
	ref, err := png.Decode(f)
	f.Close()
	if err != nil {
		v.err = err
		return
	}
	if ref.Bounds() != final.Bounds() {
		v.err = fmt.Errorf("%s: source/native image extents differ", c.Name)
		return
	}
	changed, maximum := 0, 0
	for y := 0; y < c.Size[1]; y++ {
		for x := 0; x < c.Size[0]; x++ {
			n := color.NRGBAModel.Convert(ref.At(x, y)).(color.NRGBA)
			want := [4]uint8{uint8((uint32(n.R)*uint32(n.A) + 127) / 255), uint8((uint32(n.G)*uint32(n.A) + 127) / 255), uint8((uint32(n.B)*uint32(n.A) + 127) / 255), n.A}
			different := false
			for k, b := range want {
				d := int(pixels[(y*c.Size[0]+x)*4+k]) - int(b)
				if d < 0 {
					d = -d
				}
				maximum = max(maximum, d)
				different = different || d != 0
			}
			if different {
				changed++
			}
		}
	}
	fmt.Printf("source_matrix %s changed_rgba_pixels=%d max_error=%d\n", c.Name, changed, maximum)
	if changed == 0 {
		v.exact++
	}
}

func waveDiagnosticQuad(l waveCompositorLayer, raster [2]float32, tile image.Rectangle, stage, size []float32) []ebiten.Vertex {
	s := l.MaxScale
	inv := 1 / s
	scx, scy := raster[0]*inv, raster[1]*inv
	// TilingCoverageIterator: expand the texel sampling extent by 1/1024,
	// inverse-map in float32, enclose, extend external recorded edges, then
	// remove overlap in iteration order. Border texels remain independent.
	enclosing := func(x, y, w, h float32) image.Rectangle {
		return image.Rect(int(math.Floor(float64(x))), int(math.Floor(float64(y))), int(math.Ceil(float64(x+w))), int(math.Ceil(float64(y+h))))
	}
	tr := l.TilingRect
	if tr[2] <= 0 || tr[3] <= 0 {
		return nil
	}
	invX, invY := 1/raster[0], 1/raster[1]
	recorded := enclosing(float32(tr[0])*invX, float32(tr[1])*invY, float32(tr[2])*invX, float32(tr[3])*invY).Intersect(image.Rect(0, 0, l.Bounds.Width, l.Bounds.Height))
	maximum := enclosing(float32(recorded.Min.X)*s, float32(recorded.Min.Y)*s, float32(recorded.Dx())*s, float32(recorded.Dy())*s)
	visible := enclosing(float32(l.Visible[0])*s, float32(l.Visible[1])*s, float32(l.Visible[2])*s, float32(l.Visible[3])*s)
	coverage := visible.Intersect(maximum)
	offx := float32(visible.Min.X)
	offy := float32(visible.Min.Y)
	var previous image.Rectangle
	var geometry image.Rectangle
	for _, t := range l.Tiles {
		b := image.Rect(t.Rect[0], t.Rect[1], t.Rect[0]+t.Rect[2], t.Rect[1]+t.Rect[3]).Intersect(image.Rect(tr[0], tr[1], tr[0]+tr[2], tr[1]+tr[3]))
		// RectF stores width separately; preserve each rounded operation.
		x, y := float32(b.Min.X)+.5, float32(b.Min.Y)+.5
		w, h := float32(b.Dx())-1, float32(b.Dy())-1
		x -= 1.0 / 1024
		y -= 1.0 / 1024
		w += 2.0 / 1024
		h += 2.0 / 1024
		ix, iy := 1/scx, 1/scy
		x *= ix
		y *= iy
		w *= ix
		h *= iy
		g := image.Rect(int(math.Ceil(float64(x))), int(math.Ceil(float64(y))), int(math.Floor(float64(x+w))), int(math.Floor(float64(y+h))))
		if b.Min.X == tr[0] {
			g.Min.X = maximum.Min.X
		}
		if b.Min.Y == tr[1] {
			g.Min.Y = maximum.Min.Y
		}
		if b.Max.X == tr[0]+tr[2] {
			g.Max.X = maximum.Max.X
		}
		if b.Max.Y == tr[1]+tr[3] {
			g.Max.Y = maximum.Max.Y
		}
		g = g.Intersect(coverage)
		if g.Empty() {
			continue
		}
		if !previous.Empty() {
			if b.Min.X == tr[0] {
				g.Min.X = max(g.Min.X, coverage.Min.X)
				g.Min.Y = max(g.Min.Y, previous.Max.Y)
			} else {
				g.Min.X = max(g.Min.X, previous.Max.X)
				g.Min.Y = max(g.Min.Y, previous.Min.Y)
			}
		}
		previous = g
		if t.Rect[0] == tile.Min.X && t.Rect[1] == tile.Min.Y {
			geometry = g
			break
		}
	}
	if geometry.Empty() {
		return nil
	}
	left, top, right, bottom := float32(geometry.Min.X), float32(geometry.Min.Y), float32(geometry.Max.X), float32(geometry.Max.Y)
	sx, sy := float32(float64(l.Transform[0])*float64(inv)), float32(float64(l.Transform[5])*float64(inv))
	dx := float32(l.Transform[3]+l.TargetOrigin[0]) + float32(offx*sx)
	dy := float32(l.Transform[7]+l.TargetOrigin[1]) + float32(offy*sy)
	gl, gt, gr, gb := left-offx, top-offy, right-offx, bottom-offy
	clipLeft, clipTop := math.Floor(float64(stage[0])), max(0, math.Floor(float64(stage[1])))
	clipRight, clipBottom := math.Ceil(float64(stage[0]+size[0])), math.Ceil(float64(stage[1]+size[1]))
	vl, vt := max(gl, float32((clipLeft+float64(l.TargetOrigin[0])-float64(dx))/float64(sx))), max(gt, float32((clipTop+float64(l.TargetOrigin[1])-float64(dy))/float64(sy)))
	vr, vb := min(gr, float32((clipRight+float64(l.TargetOrigin[0])-float64(dx))/float64(sx))), min(gb, float32((clipBottom+float64(l.TargetOrigin[1])-float64(dy))/float64(sy)))
	if vr <= vl || vb <= vt {
		return nil
	}
	ul, ut := left*scx-float32(tile.Min.X), top*scy-float32(tile.Min.Y)
	uw, uh := (right-left)*scx, (bottom-top)*scy
	kx, ky := (gr-gl)/uw, (gb-gt)/uh
	u0, v0 := ul+(vl-gl)/kx, ut+(vt-gt)/ky
	uw -= ((vl-gl)/kx + (gr-vr)/kx)
	uh -= ((vt-gt)/ky + (gb-vb)/ky)
	// Strict source-rectangle sampling first pads the draw rect, retaining
	// the original visible corners as a clip quad, then maps that clip through
	// RectToRect again. Keep the same float32 stages on both axes.
	clamp := waveDiagnosticTextureClamp(l, raster, tile)
	validW, validH := clamp[2]+.5, clamp[3]+.5
	strict := validW < float32(tile.Dx()) && u0+uw > validW-.5 || validH < float32(tile.Dy()) && v0+uh > validH-.5
	if strict {
		remap := func(lo, hi, src, span, valid float32) (float32, float32) {
			scale := (hi - lo) / span
			translate := lo - float32(src*scale)
			dstLo := translate
			dstHi := float32(math.FMA(float64(valid), float64(scale), float64(translate)))
			back := valid / (dstHi - dstLo)
			bias := -float32(dstLo * back)
			a := float32(math.FMA(float64(lo), float64(back), float64(bias)))
			b := float32(math.FMA(float64(hi), float64(back), float64(bias)))
			return a, b - a
		}
		u0, uw = remap(vl, vr, u0, uw, validW)
		v0, uh = remap(vt, vb, v0, uh, validH)
	}
	var vertices []ebiten.Vertex
	for _, p := range [][4]float32{{vl, vt, u0, v0}, {vl, vb, u0, v0 + uh}, {vr, vt, u0 + uw, v0}, {vr, vb, u0 + uw, v0 + uh}} {
		vertices = append(vertices, ebiten.Vertex{DstX: float32(math.FMA(float64(p[0]), float64(sx), float64(dx))) - l.TargetOrigin[0], DstY: float32(math.FMA(float64(p[1]), float64(sy), float64(dy))) - l.TargetOrigin[1], Custom0: p[2] * (1 / float32(tile.Dx())), Custom1: p[3] * (1 / float32(tile.Dy())), ColorA: 1})
	}
	return vertices
}

// SkiaRenderer::DrawTileDrawQuad constrains exterior tile edges to the valid
// content, inset by half a texel. Sampling an unfilled backing texel changes
// the fading edge even when the visible geometry is otherwise identical.
func waveDiagnosticTextureClamp(l waveCompositorLayer, raster [2]float32, tile image.Rectangle) []float32 {
	limit := []float32{.5, .5, float32(tile.Dx()) - .5, float32(tile.Dy()) - .5}
	s := l.MaxScale
	inv := 1 / s
	scx, scy := raster[0]*inv, raster[1]*inv
	tr := l.TilingRect
	if tile.Max.X >= tr[0]+tr[2] {
		end := float32(math.Ceil(float64(float32(l.Bounds.Width) * s)))
		limit[2] = min(limit[2], end*scx-float32(tile.Min.X)-.5)
	}
	if tile.Max.Y >= tr[1]+tr[3] {
		end := float32(math.Ceil(float64(float32(l.Bounds.Height) * s)))
		limit[3] = min(limit[3], end*scy-float32(tile.Min.Y)-.5)
	}
	return limit
}

func waveDiagnosticRightAA(l waveCompositorLayer, raster [2]float32, tile image.Rectangle, vertices []ebiten.Vertex) float32 {
	if len(vertices) != 4 {
		return 0
	}
	end := float32(math.Ceil(float64(float32(l.Bounds.Width) * l.MaxScale)))
	fullEdge := float32(math.FMA(float64(end), float64(float32(l.Transform[0]/l.MaxScale)), float64(l.Transform[3])))
	if math.Abs(float64(vertices[2].DstX-fullEdge)) < 1.0/1024 {
		return 1
	}
	return 0
}

func waveLoadTestShader(t *testing.T, name string) *ebiten.Shader {
	t.Helper()
	code, err := resources.ReadFile("shaders/" + name)
	if err != nil {
		t.Fatal(err)
	}
	shader, err := ebiten.NewShader(code)
	if err != nil {
		t.Fatal(err)
	}
	return shader
}
