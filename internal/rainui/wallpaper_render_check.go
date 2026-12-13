package rainui

// Compare the actual wallpaper upload/cover/scrim path against the complete
// original DOM. This diagnostic owns isolated images and never loads accounts.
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

type wallpaperCase struct {
	Name          string
	Width, Height int
	DPR           float64
}

type wallpaperRenderCheck struct {
	g     *Game
	cases []wallpaperCase
	out   string
	index int
	err   error
}

func CheckWallpaperSource(source, appearanceDir, out string) error {
	data, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	var ref struct{ Cases []wallpaperCase }
	if err = json.Unmarshal(data, &ref); err != nil {
		return err
	}
	if len(ref.Cases) == 0 {
		return fmt.Errorf("no wallpaper reference cases")
	}
	seen := map[string]bool{}
	for _, c := range ref.Cases {
		if c.Name == "" || strings.ContainsAny(c.Name, "/\\") || seen[c.Name] || c.Width < 1 || c.Height < 1 || c.Width > 4096 || c.Height > 2160 || c.DPR < 1 || c.DPR > 2 || math.IsNaN(c.DPR) {
			return fmt.Errorf("invalid wallpaper reference case %q", c.Name)
		}
		seen[c.Name] = true
	}
	a, err := loadAppearance(appearanceDir)
	if err != nil {
		return err
	}
	src, err := decodeWallpaper(filepath.Join(appearanceDir, "wallpapers", a.Wallpaper))
	if err != nil {
		return err
	}
	code, err := resources.ReadFile("shaders/source-glass.kage")
	if err != nil {
		return err
	}
	shader, err := ebiten.NewShader(code)
	if err != nil {
		return err
	}
	defer shader.Dispose()
	wallpaper := ebiten.NewImageFromImage(consumeDecodedImage(src))
	defer wallpaper.Dispose()
	if err = os.MkdirAll(out, 0700); err != nil {
		return err
	}
	v := &wallpaperRenderCheck{g: &Game{appearance: a, wallpaper: wallpaper, sourceGlassShader: shader}, cases: ref.Cases, out: out}
	ebiten.SetWindowSize(1280, 800)
	ebiten.SetWindowDecorated(false)
	hideAutomatedWindow()
	ebiten.SetRunnableOnUnfocused(true)
	ebiten.SetWindowMousePassthrough(true)
	if err = ebiten.RunGameWithOptions(v, &ebiten.RunGameOptions{ScreenTransparent: true, GraphicsLibrary: ebiten.GraphicsLibraryVulkan, InitUnfocused: true, SkipTaskbar: true}); err != nil {
		return err
	}
	return v.err
}

func (v *wallpaperRenderCheck) Layout(w, h int) (int, int) { return w, h }
func (v *wallpaperRenderCheck) Update() error {
	if v.index >= len(v.cases) || v.err != nil {
		return ebiten.Termination
	}
	return nil
}
func (v *wallpaperRenderCheck) Draw(screen *ebiten.Image) {
	if v.index >= len(v.cases) || v.err != nil {
		return
	}
	c := v.cases[v.index]
	g := v.g
	g.w, g.h, g.scale = float64(c.Width), float64(c.Height), c.DPR
	w, h := int(math.Floor(g.w*c.DPR+.5)), int(math.Floor(g.h*c.DPR+.5))
	g.backdrop = newRenderSurface(image.Rect(0, 0, w, h))
	defer g.backdrop.Dispose()
	g.drawBackdrop()
	pixels := make([]byte, w*h*4)
	g.backdrop.ReadPixels(pixels)
	if v.err = os.WriteFile(filepath.Join(v.out, c.Name+".rgba"), pixels, 0600); v.err != nil {
		return
	}
	f, err := os.Create(filepath.Join(v.out, c.Name+".png"))
	if err == nil {
		err = png.Encode(f, &image.RGBA{Pix: pixels, Stride: w * 4, Rect: image.Rect(0, 0, w, h)})
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
	}
	v.err = err
	v.index++
}
