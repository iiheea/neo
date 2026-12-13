package rainui

// Draw the actual Go orb on a transparent surface at the same 60Hz timestamps
// as the untouched shipped source core. No controller or network is involved.
import (
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"rain/internal/kernel"

	"github.com/hajimehoshi/ebiten/v2"
)

type connectionRenderFrame struct {
	Frame     int                        `json:"frame"`
	State     string                     `json:"state"`
	OK        float64                    `json:"ok"`
	Bad       float64                    `json:"bad"`
	Particles []connectionRenderParticle `json:"particles"`
}
type connectionRenderParticle struct {
	I               int `json:"i"`
	X, Y, Z, DX, DY float64
}
type connectionRenderCheck struct {
	out          string
	g            *Game
	frames       []connectionRenderFrame
	index, frame int
	err          error
	evidence     []map[string]any
	probes       map[[2]int]bool
	extent       int
}

func CheckConnectionMotion(source, out string, dpr float64) error {
	if dpr < 1 || dpr > 2 || math.IsNaN(dpr) {
		return fmt.Errorf("connection reference DPR must be between 1 and 2")
	}
	data, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	var original struct {
		Frames []connectionRenderFrame `json:"frames"`
	}
	if err = json.Unmarshal(data, &original); err != nil {
		return err
	}
	if len(original.Frames) == 0 {
		return fmt.Errorf("no source orb frames")
	}
	if err = os.MkdirAll(out, 0700); err != nil {
		return err
	}
	code, err := resources.ReadFile("shaders/dots.kage")
	if err != nil {
		return err
	}
	shader, err := ebiten.NewShader(code)
	if err != nil {
		return err
	}
	defer shader.Dispose()
	o := newOrb()
	a, b, c := point3{-.52, .02, 0}, point3{-.16, .38, 0}, point3{.56, -.36, 0}
	l1, l2 := math.Hypot(b.x-a.x, b.y-a.y), math.Hypot(c.x-b.x, c.y-b.y)
	for i := range o.dots {
		p := &o.dots[i]
		p.r1 = float64(float32((float64((2*i)%180) + .5) / 180))
		p.r2 = float64(float32((float64((2*i+1)%180) + .5) / 180))
		from, to, l := a, b, l1
		d := (float64(i) + .5) / 180 * (l1 + l2)
		if d > l1 {
			d -= l1
			from, to, l = b, c, l2
		}
		u, j := d/l, (p.r1-.5)*.11
		p.check = sourcePoint(point3{mix(from.x, to.x, u) - (to.y-from.y)/l*j, mix(from.y, to.y, u) + (to.x-from.x)/l*j, (p.r2 - .5) * .5})
	}
	g := &Game{scale: dpr, orb: o, orbRect: rect{54, 54, 74, 74}, content: rect{0, 0, 182, 182}, dotShader: shader, dotVertices: make([]ebiten.Vertex, 0, 180*40), dotIndices: make([]uint32, 0, 180*90)}
	defer g.releaseOverview()
	v := &connectionRenderCheck{out: out, g: g, frames: original.Frames, extent: int(math.Round(182 * dpr))}
	if path := os.Getenv("RAIN_ORB_DIAGNOSTIC_PROBES"); path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var probes []struct{ Frame, Particle int }
		if err = json.Unmarshal(data, &probes); err != nil {
			return err
		}
		v.probes = map[[2]int]bool{}
		for _, p := range probes {
			v.probes[[2]int{p.Frame, p.Particle}] = true
		}
	}
	ebiten.SetWindowSize(182, 182)
	ebiten.SetWindowDecorated(false)
	hideAutomatedWindow()
	ebiten.SetRunnableOnUnfocused(true)
	ebiten.SetWindowMousePassthrough(true)
	graphics := ebiten.GraphicsLibraryVulkan
	if os.Getenv("RAIN_ORB_DIAGNOSTIC_DIRECTX") == "1" {
		graphics = ebiten.GraphicsLibraryDirectX
	}
	if err = ebiten.RunGameWithOptions(v, &ebiten.RunGameOptions{ScreenTransparent: graphics != ebiten.GraphicsLibraryDirectX, GraphicsLibrary: graphics, InitUnfocused: true, SkipTaskbar: true}); err != nil {
		return err
	}
	if v.err != nil {
		return v.err
	}
	bdata, err := json.MarshalIndent(map[string]any{"vulkan": ebiten.ReadVulkanDebugInfo(), "frames": v.evidence, "source": source, "dpr": dpr, "extent": v.extent, "scope": "full 180-particle source simulation and native transparent GPU output; no connection lifecycle or desktop input claim"}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(out, "frames.json"), bdata, 0600)
}
func (v *connectionRenderCheck) Layout(w, h int) (int, int) { return 182, 182 }
func (v *connectionRenderCheck) Update() error {
	if v.err != nil || v.index >= len(v.frames) {
		return ebiten.Termination
	}
	return nil
}
func (v *connectionRenderCheck) Draw(screen *ebiten.Image) {
	if v.err != nil || v.index >= len(v.frames) {
		return
	}
	f := v.frames[v.index]
	g := v.g
	o := g.orb
	if f.State == "done" {
		g.view.Status.Phase = kernel.Running
	} else {
		g.view.Status.Phase = kernel.Idle
	}
	for v.frame < f.Frame {
		v.frame++
		if next := map[int]string{60: "thinking", 150: "done", 240: "idle", 300: "error", 400: "thinking", 440: "idle"}[v.frame]; next != "" {
			o.clock = float64(v.frame) / 60
			o.set(next)
			o.clock -= 1.0 / 60
		}
		hover := v.frame >= 20 && v.frame < 55 || v.frame >= 260 && v.frame < 290
		millis := float64(v.frame) / 60 * 1000
		previous := float64(v.frame-1) / 60 * 1000
		o.stepAt(millis, (millis-previous)/1000, 14, 5, hover)
	}
	maxDistance := 0.0
	for _, want := range f.Particles {
		p := o.dots[want.I]
		for _, pair := range [][2]float64{{p.current.x, want.X}, {p.current.y, want.Y}, {p.current.z, want.Z}, {p.dx, want.DX}, {p.dy, want.DY}} {
			maxDistance = max(maxDistance, math.Abs(pair[0]-pair[1]))
		}
	}
	img := newRenderSurface(image.Rect(0, 0, v.extent, v.extent))
	defer img.Dispose()
	g.drawOrb(img)
	pixels := make([]byte, v.extent*v.extent*4)
	img.ReadPixels(pixels)
	if err := os.WriteFile(filepath.Join(v.out, fmt.Sprintf("orb-%03d-native.rgba", f.Frame)), pixels, 0600); err != nil {
		v.err = err
		return
	}
	if v.index < 2 || len(v.probes) > 0 {
		// Independently inspect the same production draw batch one particle at
		// a time. Retain draw order and native vertex/shader data unchanged.
		base := 0
		for i, p := range o.dots {
			x, y := float32(37+p.current.x*29.6+p.dx), float32(37+p.current.y*29.6+p.dy)
			radius := float32(1.25 * (.8 + .4*clamp((p.current.z+1)/2, 0, 1)))
			count := 40
			if (x+radius)-(x-radius) == (y+radius)-(y-radius) {
				count = 9
			}
			indices := ovalCoverageIndices[:]
			if count == 9 {
				indices = circleCoverageIndices[:]
			}
			if len(v.probes) > 0 && !v.probes[[2]int{f.Frame, i}] {
				base += count
				continue
			}
			if len(v.probes) > 0 {
				mesh, err := json.Marshal(g.dotVertices[base : base+count])
				if err == nil {
					err = os.WriteFile(filepath.Join(v.out, fmt.Sprintf("orb-%03d-particle-%03d-mesh.json", f.Frame, i)), mesh, 0600)
				}
				if err != nil {
					v.err = err
					return
				}
			}
			probe := newRenderSurface(image.Rect(0, 0, v.extent, v.extent))
			probe.DrawTrianglesShader32(g.dotVertices[base:base+count], indices, g.dotShader, nil)
			probe.ReadPixels(pixels)
			name := fmt.Sprintf("orb-%03d-particle-%03d-native.png", f.Frame, i)
			if v.index == 0 && i < 12 {
				name = fmt.Sprintf("particle-%d-native.png", i)
			}
			if err := os.WriteFile(filepath.Join(v.out, name[:len(name)-4]+".rgba"), pixels, 0600); err != nil {
				v.err = err
				return
			}
			file, err := os.Create(filepath.Join(v.out, name))
			if err == nil {
				err = png.Encode(file, &image.RGBA{Pix: pixels, Stride: v.extent * 4, Rect: image.Rect(0, 0, v.extent, v.extent)})
				if e := file.Close(); err == nil {
					err = e
				}
			}
			probe.Dispose()
			if err != nil {
				v.err = err
				return
			}
			base += count
		}
		img.ReadPixels(pixels)
	}
	file, err := os.Create(filepath.Join(v.out, fmt.Sprintf("orb-%03d-native.png", f.Frame)))
	if err == nil {
		err = png.Encode(file, &image.RGBA{Pix: pixels, Stride: v.extent * 4, Rect: image.Rect(0, 0, v.extent, v.extent)})
		if e := file.Close(); err == nil {
			err = e
		}
	}
	v.err = err
	v.evidence = append(v.evidence, map[string]any{"frame": f.Frame, "state": o.state, "max_particle_delta": maxDistance, "ok_delta": o.ok.value - f.OK, "bad_delta": o.bad.value - f.Bad, "ok": o.ok.value, "bad": o.bad.value})
	v.index++
}
