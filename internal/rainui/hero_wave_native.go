package rainui

import (
	"fmt"
	"image"
	"math"

	"github.com/hajimehoshi/ebiten/v2"
)

// Actual overview renderer. All geometry comes from the source CSS/SVG and
// the live layout; no capture metadata, screenshots or animation-frame atlas.
type nativeHeroWaves struct {
	raster, layer, maskPaint, maskSample *ebiten.Shader
	cache                                waveRasterCache
	mask, composed, output               *ebiten.Image
	maskKey                              nativeWaveMaskKey
	maskBuilds, compositions             int
	layout                               nativeWaveLayout
	layoutKey                            nativeWaveLayoutKey
	quads                                []waveRecordedQuad
	paint                                waveDrawScratch
}

type nativeWaveLayoutKey struct {
	hero, viewport, origin rect
	scale                  float64
	composited             bool
	raster                 [2][2]float32
}

type nativeWaveMaskKey struct {
	extent      image.Point
	stage, size [2]float32
	scale       float32
}

type nativeWaveLayout struct {
	wave                    rect
	root, waveOrigin        [2]float32
	stage, size, maskOrigin [2]float32
	maskExtent              image.Point
	surface                 image.Rectangle
	clip                    [4]int
	specs                   [2]waveRasterSpec
	tilings                 [2][4]int
	layers                  [2]waveCompositorLayer
}

func newNativeHeroWaves() (*nativeHeroWaves, error) {
	v := &nativeHeroWaves{}
	for _, item := range []struct {
		name string
		to   **ebiten.Shader
	}{{"hero-wave-raster.kage", &v.raster}, {"hero-wave-layer.kage", &v.layer}, {"hero-wave-mask.kage", &v.maskPaint}, {"hero-wave-mask-sample.kage", &v.maskSample}} {
		code, err := resources.ReadFile("shaders/" + item.name)
		if err != nil {
			v.close()
			return nil, err
		}
		if *item.to, err = ebiten.NewVulkanShader(code); err != nil {
			v.close()
			return nil, err
		}
	}
	return v, nil
}

func (v *nativeHeroWaves) release() {
	v.cache.dispose()
	for _, img := range []*ebiten.Image{v.mask, v.composed, v.output} {
		if img != nil {
			img.Dispose()
		}
	}
	v.mask, v.composed, v.output = nil, nil, nil
	v.layoutKey, v.maskKey = nativeWaveLayoutKey{}, nativeWaveMaskKey{}
	v.layout = nativeWaveLayout{}
	v.quads = nil
}

func (v *nativeHeroWaves) close() {
	if v == nil {
		return
	}
	v.release()
	for _, shader := range []*ebiten.Shader{v.raster, v.layer, v.maskPaint, v.maskSample} {
		if shader != nil {
			shader.Dispose()
		}
	}
	v.raster, v.layer, v.maskPaint, v.maskSample = nil, nil, nil, nil
}

func nativeWaveScene(hero, viewport, origin rect, composited bool, scale float64, raster [2][2]float32) nativeWaveLayoutKey {
	if viewport.w <= 0 || viewport.h <= 0 {
		viewport = hero
	}
	if !composited {
		origin = rect{}
	}
	for i := range raster {
		if raster[i][0] == 0 {
			// The source's two scaleY keyframes both reach 1.03. Keep this
			// maximum-resolution paint while their transforms move or pause.
			s := float32(scale) * float32(1.03)
			raster[i] = [2]float32{s, s}
		}
	}
	return nativeWaveLayoutKey{hero: hero, viewport: viewport, origin: origin, scale: scale, composited: composited, raster: raster}
}

func buildNativeWaveLayout(k nativeWaveLayoutKey) (nativeWaveLayout, error) {
	if k.scale <= 0 || math.IsNaN(k.scale) || math.IsInf(k.scale, 0) || k.hero.w <= 0 || k.hero.h <= 0 {
		return nativeWaveLayout{}, fmt.Errorf("invalid native wave layout")
	}
	stage, wave := heroWaveLayout(k.hero.w, k.hero.h)
	l := nativeWaveLayout{wave: wave}
	if k.composited {
		l.root = [2]float32{float32(math.Round(k.origin.x * k.scale)), float32(math.Round(k.origin.y * k.scale))}
	}
	left, top := k.hero.x+stage.x-k.origin.x, k.hero.y-k.origin.y
	right, bottom := k.hero.x+k.hero.w-k.origin.x, k.hero.y+k.hero.h-k.origin.y
	l.stage = [2]float32{l.root[0] + float32(math.Round(left)*k.scale), l.root[1] + float32(math.Round(top)*k.scale)}
	l.size = [2]float32{float32((math.Round(right) - math.Round(left)) * k.scale), float32((math.Round(bottom) - math.Round(top)) * k.scale)}
	l.waveOrigin = [2]float32{l.root[0] + float32(math.Floor(k.hero.x+wave.x-k.origin.x+.5)*k.scale), l.root[1] + float32(math.Floor(k.hero.y+wave.y-k.origin.y+.5)*k.scale)}
	// Blink's mask paint visual bounds include two device pixels of support,
	// rounded outward to an integer CSS pixel before the raster transform.
	outset := math.Ceil(2 / k.scale)
	ml, mt := math.Floor(left-outset), math.Floor(top-outset)
	mw, mh := math.Ceil(right+outset)-ml, math.Ceil(bottom+outset)-mt
	l.maskOrigin = [2]float32{l.root[0] + float32(ml*k.scale), l.root[1] + float32(mt*k.scale)}
	l.maskExtent = image.Pt(int(math.Ceil(mw*k.scale)), int(math.Ceil(mh*k.scale)))
	l.surface = image.Rect(int(math.Floor(float64(l.maskOrigin[0]))), int(math.Floor(float64(l.maskOrigin[1]))), int(math.Ceil(float64(l.maskOrigin[0])+mw*k.scale)), int(math.Ceil(float64(l.maskOrigin[1])+mh*k.scale))).Intersect(pixelBounds(k.viewport, k.scale))
	clip := waveEnclosingRect(l.stage[0], l.stage[1], l.size[0], l.size[1]).Intersect(pixelBounds(k.viewport, k.scale))
	l.clip = [4]int{clip.Min.X, clip.Min.Y, clip.Dx(), clip.Dy()}
	for i, r := range k.raster {
		l.specs[i], l.tilings[i] = waveRasterTiles(wave.w, wave.h, float64(r[0]), float64(r[1]), i == 1, image.Pt(16384, 16384))
		if len(l.specs[i].tiles) == 0 {
			return nativeWaveLayout{}, fmt.Errorf("native wave raster exceeds texture extent")
		}
		layer := &l.layers[i]
		layer.Front, layer.MaxScale, layer.TilingRect = i == 1, max(float32(k.scale), l.specs[i].scale32()), l.tilings[i]
		layer.Bounds.Width, layer.Bounds.Height = int(math.Round(wave.w)), int(math.Round(wave.h))
		for _, tile := range l.specs[i].tiles {
			layer.Tiles = append(layer.Tiles, struct {
				Geometry, Rect [4]int
				Raster         [2]float32
				Quads          []waveRecordedQuad
				Memory         int
				ResourceSize   [2]float32
			}{Rect: [4]int{tile.Min.X, tile.Min.Y, tile.Dx(), tile.Dy()}, Raster: r})
		}
	}
	return l, nil
}

func (v *nativeHeroWaves) prepare(k nativeWaveLayoutKey) error {
	if v.layoutKey != k {
		layout, err := buildNativeWaveLayout(k)
		if err != nil {
			return err
		}
		v.layout, v.layoutKey = layout, k
	}
	l := &v.layout
	if l.surface.Empty() {
		return nil
	}
	for _, to := range []**ebiten.Image{&v.composed, &v.output} {
		if *to == nil || (*to).Bounds().Size() != l.surface.Size() {
			if *to != nil {
				(*to).Dispose()
			}
			*to = newRenderSurface(image.Rectangle{Max: l.surface.Size()})
		}
	}
	key := nativeWaveMaskKey{extent: l.maskExtent, stage: [2]float32{l.stage[0] - l.maskOrigin[0], l.stage[1] - l.maskOrigin[1]}, size: l.size, scale: float32(k.scale)}
	if v.maskKey != key || v.mask == nil {
		bounds := image.Rect(0, 0, (key.extent.X+63)/64*64, (key.extent.Y+63)/64*64)
		if v.mask == nil || v.mask.Bounds() != bounds {
			if v.mask != nil {
				v.mask.Dispose()
			}
			v.mask = newRenderSurface(bounds)
		} else {
			v.mask.Clear()
		}
		middle, stop := float32(128.0/255), float32(.36)
		second := (1 - middle) / stop
		waveDrawMask(v.mask, v.maskPaint, key.stage[:], key.size[:], key.scale, []float32{middle / stop, 0, second, middle - stop*second})
		v.maskKey = key
		v.maskBuilds++
	}
	return nil
}

func (l *nativeWaveLayout) layerAt(i int, scale float64, transform [3]float32) waveCompositorLayer {
	result := l.layers[i]
	d := float32(scale)
	c := float32(l.wave.h * .5)
	localY := transform[1] + c - float32(c*transform[2])
	result.Transform = [16]float32{d, 0, 0, l.waveOrigin[0] + transform[0]*d, 0, transform[2] * d, 0, l.waveOrigin[1] + localY*d, 0, 0, 1, 0, 0, 0, 0, 1}
	// Conservative source-space visibility, before the final rounded mask.
	ix, iy := 1/result.Transform[0], 1/result.Transform[5]
	// Property-tree visibility uses the unsnapped rounded clip. The integer
	// scissor is only applied after tile coverage, at composition time.
	visible := waveEnclosingRect((l.stage[0]-result.Transform[3])*ix, (l.stage[1]-result.Transform[7])*iy, l.size[0]*ix, l.size[1]*iy).Intersect(image.Rect(0, 0, result.Bounds.Width, result.Bounds.Height))
	result.Visible = [4]int{visible.Min.X, visible.Min.Y, visible.Dx(), visible.Dy()}
	return result
}

func (s waveRasterSpec) scale32() float32 { return max(float32(s.scale), float32(s.scaleY)) }

func (l *nativeWaveLayout) compositorRects() (pass, clip [4]int, root [16]float32) {
	root = [16]float32{1, 0, 0, l.root[0], 0, 1, 0, l.root[1], 0, 0, 1, 0, 0, 0, 0, 1}
	pass = [4]int{l.surface.Min.X - int(l.root[0]), l.surface.Min.Y - int(l.root[1]), l.surface.Dx(), l.surface.Dy()}
	clip = l.clip
	clip[0] -= int(l.root[0])
	clip[1] -= int(l.root[1])
	return
}

func (v *nativeHeroWaves) draw(dst *ebiten.Image, key nativeWaveLayoutKey, transforms [2][3]float32, opacity [2]float32) error {
	if err := v.prepare(key); err != nil {
		return err
	}
	l := &v.layout
	if l.surface.Empty() {
		return nil
	}
	v.composed.Clear()
	v.output.Clear()
	pass, clip, root := l.compositorRects()
	stage := []float32{l.stage[0] - l.root[0] - float32(pass[0]), l.stage[1] - l.root[1] - float32(pass[1])}
	for i := range 2 {
		alpha := float32(math.Round(float64(opacity[i])*255)) / 255
		if alpha == 0 {
			continue
		}
		cached, err := v.cache.raster(l.specs[i], v.raster)
		if err != nil {
			return err
		}
		layer := l.layerAt(i, key.scale, transforms[i])
		v.quads = waveLayerQuadsInto(v.quads, layer, clip, pass, root)
		for j, tile := range cached.tiles {
			backing := []float32{float32(tile.bounds.Dx()), float32(tile.bounds.Dy())}
			v.paint.drawTile(v.composed, tile.image, v.quads[j], backing, stage, l.size[:], float32(16*key.scale), alpha, 1, v.layer)
		}
	}
	ox := max(0, int(math.Floor(float64(float32(pass[0])+l.root[0]-l.maskOrigin[0]))))
	oy := max(0, int(math.Floor(float64(float32(pass[1])+l.root[1]-l.maskOrigin[1]))))
	w, h := l.maskExtent.X-ox, l.maskExtent.Y-oy
	q := waveRecordedQuad{Rect: [4]int{0, 0, w, h}, Visible: [4]int{0, 0, w, h}, Pass: pass, LayerRect: [4]int{-ox, -oy, l.maskExtent.X, l.maskExtent.Y}, Texture: [4]float32{float32(ox), float32(oy), float32(w), float32(h)}, Transform: [16]float32{1, 0, 0, l.maskOrigin[0] - l.root[0] + float32(ox), 0, 1, 0, l.maskOrigin[1] - l.root[1] + float32(oy), 0, 0, 1, 0, 0, 0, 0, 1}}
	backing := []float32{float32(v.mask.Bounds().Dx()), float32(v.mask.Bounds().Dy())}
	v.paint.drawMaskTile(v.output, v.composed, v.mask, q, backing, stage, l.size[:], float32(16*key.scale), 0, v.maskSample)
	op := &ebiten.DrawImageOptions{}
	op.GeoM.Translate(float64(l.surface.Min.X), float64(l.surface.Min.Y))
	dst.DrawImage(v.output, op)
	v.compositions++
	return nil
}
