package rainui

// Candidate source-SVG paint, confined to tests until independent complete
// source/compositor checks pass. Never called by the application's Draw loop.
import (
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"
)

func waveDiagnosticCoverage(front, stroke bool, width, height, dpr float64) ([]float64, int, int) {
	sx, sy := float32(width/420)*float32(dpr), float32(height/220)*float32(dpr)
	var edges []waveEdge
	var bounds image.Rectangle
	if stroke {
		edges, bounds = waveStrokeEdges(front, sx, sy)
	} else {
		edges, bounds = waveFillEdges(front, sx, sy)
	}
	if bounds.Dx()*bounds.Dy() <= 256*256 && max(bounds.Dx(), bounds.Dy()) <= 1024 {
		values, w, h := waveMSAAEdgeValues(edges, bounds, width, height, dpr)
		out := make([]float64, len(values))
		for i, v := range values {
			out[i] = float64(v)
		}
		return out, w, h
	}
	var inner, outer []wavePoint
	if stroke {
		inner, outer = waveStrokeRamps(front, width, height, dpr)
	} else {
		inner, outer = waveFillRamps(front, width, height, dpr)
	}
	values, w, h := waveCoverageValues(inner, outer, width, height, dpr)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			clip := min(1, max(0, math.Ceil(width)*dpr-float64(x))) * min(1, max(0, math.Floor(height)*dpr-float64(y)))
			values[y*w+x] = min(1, max(0, values[y*w+x])) * clip
		}
	}
	return values, w, h
}

func waveDiagnosticPaint(front bool, width, height, dpr float64) map[string]*image.RGBA {
	fill, w, h := waveDiagnosticCoverage(front, false, width, height, dpr)
	stroke, _, _ := waveDiagnosticCoverage(front, true, width, height, dpr)
	result := make(map[string]*image.RGBA)
	for _, mode := range []string{"fillpaint", "strokepaint", "paint"} {
		result[mode] = image.NewRGBA(image.Rect(0, 0, w, h))
	}
	normalize := float32(1.0 / 255)
	lo, hi, sa, bx, bw := float32(23)*normalize, float32(5)*normalize, float32(56)*normalize, float32(136.04151916503906), float32(283.95849609375)
	if front {
		lo, hi, sa, bx, bw = float32(28)*normalize, float32(5)*normalize, float32(71)*normalize, 169.34375, 250.65625
	}
	store := func(v float32) float32 {
		return float32(max(0, math.Ceil(math.Floor(float64(v)*4096)/4096*255-.5))) / 255
	}
	sx, sy := float32(width/420)*float32(dpr), float32(height/220)*float32(dpr)
	unit := float32(1 / float32(math.Sqrt(2)))
	unit *= unit
	ix, iy := (1/bw)*(1/sx), (1/float32(220))*(1/sy)
	gx, gy, gt := unit*ix, unit*iy, unit*(-bx*(1/bw))
	// Capture-only tiling. The root document is 800 CSS pixels wide, whereas
	// captureScreenshot temporarily uses its smaller clip as the raster base.
	// This is not the production SVG layer's tile arrangement.
	tileWidth := w + 2
	if dpr > 1 {
		captureWidth := math.Ceil(width/4) * 4 * dpr
		tileWidth = int(math.Ceil((captureWidth/2+2)/32)) * 32
	}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			t := min(float32(1), max(float32(0), gx*(float32(x)+.5)+gy*(float32(y)+.5)+gt+.00001))
			raw := lo + (hi-lo)*t
			a := store(raw * float32(fill[y*w+x]))
			// Skia's DitherUtils.cpp / make_dither_effect: RGB dithering
			// precedes geometric coverage and leaves alpha unchanged.
			tx, ty := x-max(0, (x-1)/(tileWidth-2))*(tileWidth-2), y-max(0, (y-1)/254)*254
			m := (ty&1)<<5 | (tx&1)<<4 | (ty&2)<<2 | (tx&2)<<1 | (ty&4)>>1 | (tx&4)>>2
			lut := float32(math.Floor((float64(m)/64+1.0/128)*255 + .5))
			dither := (lut*normalize - .5) * normalize
			rgb := store(min(raw, max(0, raw+dither)) * float32(fill[y*w+x]))
			b := store(sa * float32(stroke[y*w+x]))
			byteOf := func(v float32) uint8 { return uint8(math.Floor(float64(v)*255 + .5)) }
			fa, fc, sb := byteOf(a), byteOf(rgb), byteOf(b)
			ca, cc := byteOf(b+a*(1-b)), byteOf(b+rgb*(1-b))
			for mode, value := range map[string]color.RGBA{
				"fillpaint":   {fc, fc, fc, fa},
				"strokepaint": {sb, sb, sb, sb},
				"paint":       {cc, cc, cc, ca},
			} {
				result[mode].SetRGBA(x, y, value)
			}
		}
	}
	return result
}

func TestWavePaintOriginalSizes(t *testing.T) {
	source := os.Getenv("RAIN_WAVE_ALL_PRIMITIVES")
	if source == "" {
		t.Skip("requires independent original SVG paint at four widths")
	}
	data, err := os.ReadFile(filepath.Join(source, "reference.json"))
	if err != nil {
		t.Fatal(err)
	}
	var ref struct {
		Cases []struct {
			Name, Kind, Mode string
			W, H, DPR        float64
		}
	}
	if err = json.Unmarshal(data, &ref); err != nil {
		t.Fatal(err)
	}
	passed, total := 0, 0
	var current string
	var candidate map[string]*image.RGBA
	for _, c := range ref.Cases {
		if c.Mode != "fillpaint" && c.Mode != "strokepaint" && c.Mode != "paint" {
			continue
		}
		total++
		key := fmt.Sprintf("%g/%g/%g/%s", c.W, c.H, c.DPR, c.Kind)
		// The source captures each dimension/kind/DPR together. Retain only
		// one candidate here, not a growing image cache inside the test.
		if current != key {
			current = key
			candidate = waveDiagnosticPaint(c.Kind == "front", c.W, c.H, c.DPR)
		}
		f, e := os.Open(filepath.Join(source, c.Name+".png"))
		if e != nil {
			t.Fatal(e)
		}
		img, e := png.Decode(f)
		f.Close()
		if e != nil {
			t.Fatal(e)
		}
		got := candidate[c.Mode]
		changedPixels, changedChannels, changedAlpha, maxError := 0, 0, 0, 0
		for y := 0; y < img.Bounds().Dy(); y++ {
			for x := 0; x < img.Bounds().Dx(); x++ {
				// A screenshot is straight-alpha PNG. Reconstruct premultiplied
				// bytes by nearest rounding, not by truncating Go's 16-bit RGBA.
				// This is explicitly a PNG reconstruction, not raw GPU evidence.
				n := color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
				premul := func(v uint8) uint32 { return (uint32(v)*uint32(n.A) + 127) / 255 }
				want := [4]uint32{premul(n.R), premul(n.G), premul(n.B), uint32(n.A)}
				p := got.RGBAAt(x, y)
				actual := [4]uint32{uint32(p.R), uint32(p.G), uint32(p.B), uint32(p.A)}
				pixelDiffers := false
				for ch := range want {
					d := int(actual[ch]) - int(want[ch])
					if d < 0 {
						d = -d
					}
					if d != 0 {
						pixelDiffers = true
						changedChannels++
						maxError = max(maxError, d)
						if ch == 3 {
							changedAlpha++
						}
					}
				}
				if pixelDiffers {
					changedPixels++
					if changedPixels <= 3 {
						t.Logf("%s (%d,%d) native=%v source=%v", c.Name, x, y, actual, want)
					}
				}
			}
		}
		if changedChannels != 0 {
			t.Errorf("%s changed_pixels=%d changed_channels=%d changed_alpha=%d max_error=%d", c.Name, changedPixels, changedChannels, changedAlpha, maxError)
		} else {
			passed++
		}
	}
	t.Logf("independent_source_paint_png_reconstructed_rgba exact=%d total=%d", passed, total)
	if total != 96 {
		t.Fatal("incomplete independent source paint cases", total)
	}
}
