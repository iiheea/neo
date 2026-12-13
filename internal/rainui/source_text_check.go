package rainui

// Diagnostic only: compare the product text path with independent original
// Canvas/DOM pixels. Batch tiles avoid thousands of synchronous GPU readbacks.
import (
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/text/v2"
)

type sourceTextCase struct {
	Family        string
	Size          float64
	Weight        int
	Rune          rune
	Text          string
	Tabular       bool
	Chrome        bool
	DPR           float64
	Tile          int
	RGB           [3]uint8
	Opacity, X, Y float64
	Tracking      float64
	DOMWidth      float64
	Bounds        [4]int
	Alpha         []uint8
	RGBA          []uint8
}
type sourceTextReference struct {
	Cases      int
	Gamma      float64
	Contrast   float32
	FontHashes map[string]string
	Glyphs     []sourceTextCase
}

func readSourceFontFile(name string) ([]byte, error) {
	root := filepath.Join(os.Getenv("WINDIR"), "Fonts")
	if name == "CascadiaMono.ttf" {
		for _, p := range cascadiaFontPaths(root) {
			if data, err := os.ReadFile(p); err == nil {
				return data, nil
			}
		}
	}
	return os.ReadFile(filepath.Join(root, name))
}

func readSourceTextReference(path string) (sourceTextReference, error) {
	var ref sourceTextReference
	f, err := os.Open(path)
	if err != nil {
		return ref, err
	}
	defer f.Close()
	r, err := gzip.NewReader(f)
	if err != nil {
		return ref, err
	}
	defer r.Close()
	err = json.NewDecoder(io.LimitReader(r, 48<<20)).Decode(&ref)
	expected := ref.Cases
	if expected == 0 {
		expected = 7680
	}
	if err == nil && (len(ref.Glyphs) != expected || expected < 1 || expected > 65536) {
		err = fmt.Errorf("incomplete independent color/phase glyph source")
	}
	return ref, err
}

type sourceTextCheck struct {
	window  any
	g       *Game
	ref     sourceTextReference
	index   int
	tile    int
	columns int
	image   *ebiten.Image
	pixels  []byte
	out     string
	err     error
}

func CheckSourceText(source, out string) error {
	ref, err := readSourceTextReference(source)
	if err != nil {
		return err
	}
	for name, want := range ref.FontHashes {
		if filepath.Base(name) != name {
			return fmt.Errorf("invalid independent font name %q", name)
		}
		data, e := readSourceFontFile(name)
		if e != nil || fmt.Sprintf("%x", sha256.Sum256(data)) != want {
			return fmt.Errorf("independent reference font changed: %s (%v)", name, e)
		}
	}
	f, err := loadFonts()
	if err != nil {
		return err
	}
	defer f.close()
	for _, owner := range []*dwMonoFonts{f.systemSans, f.systemMono, f.systemLatin, f.systemLight, f.systemMonoLatin} {
		if owner == nil {
			continue
		}
		owner.contrast = ref.Contrast
		owner.setCoverageGamma(ref.Gamma)
	}
	tile := 64
	for _, c := range ref.Glyphs {
		tile = max(tile, c.Tile)
	}
	if tile > 384 {
		return fmt.Errorf("oversized independent text tile %d", tile)
	}
	columns := 8
	if tile > 128 {
		columns = 4
	}
	v := &sourceTextCheck{g: &Game{fonts: f, scale: 1}, ref: ref, out: out, tile: tile, columns: columns, pixels: make([]byte, tile*columns*tile*columns*4)}
	defer v.g.releaseSourceGlyphs()
	v.image = newRenderSurface(image.Rect(0, 0, tile*columns, tile*columns))
	defer v.image.Dispose()
	ebiten.SetWindowSize(512, 512)
	ebiten.SetWindowDecorated(false)
	hideAutomatedWindow()
	ebiten.SetRunnableOnUnfocused(true)
	ebiten.SetWindowMousePassthrough(true)
	if err = ebiten.RunGameWithOptions(v, &ebiten.RunGameOptions{ScreenTransparent: true, GraphicsLibrary: ebiten.GraphicsLibraryVulkan, InitUnfocused: true, SkipTaskbar: true}); err != nil {
		return err
	}
	if v.err != nil {
		return v.err
	}
	if err = os.MkdirAll(out, 0700); err != nil {
		return err
	}
	report, err := json.MarshalIndent(map[string]any{
		"vulkan": ebiten.ReadVulkanDebugInfo(),
		"source": source, "cases": len(ref.Glyphs), "exact_rgba": true,
		"passed": true, "changed_rgba_channels": 0, "cache_entries": len(v.g.sourceGlyphs), "images": v.g.imageInventory(),
		"window": v.window,
		"scope":  "Independent source glyph pixels through production text drawing; no full-page, shadow or desktop presentation claim",
	}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(out, "source-text-report.json"), report, 0600)
}
func (v *sourceTextCheck) Layout(w, h int) (int, int) { return 512, 512 }
func (v *sourceTextCheck) Update() error {
	if v.index == len(v.ref.Glyphs) || v.err != nil {
		return ebiten.Termination
	}
	return nil
}
func (v *sourceTextCheck) Draw(screen *ebiten.Image) {
	if v.window == nil {
		v.window = automatedWindowEvidence()
	}
	if v.index == len(v.ref.Glyphs) || v.err != nil {
		return
	}
	end := min(len(v.ref.Glyphs), v.index+v.columns*v.columns)
	v.image.Clear()
	g := v.g
	g.cacheFrameStart = g.cacheClock + 1
	for i := v.index; i < end; i++ {
		c := v.ref.Glyphs[i]
		slot := i - v.index
		tx, ty := (slot%v.columns)*v.tile, (slot/v.columns)*v.tile
		g.scale = c.DPR
		if g.scale == 0 {
			g.scale = 1
		}
		if c.Chrome {
			if c.Opacity != 1 {
				v.err = fmt.Errorf("header glyph capture must have opaque source text")
				return
			}
			g.paintChromeTextOffset(v.image, c.Text, c.X/g.scale, c.Y/g.scale, c.Size/g.scale, c.Weight, c.Tracking/g.scale, color.NRGBA{c.RGB[0], c.RGB[1], c.RGB[2], 255}, image.Pt(tx, ty))
			continue
		}
		font := fontKey{fontSizeKey(c.Size), c.Weight, c.Family == "NSimSun" || c.Family == "var(--font-mono)" || strings.Contains(c.Family, "Cascadia Mono")}
		face := g.fonts.weight(c.Size, c.Weight, font.mono)
		if c.Tabular {
			face = g.fonts.tabular(c.Size, c.Weight)
		}
		ascent := float64(int(face.Metrics().HAscent*64)) / 64
		op := &text.DrawOptions{}
		op.GeoM.Translate(float64(tx)+c.X, float64(ty)+c.Y-ascent)
		// Match source CSS opacity exactly rather than rounding it to NRGBA8.
		op.ColorScale.Scale(float32(c.RGB[0])/255*float32(c.Opacity), float32(c.RGB[1])/255*float32(c.Opacity), float32(c.RGB[2])/255*float32(c.Opacity), float32(c.Opacity))
		s := c.Text
		if s == "" {
			s = string(c.Rune)
		}
		g.drawSourceTextTracking(v.image, s, face, font, color.NRGBA{c.RGB[0], c.RGB[1], c.RGB[2], 255}, op, c.Tracking)
	}
	v.image.ReadPixels(v.pixels)
	for i := v.index; i < end; i++ {
		c := v.ref.Glyphs[i]
		slot := i - v.index
		tx, ty := (slot%v.columns)*v.tile, (slot/v.columns)*v.tile
		if len(c.RGBA) != 4*len(c.Alpha) {
			v.err = fmt.Errorf("incomplete independent source RGBA%d", i)
			return
		}
		for y := 0; y < v.tile; y++ {
			for x := 0; x < v.tile; x++ {
				for channel := 0; channel < 4; channel++ {
					want := uint8(0)
					if x >= c.Bounds[0] && x < c.Bounds[2] && y >= c.Bounds[1] && y < c.Bounds[3] {
						want = c.RGBA[((y-c.Bounds[1])*(c.Bounds[2]-c.Bounds[0])+x-c.Bounds[0])*4+channel]
					}
					got := v.pixels[((ty+y)*v.tile*v.columns+tx+x)*4+channel]
					if got != want {
						// Keep one bounded diagnostic pair, only when strict pixel
						// acceptance fails.
						v.saveMismatchTile(i, c, tx, ty)
						value := c.Text
						if value == "" {
							value = string(c.Rune)
						}
						v.err = fmt.Errorf("source text case%d %q %gpx/%s RGB%v opacity%g origin%g,%g at%d,%d channel%d: %d vs%d", i, value, c.Size, c.Family, c.RGB, c.Opacity, c.X, c.Y, x, y, channel, got, want)
						return
					}
				}
			}
		}
	}
	v.index = end
	g.frames++
	g.trimImageCaches()
}

func (v *sourceTextCheck) saveMismatchTile(index int, c sourceTextCase, tx, ty int) {
	if err := os.MkdirAll(v.out, 0700); err != nil {
		return
	}
	native := image.NewRGBA(image.Rect(0, 0, v.tile, v.tile))
	expected := image.NewRGBA(native.Bounds())
	for y := 0; y < v.tile; y++ {
		at := ((ty+y)*v.tile*v.columns + tx) * 4
		copy(native.Pix[y*native.Stride:], v.pixels[at:at+v.tile*4])
	}
	for y := c.Bounds[1]; y < c.Bounds[3]; y++ {
		at := (y - c.Bounds[1]) * (c.Bounds[2] - c.Bounds[0]) * 4
		copy(expected.Pix[y*expected.Stride+c.Bounds[0]*4:], c.RGBA[at:at+(c.Bounds[2]-c.Bounds[0])*4])
	}
	for name, img := range map[string]*image.RGBA{"native": native, "source": expected} {
		f, err := os.Create(filepath.Join(v.out, fmt.Sprintf("case-%d-%s.png", index, name)))
		if err == nil {
			_ = png.Encode(f, img)
			_ = f.Close()
		}
	}
}
