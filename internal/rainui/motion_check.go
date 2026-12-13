package rainui

// Development-only rendering entry point used by cmd/motioncheck. It exercises
// the shipped shader, never reads account data, and never changes the network.
import (
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"

	"github.com/hajimehoshi/ebiten/v2"
)

type motionFrame struct {
	Name                                            string `json:"name"`
	Width, Height, Scale, Progress, RainTime, Shade float64
	Uniforms                                        map[string]any `json:"uniforms"`
}
type motionCapture struct {
	out     string
	shader  *ebiten.Shader
	metal   *ebiten.Shader
	effect  *ebiten.Shader
	reflect *ebiten.Shader
	frames  []motionFrame
	index   int
	err     error
}

func CheckSubscriptionMotion(out string) error {
	if err := os.MkdirAll(out, 0700); err != nil {
		return err
	}
	source, err := resources.ReadFile("shaders/subscription-rain.kage")
	if err != nil {
		return err
	}
	shader, err := ebiten.NewShader(source)
	if err != nil {
		return err
	}
	defer shader.Dispose()
	v := &motionCapture{out: out, shader: shader}
	metalSource, err := resources.ReadFile("shaders/metal.kage")
	if err != nil {
		return err
	}
	v.metal, err = ebiten.NewShader(metalSource)
	if err != nil {
		return err
	}
	defer v.metal.Dispose()
	for name, target := range map[string]**ebiten.Shader{"metal-effect": &v.effect, "metal-reflection": &v.reflect} {
		code, e := resources.ReadFile("shaders/" + name + ".kage")
		if e != nil {
			return e
		}
		*target, e = ebiten.NewShader(code)
		if e != nil {
			return e
		}
		defer (*target).Dispose()
	}
	add := func(name string, w, h, scale, p, rain, shade float64) {
		// Each capture owns its parameters; later states must not overwrite it.
		scene := subScene{rainTime: rain}
		scene.value = p
		u := scene.rainUniforms(w, h, scale, shade)
		v.frames = append(v.frames, motionFrame{name, w, h, scale, p, rain, shade, u})
	}
	add("closed-0", 326, 218, 1, 0, 0, .56)
	add("closed-1", 326, 218, 1, 0, 0, .56)
	add("opening", 326, 430, 1, .5, .22, .56)
	for frame := range 21 {
		add("open-"+twoDigits(frame), 326, 640, 1, 1, float64(frame)/10+.44, .56)
	}
	add("closing", 326, 360, 1, .35, 2.7, .56)
	add("closed-after", 326, 218, 1, 0, 2.9, .56)
	add("reopened-150", 326, 640, 1.5, 1, 3.1, .56)
	add("narrow-200", 280, 640, 2, 1, 3.3, .56)
	add("closed-transparent", 326, 218, 1, 0, 0, 0)
	add("open-transparent", 326, 640, 1, 1, .44, 0)
	ebiten.SetWindowSize(326, 218)
	ebiten.SetWindowTitle("Rain motion source check")
	ebiten.SetWindowDecorated(false)
	hideAutomatedWindow()
	ebiten.SetRunnableOnUnfocused(true)
	ebiten.SetWindowMousePassthrough(true)
	err = ebiten.RunGameWithOptions(v, &ebiten.RunGameOptions{ScreenTransparent: true, GraphicsLibrary: ebiten.GraphicsLibraryVulkan, InitUnfocused: true, SkipTaskbar: true})
	if err != nil {
		return err
	}
	if v.err != nil {
		return v.err
	}
	b, err := json.MarshalIndent(v.frames, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(out, "frames.json"), b, 0600)
}
func twoDigits(i int) string                        { return string([]byte{'0' + byte(i/10), '0' + byte(i%10)}) }
func (v *motionCapture) Layout(w, h int) (int, int) { return 326, 218 }
func (v *motionCapture) Update() error {
	if v.err != nil || v.index == len(v.frames) {
		return ebiten.Termination
	}
	return nil
}
func (v *motionCapture) Draw(screen *ebiten.Image) {
	if v.index >= len(v.frames) || v.err != nil {
		return
	}
	f := v.frames[v.index]
	w, h := int(f.Width*f.Scale), int(f.Height*f.Scale)
	layer := ebiten.NewImage(w, h)
	layer.DrawRectShader(w, h, v.shader, &ebiten.DrawRectShaderOptions{Uniforms: f.Uniforms})
	pixels := make([]byte, w*h*4)
	layer.ReadPixels(pixels)
	layer.Dispose()
	if f.Progress == 0 && f.Shade == 0 {
		for _, value := range pixels {
			if value != 0 {
				v.err = fmt.Errorf("closed transparent subscription has residual decoration: %s", f.Name)
				return
			}
		}
	}
	file, err := os.Create(filepath.Join(v.out, f.Name+"-native.png"))
	if err == nil {
		err = png.Encode(file, &image.RGBA{Pix: pixels, Stride: w * 4, Rect: image.Rect(0, 0, w, h)})
		if closeErr := file.Close(); err == nil {
			err = closeErr
		}
	}
	v.err = err
	if v.index < 4 && v.err == nil {
		layer := ebiten.NewImage(96, 96)
		layer.DrawRectShader(96, 96, v.metal, &ebiten.DrawRectShaderOptions{Uniforms: map[string]any{
			"Size": []float32{96, 96}, "Time": float32(v.index) * .5, "Opacity": float32(1),
			"Repetition": float32(2), "Softness": float32(.09), "Shift": float32(.75),
			"ColorTint": []float32{136.0 / 255, 204.0 / 255, 1, 46.0 / 255},
		}})
		pixels := make([]byte, 96*96*4)
		layer.ReadPixels(pixels)
		defer layer.Dispose()
		file, err := os.Create(filepath.Join(v.out, "metal-"+twoDigits(v.index)+"-native.png"))
		if err == nil {
			err = png.Encode(file, &image.RGBA{Pix: pixels, Stride: 96 * 4, Rect: image.Rect(0, 0, 96, 96)})
			closeErr := file.Close()
			if err == nil {
				err = closeErr
			}
		}
		v.err = err
		if err == nil {
			v.err = v.reflectionFrames(layer, v.index)
		}
	}
	v.index++
}

func (v *motionCapture) reflectionFrames(material *ebiten.Image, index int) error {
	// The same native ring texture is also handed to the untouched original
	// canvas projection functions. This isolates projection from shader errors.
	g := &Game{scale: 1, clock: 1, material: material, metalEffectShader: v.effect, reflectionShader: v.reflect}
	g.metalSprites = map[metalSpriteKey]metalSprite{}
	defer g.disposeMetal()
	g.metalMasks(284, 34, 17, nil)
	b := g.metalBuffers
	b.ring.Clear()
	g.drawMetalRingImage(b.ring, 284, 34, .72, 1)
	save := func(name string, img *ebiten.Image) error {
		w, h := img.Bounds().Dx(), img.Bounds().Dy()
		p := make([]byte, w*h*4)
		img.ReadPixels(p)
		nonzero := false
		for i := 3; i < len(p); i += 4 {
			if p[i] > 0 {
				nonzero = true
				break
			}
		}
		if !nonzero {
			return fmt.Errorf("empty native comparison frame: %s", name)
		}
		f, e := os.Create(filepath.Join(v.out, name))
		if e != nil {
			return e
		}
		e = png.Encode(f, &image.RGBA{Pix: p, Stride: w * 4, Rect: image.Rect(0, 0, w, h)})
		if ce := f.Close(); e == nil {
			e = ce
		}
		return e
	}
	if err := save("ring-"+twoDigits(index)+".png", b.ring); err != nil {
		return err
	}
	factor := metalPerimeter(284, 34, 17) / metalPerimeter(140, 40, 20)
	for j, half := range []float64{max(1, 7.8*factor), max(.6, 9.13952/3*factor)} {
		g.scale = 1 + float64(index)*.5
		sprite := g.metalSprite(half, 1, j == 1)
		if err := save("glow-"+twoDigits(index)+"-"+twoDigits(j)+"-native.png", sprite.image); err != nil {
			return err
		}
	}
	g.scale = 1
	for mode := range 2 {
		out := ebiten.NewImage(326, 592)
		g.quad(out, rect{0, 0, 326, 592}, v.reflect, [4]*ebiten.Image{b.ring}, map[string]any{"Size": []float32{326, 592}, "Scale": float32(1), "Radius": float32(25), "Mode": float32(mode), "Anchor": []float32{21, 447, 284, 34}, "SourceMargin": float32(40), "Strength": float32(.12)})
		err := save("reflect-"+twoDigits(index)+"-"+twoDigits(mode)+"-native.png", out)
		out.Dispose()
		if err != nil {
			return err
		}
	}
	return nil
}
