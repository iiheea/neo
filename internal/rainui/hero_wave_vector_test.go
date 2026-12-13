package rainui

import (
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"
)

// Optional unpainted native geometry export for investigating the original
// GPU's atlas transform. The export is diagnostic input, never a render oracle.
func TestWaveAtlasInputs(t *testing.T) {
	out := os.Getenv("RAIN_WAVE_DIAGNOSTIC_OUT")
	if out == "" {
		t.Skip("optional diagnostic export")
	}
	type segment struct {
		Line   bool
		Points [][2]float32
	}
	type sample struct {
		Front                    bool
		DPR                      float64
		W, H                     float64
		SX, SY                   float32
		Segments                 []segment
		Edges                    [][2][2]float32
		Bounds                   image.Rectangle
		FillInner, FillOuter     [][2]float32
		StrokeInner, StrokeOuter [][2]float32
	}
	var samples []sample
	widths := []float64{658.75}
	if os.Getenv("RAIN_WAVE_ALL_PRIMITIVES") != "" {
		widths = append(widths, 404.78125, 732.5625, 523.953125)
	}
	for _, width := range widths {
		for _, front := range []bool{false, true} {
			for _, dpr := range []float64{1, 1.25, 1.5, 2} {
				sx, sy := float32(width/420)*float32(dpr), float32(213.4375/220)*float32(dpr)
				s := sample{Front: front, DPR: dpr, W: width, H: 213.4375, SX: sx, SY: sy}
				in, ext := waveFillRamps(front, width, 213.4375, dpr)
				for _, p := range in {
					s.FillInner = append(s.FillInner, [2]float32{p.x, p.y})
				}
				for _, p := range ext {
					s.FillOuter = append(s.FillOuter, [2]float32{p.x, p.y})
				}
				in, ext = waveStrokeRamps(front, width, 213.4375, dpr)
				for _, p := range in {
					s.StrokeInner = append(s.StrokeInner, [2]float32{p.x, p.y})
				}
				for _, p := range ext {
					s.StrokeOuter = append(s.StrokeOuter, [2]float32{p.x, p.y})
				}
				for _, q := range waveStrokeOutline(front, max(sx, sy)) {
					p := q.p[:]
					if q.line {
						p = []wavePoint{q.p[0], q.p[2]}
					}
					seg := segment{Line: q.line}
					for _, p := range p {
						seg.Points = append(seg.Points, [2]float32{p.x, p.y})
					}
					s.Segments = append(s.Segments, seg)
				}
				edges, bounds := waveStrokeEdges(front, sx, sy)
				s.Bounds = bounds
				for _, edge := range edges {
					s.Edges = append(s.Edges, [2][2]float32{{edge.a.x, edge.a.y}, {edge.b.x, edge.b.y}})
				}
				samples = append(samples, s)
			}
		}
	}
	data, err := json.Marshal(samples)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(out, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(out, "atlas-inputs.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestWaveCompositorStrokeGeometry(t *testing.T) {
	directory := os.Getenv("RAIN_WAVE_MATRIX")
	output := os.Getenv("RAIN_WAVE_DIAGNOSTIC_OUT")
	if directory == "" || output == "" {
		t.Skip("requires original matrix and independent geometry output")
	}
	data, err := os.ReadFile(filepath.Join(directory, "compositor-inputs.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []waveCompositorCase
	if err = json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	type geometry struct {
		Name         string
		Front        bool
		SX, SY       float32
		Bounds       image.Rectangle
		Inner, Outer [][2]float32
		Triangles    [][3][2]float32
		Edges        [][2][2]float32
	}
	var result []geometry
	for _, c := range cases {
		_, wave := heroWaveLayout(c.Hero.W, c.Hero.H)
		for _, l := range c.Layers {
			if len(l.Tiles) == 0 {
				t.Fatal("source tiles missing")
			}
			sx, sy := float32(wave.w/420)*l.Tiles[0].Raster[0], float32(wave.h/220)*l.Tiles[0].Raster[1]
			edges, bounds := waveStrokeEdges(l.Front, sx, sy)
			inner, outer := waveStrokeRampsAtScale(l.Front, sx, sy)
			g := geometry{Name: c.Name, Front: l.Front, SX: sx, SY: sy, Bounds: bounds}
			for _, e := range edges {
				g.Edges = append(g.Edges, [2][2]float32{{e.a.x, e.a.y}, {e.b.x, e.b.y}})
			}
			for _, p := range inner {
				g.Inner = append(g.Inner, [2]float32{p.x, p.y})
			}
			for _, p := range outer {
				g.Outer = append(g.Outer, [2]float32{p.x, p.y})
			}
			triangles, err := waveSweepTriangles(inner)
			if err != nil && !(bounds.Dx()*bounds.Dy() <= 256*256 && max(bounds.Dx(), bounds.Dy()) <= 1024) {
				t.Fatalf("%s front=%t: %v", c.Name, l.Front, err)
			}
			for _, q := range triangles {
				g.Triangles = append(g.Triangles, [3][2]float32{{q[0].x, q[0].y}, {q[1].x, q[1].y}, {q[2].x, q[2].y}})
			}
			result = append(result, g)
		}
	}
	if err = os.MkdirAll(output, 0700); err != nil {
		t.Fatal(err)
	}
	data, err = json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(output, "stroke-geometry.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
}

// Independently expanded outlines catch curve subdivision/normalization/order
// errors before GPU tests. This diagnostic fixture is not source DOM pixels.
func TestWaveStrokeOutlineIndependentGeometry(t *testing.T) {
	data, err := os.ReadFile("testdata/wave-stroke-outline-diagnostic.json")
	if err != nil {
		t.Fatal(err)
	}
	var source struct {
		Cases []struct {
			Front    bool
			Scale    float32
			Segments []struct {
				Line   bool
				Points [][2]float32
			}
		}
	}
	if err = json.Unmarshal(data, &source); err != nil || len(source.Cases) < 20 {
		t.Fatal("incomplete independent diagnostic geometry", err)
	}
	for _, c := range source.Cases {
		got := waveStrokeOutline(c.Front, c.Scale)
		if len(got) != len(c.Segments) {
			t.Errorf("front=%v scale=%g segments %d want %d", c.Front, c.Scale, len(got), len(c.Segments))
			continue
		}
		for i, want := range c.Segments {
			q := got[i]
			if q.line != want.Line {
				t.Errorf("front=%v scale=%g segment=%d kind mismatch", c.Front, c.Scale, i)
				continue
			}
			points := q.p[:]
			if q.line {
				points = []wavePoint{q.p[0], q.p[2]}
			}
			for j, p := range points {
				if p.x != want.Points[j][0] || p.y != want.Points[j][1] {
					t.Errorf("front=%v scale=%g segment=%d point=%d got=%v want=%v", c.Front, c.Scale, i, j, p, want.Points[j])
					break
				}
			}
		}
	}
}

// Broader dimensions are independent original SVG captures. Passing a single
// known size is insufficient evidence for installing a replacement renderer.
func TestWaveCoverageOriginalSizes(t *testing.T) {
	source := os.Getenv("RAIN_WAVE_ALL_PRIMITIVES")
	if source == "" {
		t.Skip("requires independent original SVG dimensions")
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
	for _, c := range ref.Cases {
		if c.Mode != "stroke" && c.Mode != "fill" {
			continue
		}
		total++
		front := c.Kind == "front"
		var got *image.Alpha
		if c.Mode == "fill" {
			_, bounds := waveFillEdges(front, float32(c.W/420)*float32(c.DPR), float32(c.H/220)*float32(c.DPR))
			if bounds.Dx()*bounds.Dy() <= 256*256 {
				got = waveFillMSAA(front, c.W, c.H, c.DPR)
			} else {
				got = waveFillCoverage(front, c.W, c.H, c.DPR)
			}
		} else {
			_, bounds := waveStrokeEdges(front, float32(c.W/420)*float32(c.DPR), float32(c.H/220)*float32(c.DPR))
			if bounds.Dx()*bounds.Dy() <= 256*256 {
				got = waveStrokeMSAA(front, c.W, c.H, c.DPR)
			} else {
				got = waveStrokeCoverage(front, c.W, c.H, c.DPR)
			}
		}
		f, err := os.Open(filepath.Join(source, c.Name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(f)
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		changed, delta := 0, 0
		var actualEdges []waveEdge
		var edgeBounds image.Rectangle
		if c.Mode == "stroke" {
			actualEdges, edgeBounds = waveStrokeEdges(front, float32(c.W/420)*float32(c.DPR), float32(c.H/220)*float32(c.DPR))
		}
		for y := 0; y < img.Bounds().Dy(); y++ {
			for x := 0; x < img.Bounds().Dx(); x++ {
				_, _, _, expected := img.At(x, y).RGBA()
				v := got.AlphaAt(x, y).A
				d := int(expected>>8) - int(v)
				if d < 0 {
					d = -d
				}
				if d != 0 {
					changed++
					delta = max(delta, d)
					if changed <= 3 {
						t.Logf("%s (%d,%d) native=%d source=%d", c.Name, x, y, v, expected>>8)
						for si, sp := range waveMSAASamples {
							px, py := float32(x-edgeBounds.Min.X)+float32(sp[1])/16, float32(y-edgeBounds.Min.Y)+float32(sp[0])/16
							for j, e := range actualEdges {
								dd := waveLineDistanceSquared(wavePoint{px, py}, e.a, e.b)
								if dd < .0001 {
									t.Logf("sample=%d edge=%d %v at=%v dist=%g", si, j, e, wavePoint{px, py}, dd)
								}
							}
						}
					}
				}
			}
		}
		if changed != 0 {
			t.Errorf("%s changed_alpha_pixels=%d max_error=%d", c.Name, changed, delta)
		} else {
			passed++
		}
	}
	t.Logf("independent_source_coverage exact=%d total=%d", passed, total)
	if total != 64 {
		t.Fatal("incomplete original source cases", total)
	}
}

func TestWavePaintOriginalSVG(t *testing.T) {
	source := os.Getenv("RAIN_WAVE_PRIMITIVES")
	if source == "" {
		t.Skip("requires independent original SVG paint")
	}
	out := os.Getenv("RAIN_WAVE_DIAGNOSTIC_OUT")
	for _, dpr := range []float64{1, 1.25, 1.5, 2} {
		for _, front := range []bool{false, true} {
			kind := "back"
			if front {
				kind = "front"
			}
			name := fmt.Sprintf("%s-paint-%g", kind, dpr)
			file, err := os.Open(filepath.Join(source, name+".png"))
			if err != nil {
				t.Fatal(err)
			}
			ref, err := png.Decode(file)
			file.Close()
			if err != nil {
				t.Fatal(err)
			}
			inner, outer := waveFillRamps(front, 658.75, 213.4375, dpr)
			fill, w, h := waveCoverageValues(inner, outer, 658.75, 213.4375, dpr)
			msaaValues, _, _ := waveStrokeMSAAValues(front, 658.75, 213.4375, dpr)
			var strokeValues []float64
			if dpr == 2 {
				in, ext := waveStrokeRamps(front, 658.75, 213.4375, dpr)
				strokeValues, _, _ = waveCoverageValues(in, ext, 658.75, 213.4375, dpr)
			}
			got := image.NewAlpha(image.Rect(0, 0, w, h))
			fillGot := image.NewAlpha(got.Rect)
			strokeGot := image.NewAlpha(got.Rect)
			changed, maxError := 0, 0
			normalize := float32(1.0 / 255)
			lo, hi, strokeAlpha, bboxX, bboxW := float32(23)*normalize, float32(5)*normalize, float32(56)*normalize, float32(136.04151916503906), float32(283.95849609375)
			if front {
				lo, hi, strokeAlpha, bboxX, bboxW = float32(28)*normalize, float32(5)*normalize, float32(71)*normalize, 169.34375, 250.65625
			}
			store := func(v float32) float32 {
				return float32(max(0, math.Ceil(math.Floor(float64(v)*4096)/4096*255-.5))) / 255
			}
			sx, sy := float32(658.75/420)*float32(dpr), float32(213.4375/220)*float32(dpr)
			unit := float32(1 / float32(math.Sqrt(2)))
			unit *= unit
			invX, invY := (1/bboxW)*(1/sx), (1/float32(220))*(1/sy)
			gx, gy, gt := unit*invX, unit*invY, unit*(-bboxX*(1/bboxW))
			for y := 0; y < ref.Bounds().Dy(); y++ {
				for x := 0; x < ref.Bounds().Dx(); x++ {
					alpha := float32(0)
					if x < w && y < h {
						pos := min(float32(1), max(float32(0), gx*(float32(x)+.5)+gy*(float32(y)+.5)+gt+.00001))
						clip := min(1, max(0, 659*dpr-float64(x))) * min(1, max(0, 213*dpr-float64(y)))
						a := store((lo + (hi-lo)*pos) * float32(fill[y*w+x]*clip))
						coverage := msaaValues[y*w+x]
						if strokeValues != nil {
							coverage = float32(min(1, max(0, strokeValues[y*w+x])) * clip)
						}
						b := store(strokeAlpha * coverage)
						fillGot.Pix[y*w+x] = uint8(math.Round(float64(a) * 255))
						strokeGot.Pix[y*w+x] = uint8(math.Round(float64(b) * 255))
						alpha = float32(math.Floor(float64(b+a*(1-b))*255+.5)) / 255
						got.Pix[y*w+x] = uint8(math.Round(float64(alpha) * 255))
					}
					_, _, _, expected := ref.At(x, y).RGBA()
					delta := int(expected>>8) - int(math.Round(float64(alpha)*255))
					if delta < 0 {
						delta = -delta
					}
					if delta != 0 {
						changed++
					}
					maxError = max(maxError, delta)
				}
			}
			if out != "" {
				if err = os.MkdirAll(out, 0700); err != nil {
					t.Fatal(err)
				}
				f, e := os.Create(filepath.Join(out, name+"-native.png"))
				if e != nil {
					t.Fatal(e)
				}
				e = png.Encode(f, got)
				f.Close()
				if e != nil {
					t.Fatal(e)
				}
			}
			t.Logf("%s changed_alpha_pixels=%d max_error=%d", name, changed, maxError)
			for mode, img := range map[string]*image.Alpha{"fillpaint": fillGot, "strokepaint": strokeGot} {
				f, err := os.Open(filepath.Join(source, fmt.Sprintf("%s-%s-%g.png", kind, mode, dpr)))
				if err != nil {
					t.Fatal(err)
				}
				r, err := png.Decode(f)
				f.Close()
				if err != nil {
					t.Fatal(err)
				}
				n := 0
				for y := 0; y < r.Bounds().Dy(); y++ {
					for x := 0; x < r.Bounds().Dx(); x++ {
						_, _, _, a := r.At(x, y).RGBA()
						b := img.AlphaAt(x, y).A
						if uint8(a>>8) != b {
							n++
							if n <= 8 {
								t.Logf("%s-%s-%g (%d,%d) native=%d source=%d", kind, mode, dpr, x, y, b, a>>8)
							}
						}
					}
				}
				t.Logf("%s-%s-%g changed=%d", kind, mode, dpr, n)
			}
			if changed != 0 {
				t.Errorf("%s original paint differs", name)
			}
		}
	}
}

// Explicit diagnostic command, never part of normal tests without a source
// directory. Exact comparison fails on every changed alpha byte, including
// transparent pixels outside the path; no ignored bottom rows or tolerance.
func TestWaveStrokeMSAAOriginalSVG(t *testing.T) {
	source := os.Getenv("RAIN_WAVE_PRIMITIVES")
	if source == "" {
		t.Skip("requires independently captured SVG primitives")
	}
	out := os.Getenv("RAIN_WAVE_DIAGNOSTIC_OUT")
	for _, dpr := range []float64{1, 1.25, 1.5, 2} {
		for _, front := range []bool{false, true} {
			for _, mode := range []string{"stroke", "fill"} {
				kind := "back"
				if front {
					kind = "front"
				}
				name := fmt.Sprintf("%s-%s-%g", kind, mode, dpr)
				file, err := os.Open(filepath.Join(source, name+".png"))
				if err != nil {
					t.Fatal(err)
				}
				ref, err := png.Decode(file)
				file.Close()
				if err != nil {
					t.Fatal(err)
				}
				got := waveStrokeMSAA(front, 658.75, 213.4375, dpr)
				if dpr == 2 {
					got = waveStrokeCoverage(front, 658.75, 213.4375, dpr)
				}
				if mode == "fill" {
					got = waveFillCoverage(front, 658.75, 213.4375, dpr)
				}
				changed, maxError := 0, 0
				if out != "" {
					if err = os.MkdirAll(out, 0700); err != nil {
						t.Fatal(err)
					}
					f, e := os.Create(filepath.Join(out, name+"-native.png"))
					if e != nil {
						t.Fatal(e)
					}
					e = png.Encode(f, got)
					f.Close()
					if e != nil {
						t.Fatal(e)
					}
				}
				for y := 0; y < ref.Bounds().Dy(); y++ {
					for x := 0; x < ref.Bounds().Dx(); x++ {
						_, _, _, a := ref.At(x, y).RGBA()
						b := uint32(0)
						if image.Pt(x, y).In(got.Bounds()) {
							b = uint32(got.AlphaAt(x, y).A)
						}
						delta := int(a>>8) - int(b)
						if delta < 0 {
							delta = -delta
						}
						if delta != 0 {
							changed++
							if changed <= 3 && mode == "stroke" && dpr != 2 {
								edges, box := waveStrokeEdges(front, float32(658.75/420)*float32(dpr), float32(213.4375/220)*float32(dpr))
								for si, sp := range waveMSAASamples {
									px, py := float32(x-box.Min.X)+float32(sp[0])/16, float32(y-box.Min.Y)+float32(sp[1])/16
									if box.Dy() > box.Dx() {
										px, py = float32(x-box.Min.X)+float32(sp[1])/16, float32(y-box.Min.Y)+float32(sp[0])/16
									}
									closest, index := float32(math.Inf(1)), 0
									for j, edge := range edges {
										d := waveLineDistanceSquared(wavePoint{px, py}, edge.a, edge.b)
										if d < closest {
											closest, index = d, j
										}
									}
									if closest < .0001 {
										t.Logf("%s x=%d y=%d sample=%d at=%v edge=%d %v dist=%g", name, x, y, si, wavePoint{px, py}, index, edges[index], closest)
									}
								}
							}
						}
						maxError = max(maxError, delta)
					}
				}
				t.Logf("%s changed_alpha_pixels=%d max_error=%d", name, changed, maxError)
				if changed != 0 {
					t.Errorf("%s source SVG coverage differs", name)
				}
			}
		}
	}
}
