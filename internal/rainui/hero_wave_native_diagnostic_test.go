package rainui

import (
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"

	"github.com/hajimehoshi/ebiten/v2"
)

func (v *waveCompositorDiagnostic) drawProduct(c waveCompositorCase) {
	if v.product == nil {
		var err error
		if v.product, err = newNativeHeroWaves(); err != nil {
			v.err = err
			return
		}
	}
	r := rect{c.Hero.X, c.Hero.Y, c.Hero.W, c.Hero.H}
	viewport := rect{c.Scroll.X, c.Scroll.Y, c.Scroll.ClientW, c.Scroll.ClientH}
	composited := c.Scroll.ScrollW > c.Scroll.ClientW || c.Scroll.ScrollH > c.Scroll.ClientH
	var rasters [2][2]float32
	for i, layer := range c.Layers {
		rasters[i] = layer.Tiles[0].Raster
	}
	key := nativeWaveScene(r, viewport, rect{c.Scroll.X, c.Scroll.Y, 0, 0}, composited, c.DPR, rasters)
	clock, opacity := float64(0), float32(1)
	if strings.HasPrefix(c.Name, "wave-idle") {
		opacity = .48
	} else if strings.Contains(c.Name, "-b-") {
		clock = 1.75
	} else if strings.Contains(c.Name, "-c-") {
		clock = 3.8
	}
	u := heroWaveUniforms(r.w, r.h, c.DPR, clock, float64(opacity))
	back, front := u["BackTransform"].([]float32), u["FrontTransform"].([]float32)
	transforms := [2][3]float32{{back[0], back[1], back[2]}, {front[0], front[1], front[2]}}
	origin := image.Pt(int(math.Round(r.x*c.DPR)), int(math.Round(r.y*c.DPR)))
	dst := newRenderSurface(image.Rectangle{Min: origin, Max: origin.Add(image.Pt(c.Size[0], c.Size[1]))})
	defer dst.Dispose()
	if err := v.product.draw(dst, key, transforms, [2]float32{opacity, opacity}); err != nil {
		v.err = err
		return
	}
	if os.Getenv("RAIN_WAVE_PRODUCT_GEOMETRY") != "" {
		l := &v.product.layout
		pass, clip, root := l.compositorRects()
		fmt.Printf("product_geometry %s stage=%v size=%v mask=%v extent=%v pass=%v\n", c.Name, l.stage, l.size, l.maskOrigin, l.maskExtent, pass)
		for i := range 2 {
			layer := l.layerAt(i, c.DPR, transforms[i])
			quads := waveLayerQuads(layer, clip, pass, root)
			fmt.Printf("product_layer %s front=%v visible=%v transform=%v quads=%+v\n", c.Name, i == 1, layer.Visible, layer.Transform, quads)
		}
	}
	pixels := make([]byte, c.Size[0]*c.Size[1]*4)
	dst.ReadPixels(pixels)
	if out := os.Getenv("RAIN_WAVE_MATRIX_OUT"); out != "" {
		if err := os.MkdirAll(out, 0700); err != nil {
			v.err = err
			return
		}
		f, err := os.Create(filepath.Join(out, c.Name+".png"))
		if err != nil {
			v.err = err
			return
		}
		err = png.Encode(f, &image.RGBA{Pix: pixels, Stride: c.Size[0] * 4, Rect: image.Rect(0, 0, c.Size[0], c.Size[1])})
		f.Close()
		if err != nil {
			v.err = err
			return
		}
	}
	f, err := os.Open(filepath.Join(v.directory, c.Name+".png"))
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
	changed, maximum, sum := 0, 0, 0
	for y := range c.Size[1] {
		for x := range c.Size[0] {
			n := color.NRGBAModel.Convert(ref.At(x, y)).(color.NRGBA)
			want := [4]uint8{uint8((uint32(n.R)*uint32(n.A) + 127) / 255), uint8((uint32(n.G)*uint32(n.A) + 127) / 255), uint8((uint32(n.B)*uint32(n.A) + 127) / 255), n.A}
			different := false
			for k, b := range want {
				d := int(pixels[(y*c.Size[0]+x)*4+k]) - int(b)
				if d < 0 {
					d = -d
				}
				maximum, sum = max(maximum, d), sum+d
				different = different || d != 0
			}
			if different {
				changed++
			}
		}
	}
	if changed == 0 {
		v.exact++
	}
	if changed > 0 && os.Getenv("RAIN_WAVE_PRODUCT_PROBES") != "" {
		for mode := 1; mode < 8; mode++ {
			probe := v.productProbe(c, key, transforms, opacity, mode)
			if v.err != nil {
				return
			}
			count, maximum := 0, 0
			for y := range c.Size[1] {
				for x := range c.Size[0] {
					n := color.NRGBAModel.Convert(ref.At(x, y)).(color.NRGBA)
					want := [4]uint8{uint8((uint32(n.R)*uint32(n.A) + 127) / 255), uint8((uint32(n.G)*uint32(n.A) + 127) / 255), uint8((uint32(n.B)*uint32(n.A) + 127) / 255), n.A}
					different := false
					for k, b := range want {
						d := int(probe[(y*c.Size[0]+x)*4+k]) - int(b)
						if d < 0 {
							d = -d
						}
						maximum = max(maximum, d)
						different = different || d != 0
					}
					if different {
						count++
					}
				}
			}
			fmt.Printf("native_product_probe %s mode=%d changed=%d max=%d\n", c.Name, mode, count, maximum)
		}
	}
	fmt.Printf("native_product_wave %s changed_rgba_pixels=%d max_error=%d sum=%d raster_builds=%d mask_builds=%d\n", c.Name, changed, maximum, sum, v.product.cache.builds, v.product.maskBuilds)
}

// Diagnostic isolation only: substitute independently recorded quads (bit 1),
// source texture backing sizes (bit 2), or mask quad/backing (bit 4), so a failed
// exact comparison identifies the responsible stage. Never called by the app.
func (v *waveCompositorDiagnostic) productProbe(c waveCompositorCase, key nativeWaveLayoutKey, transforms [2][3]float32, opacity float32, mode int) []byte {

	l := &v.product.layout
	pass, clip, root := l.compositorRects()
	composed, output := newRenderSurface(image.Rectangle{Max: l.surface.Size()}), newRenderSurface(image.Rectangle{Max: l.surface.Size()})
	defer composed.Dispose()
	defer output.Dispose()
	stage := []float32{l.stage[0] - l.root[0] - float32(pass[0]), l.stage[1] - l.root[1] - float32(pass[1])}
	globalQuad := func(q waveRecordedQuad) waveRecordedQuad {
		q.Transform[3] += c.PassToRoot[3] - l.root[0]
		q.Transform[7] += c.PassToRoot[7] - l.root[1]
		q.Clip[0] += int(c.PassToRoot[3] - l.root[0])
		q.Clip[1] += int(c.PassToRoot[7] - l.root[1])
		q.Pass = pass
		return q
	}
	for i := range 2 {
		cached, err := v.product.cache.raster(l.specs[i], v.product.raster)
		if err != nil {
			v.err = err
			return nil
		}
		quads := waveLayerQuads(l.layerAt(i, key.scale, transforms[i]), clip, pass, root)
		for j, tile := range cached.tiles {
			q := quads[j]
			if mode&1 != 0 {
				q = globalQuad(c.Layers[i].Tiles[j].Quads[0])
			}
			backing := []float32{float32(tile.bounds.Dx()), float32(tile.bounds.Dy())}
			if mode&2 != 0 {
				backing = c.Layers[i].Tiles[j].ResourceSize[:]
			}
			waveDrawTile(composed, tile.image, q, backing, stage, l.size[:], float32(16*key.scale), float32(math.Round(float64(opacity)*255))/255, 1, v.product.layer)
		}
	}
	if mode&4 != 0 {
		tile := c.Mask.Tiles[0]
		waveDrawMaskTile(output, composed, v.product.mask, globalQuad(tile.Quads[0]), tile.ResourceSize[:], stage, l.size[:], float32(16*key.scale), 0, v.product.maskSample)
	} else {
		ox := max(0, int(math.Floor(float64(float32(pass[0])+l.root[0]-l.maskOrigin[0]))))
		oy := max(0, int(math.Floor(float64(float32(pass[1])+l.root[1]-l.maskOrigin[1]))))
		w, h := l.maskExtent.X-ox, l.maskExtent.Y-oy
		q := waveRecordedQuad{Rect: [4]int{0, 0, w, h}, Visible: [4]int{0, 0, w, h}, Pass: pass, LayerRect: [4]int{-ox, -oy, l.maskExtent.X, l.maskExtent.Y}, Texture: [4]float32{float32(ox), float32(oy), float32(w), float32(h)}, Transform: [16]float32{1, 0, 0, l.maskOrigin[0] - l.root[0] + float32(ox), 0, 1, 0, l.maskOrigin[1] - l.root[1] + float32(oy), 0, 0, 1, 0, 0, 0, 0, 1}}
		waveDrawMaskTile(output, composed, v.product.mask, q, []float32{float32(v.product.mask.Bounds().Dx()), float32(v.product.mask.Bounds().Dy())}, stage, l.size[:], float32(16*key.scale), 0, v.product.maskSample)
	}
	origin := image.Pt(int(math.Round(c.Hero.X*c.DPR)), int(math.Round(c.Hero.Y*c.DPR)))
	dst := newRenderSurface(image.Rectangle{Min: origin, Max: origin.Add(image.Pt(c.Size[0], c.Size[1]))})
	defer dst.Dispose()
	op := &ebiten.DrawImageOptions{}
	op.GeoM.Translate(float64(l.surface.Min.X), float64(l.surface.Min.Y))
	dst.DrawImage(output, op)
	pixels := make([]byte, c.Size[0]*c.Size[1]*4)
	dst.ReadPixels(pixels)
	return pixels
}
