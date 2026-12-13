package rainui

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/text/v2"
	"github.com/hajimehoshi/ebiten/v2/vector"
	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
)

type rect struct{ x, y, w, h float64 }

func (r rect) inset(v float64) rect       { return rect{r.x + v, r.y + v, r.w - 2*v, r.h - 2*v} }
func (r rect) contains(x, y float64) bool { return x >= r.x && x < r.x+r.w && y >= r.y && y < r.y+r.h }
func (r rect) intersects(s rect) bool {
	return r.x < s.x+s.w && r.x+r.w > s.x && r.y < s.y+s.h && r.y+r.h > s.y
}

var fg = color.NRGBA{248, 250, 252, 255}
var text2 = color.NRGBA{191, 199, 212, 255}
var text3 = color.NRGBA{122, 133, 150, 255}
var accent = color.NRGBA{116, 190, 255, 255}
var green = color.NRGBA{61, 217, 158, 255}
var yellow = color.NRGBA{251, 191, 36, 255}
var red = color.NRGBA{248, 113, 113, 255}

func alpha(c color.NRGBA, a float64) color.NRGBA { c.A = uint8(clamp(a, 0, 1) * 255); return c }
func rgba(c color.NRGBA) []float32 {
	return []float32{float32(c.R) / 255, float32(c.G) / 255, float32(c.B) / 255, float32(c.A) / 255}
}

type fonts struct {
	variable         *text.GoTextFaceSource
	mono, monoBold   *text.GoTextFaceSource
	monoVariable     bool
	monoPath         string
	systemMono       *dwMonoFonts
	systemSans       *dwMonoFonts
	systemLight      *dwMonoFonts
	systemLatin      *dwMonoFonts
	systemMonoLatin  *dwMonoFonts
	latinFaces       map[fontKey]*dwMonoFace
	weighted         map[fontKey]text.Face
	tabularFaces     map[fontKey]text.Face
	cssShapers       map[cssShaperKey]*cssShaper
	cssWidths        map[cssWidthKey]float64
	cssRuns          map[cssGlyphRunKey][]cssGlyphPosition
	cssRunGlyphs     int
	latin, boldLatin *sfnt.Font
	raw              []font.Face
	files            []*os.File
	cjkFaces         map[cjkFontKey]text.Face
}
type cjkFontKey struct {
	size   int
	weight int
	mono   bool
}

func cjkKey(size, weight int, mono bool) cjkFontKey {
	w := 400
	if weight >= 550 {
		w = 700
	} else if weight <= 325 && !mono {
		w = 300
	}
	return cjkFontKey{size, w, mono}
}

type fontKey struct {
	size, weight int
	mono         bool
}

func fontSizeKey(size float64) int { return int(math.Round(size * 64)) }

func cascadiaFontPaths(root string) []string {
	paths := []string{filepath.Join(root, "CascadiaMono.ttf"), filepath.Join(os.Getenv("LOCALAPPDATA"), "Microsoft", "Windows", "Fonts", "CascadiaMono.ttf")}
	packages, _ := filepath.Glob(filepath.Join(os.Getenv("ProgramFiles"), "WindowsApps", "Microsoft.WindowsTerminal_*_x64__8wekyb3d8bbwe", "CascadiaMono.ttf"))
	sort.Sort(sort.Reverse(sort.StringSlice(packages)))
	return append(paths, packages...)
}

func loadFonts() (*fonts, error) {
	f := &fonts{weighted: map[fontKey]text.Face{}}
	root := filepath.Join(os.Getenv("WINDIR"), "Fonts")
	if data, e := os.ReadFile(filepath.Join(root, "SegUIVar.ttf")); e == nil {
		f.variable, _ = text.NewGoTextFaceSource(bytes.NewReader(data))
	}
	// Match the CSS Cascadia Mono -> Consolas chain. Windows Terminal
	// registers its font from the package directory, rather than Fonts.
	for _, p := range cascadiaFontPaths(root) {
		if data, e := os.ReadFile(p); e == nil {
			if source, e := text.NewGoTextFaceSource(bytes.NewReader(data)); e == nil {
				f.mono, f.monoBold, f.monoVariable, f.monoPath = source, source, true, p
				break
			}
		}
	}
	// The fallback is parsed only when the first available CSS family was
	// absent. Loading both before Cascadia discarded two complete font parses.
	if f.mono == nil {
		if data, e := os.ReadFile(filepath.Join(root, "consola.ttf")); e == nil {
			f.mono, _ = text.NewGoTextFaceSource(bytes.NewReader(data))
		}
		if data, e := os.ReadFile(filepath.Join(root, "consolab.ttf")); e == nil {
			f.monoBold, _ = text.NewGoTextFaceSource(bytes.NewReader(data))
		}
	}
	openFont := func(name string) (*sfnt.Font, error) {
		file, err := os.Open(filepath.Join(root, name))
		if err != nil {
			return nil, err
		}
		reader := &fontReader{source: file}
		face, err := sfnt.ParseReaderAt(reader)
		if err != nil {
			file.Close()
			return nil, err
		}
		f.files = append(f.files, file)
		return face, nil
	}
	var err error
	// The ordinary Chinese path is DirectWrite, as in the source browser.
	// Do not also parse three unused Chinese TTCs. Likewise, static Segoe is
	// needed only when the original variable family is unavailable.
	if f.variable == nil {
		if f.latin, err = openFont("segoeui.ttf"); err != nil {
			f.close()
			return nil, err
		}
		f.boldLatin = f.latin
		if face, err := openFont("seguisb.ttf"); err == nil {
			f.boldLatin = face
		}
	}
	f.systemSans, err = newDWFontFamily("Microsoft YaHei UI", false)
	if err != nil {
		f.close()
		return nil, err
	}
	f.systemLight, err = newDWFontFamilyWeights("Microsoft YaHei UI Light", false, []int32{300})
	if err != nil {
		f.close()
		return nil, err
	}
	if f.variable != nil {
		f.systemLatin, err = newDWFontFamilyWeights("Segoe UI Variable Text", false, []int32{300, 350, 400, 600, 700})
		if err != nil {
			f.close()
			return nil, err
		}
	}
	if f.monoVariable {
		f.systemMonoLatin, err = newDWFontFamilyWeights("Cascadia Mono", false, []int32{300, 350, 400, 600, 700})
		if err != nil {
			f.close()
			return nil, err
		}
	}
	// Chromium's monospace fallback for Chinese is NSimSun (TTC face 1),
	// independently measured in the full original document.
	if _, err := os.Stat(filepath.Join(root, "simsun.ttc")); err == nil {
		f.systemMono, err = newDWMonoFonts()
		if err != nil {
			f.close()
			return nil, err
		}
	}
	return f, nil
}
func (f *fonts) bold(size float64) text.Face {
	return f.weight(size, 600, false)
}
func (g *Game) strong(dst *ebiten.Image, s string, x, y, size float64, c color.NRGBA) {
	g.weightedLabel(dst, s, x, y, size, 600, c, false)
}
func (g *Game) weightedLabel(dst *ebiten.Image, s string, x, y, size float64, weight int, c color.NRGBA, mono bool) {
	c = g.themeColor(c)
	op := &text.DrawOptions{}
	op.GeoM.Translate(textPixel(x*g.scale), textPixel(y*g.scale))
	op.ColorScale.ScaleWithColor(c)
	face := g.fonts.weight(size*g.scale, weight, mono)
	g.drawTextShadow(dst, s, face, fontKey{fontSizeKey(size * g.scale), weight, mono}, op, c.A)
	g.drawSourceText(dst, s, face, fontKey{fontSizeKey(size * g.scale), weight, mono}, c, op)
}

// Reuse the overview heading's source baseline placement for mixed-size flex
// rows. Both the shadow and glyphs share the same final device-pixel baseline.
func (g *Game) weightedBaselineLabel(dst *ebiten.Image, s string, x, baseline, size float64, weight int, c color.NRGBA) {
	face := g.fonts.weight(size*g.scale, weight, false)
	ascent := float64(int(face.Metrics().HAscent*64)) / 64
	op := &text.DrawOptions{}
	op.GeoM.Translate(x*g.scale, textPixel(baseline*g.scale)-ascent)
	c = g.themeColor(c)
	op.ColorScale.ScaleWithColor(c)
	key := fontKey{fontSizeKey(size * g.scale), weight, false}
	g.drawTextShadow(dst, s, face, key, op, c.A)
	g.drawSourceText(dst, s, face, key, c, op)
}
func (f *fonts) face(size float64) text.Face {
	return f.weight(size, 400, false)
}
func (f *fonts) weight(size float64, weight int, mono bool) text.Face {
	key := fontKey{fontSizeKey(size), weight, mono}
	if v := f.weighted[key]; v != nil {
		return v
	}
	size = float64(key.size) / 64
	latinSource := f.latin
	if weight >= 550 {
		latinSource = f.boldLatin
	}
	if f.cjkFaces == nil {
		f.cjkFaces = map[cjkFontKey]text.Face{}
	}
	ckey := cjkKey(key.size, weight, mono && f.systemMono != nil)
	chinese := f.cjkFaces[ckey]
	if chinese == nil {
		var b font.Face
		if ckey.mono {
			b = f.systemMono.face(size, ckey.weight == 700)
		} else if ckey.weight == 300 {
			b = f.systemLight.face(size, false)
		} else {
			b = f.systemSans.face(size, ckey.weight == 700)
		}
		f.raw = append(f.raw, b)
		chinese = text.NewGoXFace(b)
		f.cjkFaces[ckey] = chinese
	}
	var latin text.Face
	if mono && f.mono != nil {
		source := f.mono
		if weight >= 550 && f.monoBold != nil {
			source = f.monoBold
		}
		face := &text.GoTextFace{Source: source, Size: size}
		if f.monoVariable {
			face.SetVariation(text.MustParseTag("wght"), float32(segoeTextWeight(weight)))
		}
		latin = face
	} else if f.variable != nil {
		latin = f.variableFace(size, float32(weight))
	} else {
		a, _ := opentype.NewFace(latinSource, &opentype.FaceOptions{Size: size, DPI: 72, Hinting: font.HintingVertical})
		f.raw = append(f.raw, a)
		latin = text.NewGoXFace(a)
	}
	v, _ := text.NewMultiFace(latin, chinese)
	f.weighted[key] = v
	return v
}
func (f *fonts) variableFace(size float64, weight float32) text.Face {
	v := &text.GoTextFace{Source: f.variable, Size: size}
	v.SetVariation(text.MustParseTag("wght"), float32(segoeTextWeight(int(weight))))
	// SegUIVar.ttf's named Text optical instance is opsz=10.5,
	// independent of display DPI. Chinese falls back to Microsoft YaHei UI.
	v.SetVariation(text.MustParseTag("opsz"), 10.5)
	return v
}
func (f *fonts) close() {
	for _, v := range f.raw {
		v.Close()
	}
	for _, file := range f.files {
		file.Close()
	}
	f.raw, f.files = nil, nil
	if f.systemLatin != nil {
		f.systemLatin.close()
		f.systemLatin = nil
		clear(f.latinFaces)
	}
	if f.systemLight != nil {
		f.systemLight.close()
		f.systemLight = nil
	}
	if f.systemMonoLatin != nil {
		f.systemMonoLatin.close()
		f.systemMonoLatin = nil
	}
	clear(f.cssRuns)
	f.cssRunGlyphs = 0
	if f.systemMono != nil {
		f.systemMono.close()
		f.systemMono = nil
	}
	if f.systemSans != nil {
		f.systemSans.close()
		f.systemSans = nil
	}
}

// Font faces share one DirectWrite factory and its five named Text instances.
// Shaping/advances stay with the existing original-variation shaper; these
// lightweight faces only rasterize the shaped glyph IDs at their final phase.
func (f *fonts) sourceLatinFace(key fontKey) *dwMonoFace {
	owner := f.systemLatin
	if key.mono {
		owner = f.systemMonoLatin
	}
	if owner == nil {
		return nil
	}
	key.weight = segoeTextWeight(key.weight)
	if face := f.latinFaces[key]; face != nil {
		return face
	}
	if f.latinFaces == nil {
		f.latinFaces = map[fontKey]*dwMonoFace{}
	}
	for i, weight := range owner.weights {
		if int(weight) == key.weight {
			face := &dwMonoFace{fonts: owner, size: float64(key.size) / 64, index: i}
			f.latinFaces[key] = face
			return face
		}
	}
	return nil
}

// .num uses tabular-nums in the source; ordinary text retains proportional
// digits. Share the fallback Chinese face instead of allocating it again.
func (f *fonts) tabular(size float64, weight int) text.Face {
	key := fontKey{fontSizeKey(size), weight, false}
	if f.tabularFaces == nil {
		f.tabularFaces = map[fontKey]text.Face{}
	}
	if face := f.tabularFaces[key]; face != nil {
		return face
	}
	face := f.weight(size, weight, false)
	if f.variable != nil {
		latin := f.variableFace(float64(key.size)/64, float32(weight)).(*text.GoTextFace)
		latin.SetFeature(text.MustParseTag("tnum"), 1)
		face, _ = text.NewMultiFace(latin, f.cjkFaces[cjkKey(key.size, weight, false)])
	}
	f.tabularFaces[key] = face
	return face
}
func (g *Game) label(dst *ebiten.Image, s string, x, y, size float64, c color.NRGBA) {
	if s == "" {
		return
	}
	c = g.themeColor(c)
	op := &text.DrawOptions{}
	op.GeoM.Translate(textPixel(x*g.scale), textPixel(y*g.scale))
	op.ColorScale.ScaleWithColor(c)
	op.LineSpacing = size * g.scale * 1.45
	face := g.fonts.weight(size*g.scale, 600, false)
	g.drawTextShadow(dst, s, face, fontKey{fontSizeKey(size * g.scale), 600, false}, op, c.A)
	g.drawSourceText(dst, s, face, fontKey{fontSizeKey(size * g.scale), 600, false}, c, op)
}

func (g *Game) themeColor(c color.NRGBA) color.NRGBA {
	if g.wallpaper != nil {
		if c.R == text2.R && c.G == text2.G && c.B == text2.B {
			return color.NRGBA{235, 240, 247, c.A}
		}
		if c.R == text3.R && c.G == text3.G && c.B == text3.B {
			return color.NRGBA{202, 213, 228, c.A}
		}
	}
	return c
}
func (g *Game) width(s string, size float64) float64 {
	return text.Advance(s, g.fonts.weight(size*g.scale, 600, false)) / g.scale
}
func (g *Game) weightedWidth(s string, size float64, weight int, mono bool) float64 {
	return text.Advance(s, g.fonts.weight(size*g.scale, weight, mono)) / g.scale
}
func (g *Game) wrapWeighted(s string, size, w float64, weight int, mono bool) []string {
	return wrapText(s, w, func(s string) float64 { return g.weightedWidth(s, size, weight, mono) })
}
func (g *Game) fit(s string, size, w float64) string {
	if g.width(s, size) <= w {
		return s
	}
	r := []rune(s)
	lo, hi := 0, len(r)
	for lo < hi {
		m := (lo + hi + 1) / 2
		if g.width(string(r[:m])+"…", size) <= w {
			lo = m
		} else {
			hi = m - 1
		}
	}
	return string(r[:lo]) + "…"
}
func (g *Game) wrap(s string, size, w float64) []string {
	return wrapText(s, w, func(s string) float64 { return g.width(s, size) })
}

func (g *Game) wrapStrong(s string, size, w float64) []string {
	return wrapText(s, w, func(s string) float64 {
		return text.Advance(s, g.fonts.bold(size*g.scale)) / g.scale
	})
}

// Measure with the same face that will be painted. A regular face can fit a
// line whose semibold counterpart would cross the edge of its card.
func wrapText(s string, w float64, advance func(string) float64) []string {
	lines := []string{}
	for _, paragraph := range strings.Split(s, "\n") {
		start := 0
		r := []rune(paragraph)
		for start < len(r) {
			end := start + 1
			for end <= len(r) && advance(string(r[start:end])) <= w {
				end++
			}
			end = max(start+1, end-1)
			// CSS word-break:normal / overflow-wrap:anywhere prefers a normal
			// word, hyphen or CJK boundary. Split a long unbroken token only
			// when there is no legal break on this line.
			if end < len(r) {
				for at := end; at > start; at-- {
					if normalLineBreak(r[at-1], r[at]) {
						end = at
						break
					}
				}
			}
			lines = append(lines, string(r[start:end]))
			start = end
		}
		if len(r) == 0 {
			lines = append(lines, "")
		}
	}
	return lines
}

func normalLineBreak(left, right rune) bool {
	if unicode.IsSpace(left) || left == '-' || left == '/' || left == '\u2010' {
		return true
	}
	cjk := func(r rune) bool {
		return unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r)
	}
	return cjk(left) || cjk(right)
}

func scrollThumb(view rect, content, offset float64) (rect, bool) {
	if view.h <= 0 || content <= view.h {
		return rect{}, false
	}
	height := min(view.h, max(24, view.h*view.h/content))
	y := view.y + clamp(offset/(content-view.h), 0, 1)*(view.h-height)
	return rect{view.x + view.w - 4, y, 3, height}, true
}

func (g *Game) scrollbar(dst *ebiten.Image, view rect, content, offset float64) {
	if thumb, visible := scrollThumb(view, content, offset); visible {
		g.panel(dst, thumb, 1.5, color.NRGBA{211, 224, 242, 76}, 0)
	}
}
func (g *Game) paragraph(dst *ebiten.Image, s string, r rect, size float64, c color.NRGBA) float64 {
	y := r.y
	for _, line := range g.wrap(s, size, r.w) {
		g.label(dst, line, r.x, y, size, c)
		y += size * 1.6
	}
	return y - r.y
}
func (g *Game) center(dst *ebiten.Image, s string, r rect, size float64, c color.NRGBA) {
	g.label(dst, s, r.x+(r.w-g.width(s, size))/2, r.y+(r.h-size*1.35)/2, size, c)
}
func (g *Game) centerWeight(dst *ebiten.Image, s string, r rect, size float64, weight int, c color.NRGBA) {
	w := text.Advance(s, g.fonts.weight(size*g.scale, weight, false)) / g.scale
	g.weightedLabel(dst, s, r.x+(r.w-w)/2, r.y+(r.h-size*1.35)/2, size, weight, c, false)
}
func (g *Game) line(dst *ebiten.Image, x, y, x2, y2, w float64, c color.NRGBA) {
	vector.StrokeLine(dst, float32(x*g.scale), float32(y*g.scale), float32(x2*g.scale), float32(y2*g.scale), float32(w*g.scale), c, true)
}
func (g *Game) circle(dst *ebiten.Image, x, y, r float64, c color.NRGBA) {
	vector.FillCircle(dst, float32(x*g.scale), float32(y*g.scale), float32(r*g.scale), c, true)
}

// Source toolbar SVG: viewBox 0 0 24 24, circle(11,11,7), M20 20l-3.5-3.5.
func (g *Game) searchIcon(dst *ebiten.Image, x, y, size float64, c color.NRGBA) {
	u := size / 24
	vector.StrokeCircle(dst, float32((x+11*u)*g.scale), float32((y+11*u)*g.scale), float32(7*u*g.scale), float32(2*u*g.scale), c, true)
	g.line(dst, x+20*u, y+20*u, x+16.5*u, y+16.5*u, 2*u, c)
}
func (g *Game) clip(dst *ebiten.Image, r rect) *ebiten.Image {
	return dst.SubImage(image.Rect(int(math.Floor(r.x*g.scale)), int(math.Floor(r.y*g.scale)), int(math.Ceil((r.x+r.w)*g.scale)), int(math.Ceil((r.y+r.h)*g.scale)))).(*ebiten.Image)
}

// Pixel-unit shaders can sample textures of different sizes. One quad supports
// wallpaper refraction, a shared metal material and per-label alpha masks.
func (g *Game) quad(dst *ebiten.Image, r rect, shader *ebiten.Shader, images [4]*ebiten.Image, u map[string]any) {
	g.quadBlend(dst, r, shader, images, u, ebiten.BlendSourceOver)
}

func (g *Game) quadBlend(dst *ebiten.Image, r rect, shader *ebiten.Shader, images [4]*ebiten.Image, u map[string]any, blend ebiten.Blend) {
	x, y, w, h := float32(r.x*g.scale), float32(r.y*g.scale), float32(r.w*g.scale), float32(r.h*g.scale)
	v := []ebiten.Vertex{{DstX: x, DstY: y, SrcX: 0, SrcY: 0, ColorR: 1, ColorG: 1, ColorB: 1, ColorA: 1}, {DstX: x + w, DstY: y, SrcX: w, SrcY: 0, ColorR: 1, ColorG: 1, ColorB: 1, ColorA: 1}, {DstX: x + w, DstY: y + h, SrcX: w, SrcY: h, ColorR: 1, ColorG: 1, ColorB: 1, ColorA: 1}, {DstX: x, DstY: y + h, SrcX: 0, SrcY: h, ColorR: 1, ColorG: 1, ColorB: 1, ColorA: 1}}
	dst.DrawTrianglesShader(v, []uint16{0, 1, 2, 0, 2, 3}, shader, &ebiten.DrawTrianglesShaderOptions{Images: images, Uniforms: u, Blend: blend})
}
func (g *Game) panel(dst *ebiten.Image, r rect, radius float64, tint color.NRGBA, rim float64) {
	g.subscriptionPanel(dst, r, radius, rgba(tint), []float32{1, 1, 1, float32(rim)})
}
func (g *Game) glass(dst *ebiten.Image, r rect, radius float64) {
	style := cardMaterial(g.wallpaper != nil, g.themeShade())
	// The complete production DOM keeps wallpaper detail sharp here. Its
	// declared backdrop filter does not affect the rendered wallpaper. Apply
	// the visible tint by default, plus only the user-requested local card blur.
	g.cardSurface(dst, r, radius, style.tint, []float32{0, 0, 0, 0})
	g.sourceCardShadow(dst, r, "subscription-parent-shadow")
}

type maskKey struct {
	s    string
	size int
}

func (g *Game) metalText(dst *ebiten.Image, s string, x, y, size, maxWidth, opacity, baseAlpha float64) {
	s = g.fit(s, size, maxWidth)
	key := maskKey{s, fontSizeKey(size * g.scale)}
	m := g.masks[key]
	if m == nil {
		w := int(math.Ceil(text.Advance(s, g.fonts.bold(size*g.scale))))
		h := int(math.Ceil(24 * g.scale))
		m = ebiten.NewImage(max(w, 1), max(h, 1))
		op := &text.DrawOptions{}
		g.drawSourceText(m, s, g.fonts.bold(size*g.scale), fontKey{fontSizeKey(size * g.scale), 600, false}, color.NRGBA{220, 226, 233, 255}, op)
		g.cacheBudgetDirty = true
		g.masks[key] = m
	}
	if g.maskUsed == nil {
		g.maskUsed = map[maskKey]uint64{}
	}
	g.cacheClock++
	g.maskUsed[key] = g.cacheClock
	w, h := float64(m.Bounds().Dx())/g.scale, float64(m.Bounds().Dy())/g.scale
	g.strong(dst, s, x, y, size, alpha(color.NRGBA{220, 226, 233, 255}, baseAlpha))
	x, y = textPixel(x*g.scale)/g.scale, textPixel(y*g.scale)/g.scale
	g.quad(dst, rect{x, y, w, h}, g.maskShader, [4]*ebiten.Image{g.material, m}, map[string]any{"Size": []float32{float32(w * g.scale), float32(h * g.scale)}, "TextMask": float32(1), "Radius": float32(0), "Opacity": float32(.54 * opacity * baseAlpha), "MaterialSpan": []float32{float32(min(1, w/140/2.8)), float32(min(1, h/40/2.8))}})
}
func (g *Game) metalPill(dst *ebiten.Image, s string, r rect) {
	g.badgeBase(dst, r)
	// MetalBadge: strength .58 * metalOpacity .52, shaderScale 1.6.
	// The source rounds its backing canvas to 42x24 at 1x before sampling.
	g.quad(dst, r, g.maskShader, [4]*ebiten.Image{g.material}, map[string]any{"Size": []float32{float32(r.w * g.scale), float32(r.h * g.scale)}, "TextMask": float32(0), "Radius": float32(r.h / 2 * g.scale), "Opacity": float32(.58 * .52), "MaterialSpan": []float32{float32(math.Round(r.w) / 140 / 1.6), float32(math.Round(r.h) / 40 / 1.6)}})
	// MetalBadge: 600 12.222*.94 px / 1.4, with the actual child centered.
	size := 12.222 * .94
	width := text.Advance(s, g.fonts.bold(size*g.scale)) / g.scale
	g.strong(dst, s, r.x+(r.w-width)/2, r.y+(r.h-size*1.4)/2, size, color.NRGBA{224, 229, 236, 255})
}
func (g *Game) badgeBase(dst *ebiten.Image, r rect) {
	img := g.asset("subscription-badge-base")
	if img == nil {
		return
	}
	op := &ebiten.DrawImageOptions{Filter: ebiten.FilterLinear}
	op.GeoM.Scale(r.w*g.scale/float64(img.Bounds().Dx()), r.h*g.scale/float64(img.Bounds().Dy()))
	op.GeoM.Translate(r.x*g.scale, r.y*g.scale)
	dst.DrawImage(img, op)
}
func (g *Game) icon(dst *ebiten.Image, name string, x, y, size float64, c color.NRGBA) {
	if img := g.asset(name); img != nil {
		op := &ebiten.DrawImageOptions{Filter: ebiten.FilterLinear}
		op.GeoM.Scale(size*g.scale/float64(img.Bounds().Dx()), size*g.scale/float64(img.Bounds().Dy()))
		op.GeoM.Translate(x*g.scale, y*g.scale)
		op.ColorScale.ScaleWithColor(g.themeColor(c))
		dst.DrawImage(img, op)
		return
	}
	// Small native line icons share the production icon vocabulary.
	l := func(a, b, d, e float64) { g.line(dst, x+a*size, y+b*size, x+d*size, y+e*size, 1.45, c) }
	switch name {
	case "rail":
		l(.15, .2, .85, .2)
		l(.85, .2, .85, .8)
		l(.85, .8, .15, .8)
		l(.15, .8, .15, .2)
		l(.4, .2, .4, .8)
	case "wallpaper":
		l(.1, .15, .9, .15)
		l(.9, .15, .9, .85)
		l(.9, .85, .1, .85)
		l(.1, .85, .1, .15)
		l(.2, .75, .5, .45)
		l(.5, .45, .9, .75)
		g.circle(dst, x+size*.3, y+size*.35, size*.07, c)
	case "upload":
		l(.5, .85, .5, .15)
		l(.5, .15, .23, .43)
		l(.5, .15, .77, .43)
	case "download":
		l(.5, .15, .5, .85)
		l(.5, .85, .23, .57)
		l(.5, .85, .77, .57)
	case "globe":
		vector.StrokeCircle(dst, float32((x+size*.5)*g.scale), float32((y+size*.5)*g.scale), float32(size*.39*g.scale), float32(1.2*g.scale), c, true)
		l(.15, .5, .85, .5)
		l(.5, .12, .32, .5)
		l(.32, .5, .5, .88)
		l(.5, .12, .68, .5)
		l(.68, .5, .5, .88)
	case "overview":
		for _, p := range [][2]float64{{.1, .1}, {.58, .1}, {.1, .58}, {.58, .58}} {
			g.panel(dst, rect{x + p[0]*size, y + p[1]*size, size * .29, size * .29}, size*.08, alpha(c, .05), .35)
		}
	case "nodes":
		for _, p := range [][2]float64{{.5, .15}, {.18, .8}, {.82, .8}} {
			g.circle(dst, x+p[0]*size, y+p[1]*size, size*.12, c)
		}
		l(.5, .25, .22, .7)
		l(.5, .25, .78, .7)
		l(.3, .8, .7, .8)
	case "subscription":
		l(.12, .3, .88, .3)
		l(.12, .3, .12, .83)
		l(.12, .83, .88, .83)
		l(.88, .83, .88, .3)
		l(.12, .3, .12, .17)
		l(.12, .17, .45, .17)
		l(.45, .17, .57, .3)
	case "logs":
		for _, v := range []float64{.2, .48, .76} {
			l(.15, v, .85, v)
		}
	case "settings":
		g.circle(dst, x+size*.5, y+size*.5, size*.25, alpha(c, .12))
		for i := range 8 {
			a := float64(i) / 8 * math.Pi * 2
			l(.5+math.Cos(a)*.28, .5+math.Sin(a)*.28, .5+math.Cos(a)*.43, .5+math.Sin(a)*.43)
		}
		g.circle(dst, x+size*.5, y+size*.5, size*.09, c)
	case "plus":
		l(.5, .15, .5, .85)
		l(.15, .5, .85, .5)
	case "close":
		l(.2, .2, .8, .8)
		l(.8, .2, .2, .8)
	case "min":
		l(.18, .5, .82, .5)
	case "max":
		l(.2, .2, .8, .2)
		l(.8, .2, .8, .8)
		l(.8, .8, .2, .8)
		l(.2, .8, .2, .2)
	case "chevron":
		l(.25, .4, .5, .65)
		l(.5, .65, .75, .4)
	case "check":
		l(.18, .52, .4, .74)
		l(.4, .74, .84, .24)
	case "edit":
		l(.2, .8, .3, .5)
		l(.3, .5, .7, .1)
		l(.7, .1, .9, .3)
		l(.9, .3, .5, .7)
		l(.5, .7, .2, .8)
		l(.3, .5, .5, .7)
	case "delete":
		l(.16, .25, .84, .25)
		l(.35, .1, .65, .1)
		l(.25, .25, .3, .9)
		l(.3, .9, .7, .9)
		l(.7, .9, .75, .25)
		l(.43, .42, .43, .73)
		l(.57, .42, .57, .73)
	case "update":
		for i := range 22 {
			a := float64(i)/24*math.Pi*2 - .3
			b := float64(i+1)/24*math.Pi*2 - .3
			l(.5+.34*math.Cos(a), .5+.34*math.Sin(a), .5+.34*math.Cos(b), .5+.34*math.Sin(b))
		}
		l(.84, .14, .84, .42)
		l(.84, .42, .58, .35)
	case "arrow":
		l(.15, .5, .85, .5)
		l(.55, .2, .85, .5)
		l(.85, .5, .55, .8)
	case "collapse":
		l(.65, .2, .35, .5)
		l(.35, .5, .65, .8)
	default:
		g.center(dst, fmt.Sprint(name), rect{x, y, size, size}, 12, c)
	}
}

func (g *Game) exitFlag(dst *ebiten.Image, country string, r rect) {
	img := g.asset("flag-" + strings.ToLower(country))
	if img == nil {
		img = g.asset("flag-other")
	}
	if img == nil {
		g.icon(dst, "globe", r.x+5, r.y, r.h, text2)
		return
	}
	g.quad(dst, r, g.panelShader, [4]*ebiten.Image{img}, map[string]any{
		"Size": []float32{float32(r.w * g.scale), float32(r.h * g.scale)}, "Origin": []float32{0, 0},
		"Radius": float32(4 * g.scale), "Wallpaper": float32(1),
		"BackdropScale": []float32{float32(img.Bounds().Dx()) / float32(r.w*g.scale), float32(img.Bounds().Dy()) / float32(r.h*g.scale)},
	})
}
