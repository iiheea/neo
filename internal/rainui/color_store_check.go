package rainui

// Isolate the graphics backend's color conversion from all page/animation
// formulas. This diagnostic does not open a controller or load account data.
import (
	"fmt"
	"image"
	"image/color"
	"os"
	"path/filepath"

	"github.com/hajimehoshi/ebiten/v2"
)

type colorStoreCheck struct {
	out    string
	shader *ebiten.Shader
	done   bool
	err    error
}

func CheckColorStore(out string) error {
	if err := os.MkdirAll(out, 0700); err != nil {
		return err
	}
	shader, err := ebiten.NewShader([]byte(`//kage:unit pixels
package main
var Mode float
func Fragment(position vec4,texCoord vec2,color vec4)vec4 {
 i:=floor(position.x)+512*floor(position.y)
 a:=(i+.31415927)/16384
 if Mode==0{return vec4(a)}
 return vec4(a*.27,a*.53,a*.91,a)
}`))
	if err != nil {
		return err
	}
	defer shader.Dispose()
	v := &colorStoreCheck{out: out, shader: shader}
	ebiten.SetWindowSize(512, 32)
	ebiten.SetWindowDecorated(false)
	hideAutomatedWindow()
	ebiten.SetRunnableOnUnfocused(true)
	ebiten.SetWindowMousePassthrough(true)
	if err := ebiten.RunGameWithOptions(v, &ebiten.RunGameOptions{ScreenTransparent: true, GraphicsLibrary: ebiten.GraphicsLibraryVulkan, InitUnfocused: true, SkipTaskbar: true}); err != nil {
		return err
	}
	return v.err
}
func (v *colorStoreCheck) Layout(w, h int) (int, int) { return 512, 32 }
func (v *colorStoreCheck) Update() error {
	if v.done || v.err != nil {
		return ebiten.Termination
	}
	return nil
}
func (v *colorStoreCheck) Draw(screen *ebiten.Image) {
	if v.done || v.err != nil {
		return
	}
	for _, blend := range []bool{false, true} {
		for mode := range 2 {
			for _, backing := range []struct {
				name  string
				value uint8
			}{{"0", 0}, {"0.237", 60}, {"1", 255}} {
				img := newRenderSurface(image.Rect(0, 0, 512, 32))
				img.Fill(color.RGBA{backing.value, backing.value, backing.value, backing.value})
				b := ebiten.BlendCopy
				if blend {
					b = ebiten.BlendSourceOver
				}
				img.DrawRectShader(512, 32, v.shader, &ebiten.DrawRectShaderOptions{Uniforms: map[string]any{"Mode": float32(mode)}, Blend: b})
				pixels := make([]byte, 512*32*4)
				img.ReadPixels(pixels)
				img.Dispose()
				if err := os.WriteFile(filepath.Join(v.out, fmt.Sprintf("unorm-%t-%d-%s.rgba", blend, mode, backing.name)), pixels, 0600); err != nil {
					v.err = err
					return
				}
			}
		}
	}
	v.done = true
}
