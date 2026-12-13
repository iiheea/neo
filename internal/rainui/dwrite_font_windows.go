package rainui

// Original Windows named Text instances and Chinese fallbacks. The source
// uses hinted system glyphs and LCD-to-grayscale coverage, not bare outlines.
// Coverage conversion follows Skia's foreground-luma mask gamma path (BSD).
// See licenses/Skia-BSD-3-Clause.txt. GPU glyph images use the existing cache.
import (
	"encoding/binary"
	"fmt"
	"image"
	"math"
	"runtime"
	"syscall"
	"unsafe"

	"github.com/ebitengine/purego"
	"golang.org/x/image/font"
	"golang.org/x/image/math/fixed"
	"golang.org/x/sys/windows"
)

type dwObject struct{ vtable *[50]uintptr }

func dwMethod[T any](object *dwObject, index int) T {
	var call T
	purego.RegisterFunc(&call, object.vtable[index])
	return call
}
func dwRelease(object *dwObject) {
	if object != nil {
		syscall.SyscallN(object.vtable[2], uintptr(unsafe.Pointer(object)))
	}
}
func dwError(hr uintptr) error {
	if int32(hr) < 0 {
		return fmt.Errorf("DirectWrite HRESULT %#x", uint32(hr))
	}
	return nil
}

type dwLogFont struct {
	height, width, escapement, orientation, weight                      int32
	italic, underline, strike, charset, precision, clip, quality, pitch byte
	name                                                                [32]uint16
}
type dwFontMetrics struct {
	em, ascent, descent uint16
	gap                 int16
	cap, x              uint16
	underline           int16
	underlineThickness  uint16
	strike              int16
	strikeThickness     uint16
}
type dwGlyphMetrics struct {
	left           int32
	advance        uint32
	right, top     int32
	height         uint32
	bottom, origin int32
}
type dwGlyphRun struct {
	face           *dwObject
	size           float32
	count          uint32
	indices        *uint16
	advances       *float32
	offsets        unsafe.Pointer
	sideways, bidi uint32
}
type dwRect struct{ left, top, right, bottom int32 }

type dwMonoFonts struct {
	classicStrikes bool
	coverage       [256]uint8
	colorCoverage  [8][256]uint8
	contrast       float32
	factory        *dwObject
	weights        []int32
	faces          []*dwObject
	metrics        []dwFontMetrics
	gasp           [][]dwGaspRange
	bitmapSizes    [][]uint16
	indices        []func(*dwObject, *uint32, uint32, *uint16) uintptr
	design         []func(*dwObject, *uint16, uint32, *dwGlyphMetrics, int32) uintptr
	hinted         []func(*dwObject, float32, float32, uintptr, int32, *uint16, uint32, *dwGlyphMetrics, int32) uintptr
	analysis       func(*dwObject, *dwGlyphRun, uintptr, uint32, uint32, uint32, uint32, float32, float32, **dwObject) uintptr
}

type dwGaspRange struct{ max, flags uint16 }

// Match the source's EBLC strike selection instead of treating every small
// size as an embedded bitmap. For example NSimSun has 12..17px strikes but
// its 11px outline needs natural measurement and horizontal subpixel masks.
func dwBitmapSizes(face *dwObject) []uint16 {
	var ptr, context unsafe.Pointer
	var size, exists uint32
	get := dwMethod[func(*dwObject, uint32, *unsafe.Pointer, *uint32, *unsafe.Pointer, *uint32) uintptr](face, 12)
	if dwError(get(face, 0x434c4245, &ptr, &size, &context, &exists)) != nil || exists == 0 {
		return nil
	}
	defer dwMethod[func(*dwObject, unsafe.Pointer)](face, 13)(face, context)
	if size < 8 || size > 4<<20 || ptr == nil {
		return nil
	}
	b := unsafe.Slice((*byte)(ptr), int(size))
	n := int(binary.BigEndian.Uint32(b[4:8]))
	if binary.BigEndian.Uint32(b[:4]) != 0x20000 || n > 1024 || n > (len(b)-8)/48 {
		return nil
	}
	sizes := make([]uint16, 0, n)
	for i := range n {
		at := 8 + i*48
		start, end := binary.BigEndian.Uint16(b[at+40:]), binary.BigEndian.Uint16(b[at+42:])
		if b[at+44] == b[at+45] && uint32(end) >= uint32(start)+3 {
			sizes = append(sizes, uint16(b[at+44]))
		}
	}
	return sizes
}

func (f *dwMonoFace) usesBitmapMetrics() bool {
	if !f.fonts.classicStrikes {
		return false
	}
	size := uint16(math.Trunc(math.Round(f.size*64) / 64))
	lo, hi := size, size
	prev := uint16(0)
	for _, r := range f.fonts.gasp[f.index] {
		if size <= r.max {
			if r.flags == 1 {
				lo, hi = prev, r.max
			}
			break
		}
		prev = r.max + 1
	}
	for _, ppem := range f.fonts.bitmapSizes[f.index] {
		if ppem >= lo && ppem <= hi {
			return true
		}
	}
	return false
}

func dwGasp(face *dwObject) []dwGaspRange {
	var ptr, context unsafe.Pointer
	var size, exists uint32
	get := dwMethod[func(*dwObject, uint32, *unsafe.Pointer, *uint32, *unsafe.Pointer, *uint32) uintptr](face, 12)
	if dwError(get(face, 0x70736167, &ptr, &size, &context, &exists)) != nil || exists == 0 {
		return nil
	}
	defer dwMethod[func(*dwObject, unsafe.Pointer)](face, 13)(face, context)
	if size < 4 || size > 65536 || ptr == nil {
		return nil
	}
	b := unsafe.Slice((*byte)(ptr), int(size))
	if binary.BigEndian.Uint16(b[:2]) < 1 {
		return nil
	}
	n := int(binary.BigEndian.Uint16(b[2:4]))
	if n > 1024 || n > (len(b)-4)/4 {
		return nil
	}
	ranges := make([]dwGaspRange, n)
	for i := range ranges {
		at := 4 + i*4
		ranges[i] = dwGaspRange{binary.BigEndian.Uint16(b[at : at+2]), binary.BigEndian.Uint16(b[at+2 : at+4])}
		if i > 0 && ranges[i].max <= ranges[i-1].max {
			return nil
		}
	}
	return ranges
}

func newDWMonoFonts() (*dwMonoFonts, error) {
	return newDWFontFamily("NSimSun", true)
}

func newDWFontFamily(family string, classicStrikes bool) (*dwMonoFonts, error) {
	return newDWFontFamilyWeights(family, classicStrikes, []int32{400, 700})
}

func newDWFontFamilyWeights(family string, classicStrikes bool, weights []int32) (*dwMonoFonts, error) {
	if len(weights) == 0 || len(weights) > 5 {
		return nil, fmt.Errorf("invalid original font weight count: %d", len(weights))
	}
	f := &dwMonoFonts{classicStrikes: classicStrikes, contrast: .5, weights: append([]int32(nil), weights...),
		faces: make([]*dwObject, len(weights)), metrics: make([]dwFontMetrics, len(weights)), gasp: make([][]dwGaspRange, len(weights)),
		bitmapSizes: make([][]uint16, len(weights)),
		indices:     make([]func(*dwObject, *uint32, uint32, *uint16) uintptr, len(weights)),
		design:      make([]func(*dwObject, *uint16, uint32, *dwGlyphMetrics, int32) uintptr, len(weights)),
		hinted:      make([]func(*dwObject, float32, float32, uintptr, int32, *uint16, uint32, *dwGlyphMetrics, int32) uintptr, len(weights))}
	gamma := 2.2
	iid := windows.GUID{Data1: 0x0439fc60, Data2: 0xca44, Data3: 0x4994, Data4: [8]byte{0x8d, 0xee, 0x3a, 0x9a, 0xf7, 0xb7, 0x32, 0xec}}
	hr, _, _ := windows.NewLazySystemDLL("dwrite.dll").NewProc("DWriteCreateFactory").Call(0, uintptr(unsafe.Pointer(&iid)), uintptr(unsafe.Pointer(&f.factory)))
	if err := dwError(hr); err != nil {
		return nil, err
	}
	var params *dwObject
	if dwError(dwMethod[func(*dwObject, **dwObject) uintptr](f.factory, 10)(f.factory, &params)) == nil {
		gamma = float64(dwMethod[func(*dwObject) float32](params, 3)(params))
		f.contrast = min(1, max(0, dwMethod[func(*dwObject) float32](params, 4)(params)))
		dwRelease(params)
	}
	gamma = math.Trunc(gamma*64) / 64
	if gamma <= 0 || gamma >= 4 {
		gamma = 2.1875
	}
	f.setCoverageGamma(gamma)
	ok := false
	defer func() {
		if !ok {
			f.close()
		}
	}()
	var interop *dwObject
	if err := dwError(dwMethod[func(*dwObject, **dwObject) uintptr](f.factory, 17)(f.factory, &interop)); err != nil {
		return nil, err
	}
	defer dwRelease(interop)
	var collection, namedFamily *dwObject
	if family == "Segoe UI Variable Text" || family == "Cascadia Mono" {
		if err := dwError(dwMethod[func(*dwObject, **dwObject, int32) uintptr](f.factory, 3)(f.factory, &collection, 0)); err != nil {
			return nil, err
		}
		defer dwRelease(collection)
		var index, exists uint32
		name := syscall.StringToUTF16(family)
		if err := dwError(dwMethod[func(*dwObject, *uint16, *uint32, *uint32) uintptr](collection, 5)(collection, &name[0], &index, &exists)); err != nil {
			return nil, err
		}
		if exists == 0 {
			return nil, fmt.Errorf("original named system font family missing: %s", family)
		}
		if err := dwError(dwMethod[func(*dwObject, uint32, **dwObject) uintptr](collection, 4)(collection, index, &namedFamily)); err != nil {
			return nil, err
		}
		defer dwRelease(namedFamily)
	}
	for index, weight := range weights {
		lf := dwLogFont{weight: weight, charset: 1}
		copy(lf.name[:], syscall.StringToUTF16(family))
		var object *dwObject
		if namedFamily != nil {
			if err := dwError(dwMethod[func(*dwObject, uint32, uint32, uint32, **dwObject) uintptr](namedFamily, 7)(namedFamily, uint32(weight), 5, 0, &object)); err != nil {
				return nil, err
			}
		} else {
			if err := dwError(dwMethod[func(*dwObject, *dwLogFont, **dwObject) uintptr](interop, 3)(interop, &lf, &object)); err != nil {
				return nil, err
			}
		}
		hr := dwMethod[func(*dwObject, **dwObject) uintptr](object, 13)(object, &f.faces[index])
		dwRelease(object)
		if err := dwError(hr); err != nil {
			return nil, err
		}
		dwMethod[func(*dwObject, *dwFontMetrics)](f.faces[index], 8)(f.faces[index], &f.metrics[index])
		f.gasp[index] = dwGasp(f.faces[index])
		if classicStrikes {
			f.bitmapSizes[index] = dwBitmapSizes(f.faces[index])
		}
		f.indices[index] = dwMethod[func(*dwObject, *uint32, uint32, *uint16) uintptr](f.faces[index], 11)
		f.design[index] = dwMethod[func(*dwObject, *uint16, uint32, *dwGlyphMetrics, int32) uintptr](f.faces[index], 10)
		f.hinted[index] = dwMethod[func(*dwObject, float32, float32, uintptr, int32, *uint16, uint32, *dwGlyphMetrics, int32) uintptr](f.faces[index], 17)
	}
	f.analysis = dwMethod[func(*dwObject, *dwGlyphRun, uintptr, uint32, uint32, uint32, uint32, float32, float32, **dwObject) uintptr](f.factory, 30)
	ok = true
	return f, nil
}

func (f *dwMonoFonts) setCoverageGamma(gamma float64) {
	// DirectWrite supplies 8-bit coverage. Preserve the existing conversion
	// exactly, but calculate its 256 possible results once per font owner.
	for i := range f.coverage {
		f.coverage[i] = uint8(math.Round(255 * math.Pow(float64(i)/255, 1/gamma)))
	}
	for i := range f.colorCoverage {
		f.colorCoverage[i] = sourceCoverageLUT(uint8(i), float32(gamma), float32(math.Round(float64(f.contrast*255)))/255)
	}
}

// Skia first canonicalizes the paint channels to 3 bits, computes A8 luma,
// then canonicalizes that luma again. Reversing those steps changes edges.
func sourcePaintLuminance(r, g, b uint8) uint8 {
	canonical := func(v uint8) uint32 { n := uint32(v >> 5); return n<<5 | n<<2 | n>>1 }
	return uint8((canonical(r)*54 + canonical(g)*183 + canonical(b)*19) >> 13)
}

// Port of SkTMaskGamma_build_correcting_lut (Skia BSD, license in licenses/).
// Keep each source float32 operation; a float64 approximation is not exact.
func sourceCoverageLUT(index uint8, gamma, contrast float32) [256]uint8 {
	var table [256]uint8
	canonical := index<<5 | index<<2 | index>>1
	src := float32(canonical) / 255
	dst := 1 - src
	pow := func(v, exponent float32) float32 { return float32(math.Pow(float64(v), float64(exponent))) }
	linSrc, linDst := pow(src, gamma), pow(dst, gamma)
	adjusted := contrast * linDst
	for i := range table {
		a := float32(i) / 255
		a = a + (1-a)*adjusted*a
		out := pow(linSrc*a+(1-a)*linDst, 1/gamma)
		result := (out - dst) / (src - dst)
		table[i] = uint8(math.Round(float64(255 * result)))
	}
	return table
}
func (f *dwMonoFonts) close() {
	for i, face := range f.faces {
		dwRelease(face)
		f.faces[i] = nil
	}
	dwRelease(f.factory)
	f.factory = nil
}

type dwGlyph struct {
	index        uint16
	advance      fixed.Int26_6
	bounds       fixed.Rectangle26_6
	exactAdvance float64
	ok           bool
}
type dwMonoFace struct {
	fonts *dwMonoFonts
	size  float64
	index int
	// No bitmap cache here. The existing GoXFace caches rendered glyphs.
	glyphs map[rune]dwGlyph
}

func (f *dwMonoFonts) face(size float64, bold bool) font.Face {
	index := 0
	if bold {
		index = 1
	}
	return &dwMonoFace{fonts: f, size: size, index: index, glyphs: map[rune]dwGlyph{}}
}
func (f *dwMonoFace) Close() error                  { clear(f.glyphs); return nil }
func (f *dwMonoFace) Kern(rune, rune) fixed.Int26_6 { return 0 }
func (f *dwMonoFace) Metrics() font.Metrics {
	m := f.fonts.metrics[f.index]
	k := f.size * 64 / float64(m.em)
	value := func(v float64) fixed.Int26_6 { return fixed.Int26_6(math.Round(v * k)) }
	return font.Metrics{Height: value(float64(m.ascent) + float64(m.descent) + float64(m.gap)), Ascent: value(float64(m.ascent)), Descent: value(float64(m.descent)), XHeight: value(float64(m.x)), CapHeight: value(float64(m.cap))}
}
func (f *dwMonoFace) glyph(r rune) dwGlyph {
	if v, ok := f.glyphs[r]; ok {
		return v
	}
	ch := uint32(r)
	var index uint16
	face := f.fonts.faces[f.index]
	if dwError(f.fonts.indices[f.index](face, &ch, 1, &index)) != nil || index == 0 {
		return dwGlyph{}
	}
	var m dwGlyphMetrics
	if dwError(f.fonts.design[f.index](face, &index, 1, &m, 0)) != nil {
		return dwGlyph{}
	}
	advance := float64(m.advance) * f.size / float64(f.fonts.metrics[f.index].em)
	// This font's small embedded bitmap strikes use whole-pixel advances.
	// The outline strikes (20px and above) retain synthetic design metrics.
	if f.usesBitmapMetrics() {
		var h dwGlyphMetrics
		if dwError(f.fonts.hinted[f.index](face, float32(f.size), 1, 0, 1, &index, 1, &h, 0)) == nil {
			advance = math.Round(float64(h.advance) * f.size / float64(f.fonts.metrics[f.index].em))
		}
	}
	analysis, bounds, err := f.analyze(index, 0, 0)
	if err != nil {
		return dwGlyph{}
	}
	dwRelease(analysis)
	v := dwGlyph{index: index, advance: fixed.Int26_6(math.Round(advance * 64)), ok: true, exactAdvance: advance, bounds: fixed.R(int(bounds.left), int(bounds.top), int(bounds.right), int(bounds.bottom))}
	if len(f.glyphs) >= 512 {
		clear(f.glyphs)
	}
	f.glyphs[r] = v
	return v
}
func (f *dwMonoFace) GlyphAdvance(r rune) (fixed.Int26_6, bool) {
	v := f.glyph(r)
	return v.advance, v.ok
}
func (f *dwMonoFace) GlyphBounds(r rune) (fixed.Rectangle26_6, fixed.Int26_6, bool) {
	v := f.glyph(r)
	return v.bounds, v.advance, v.ok
}
func (f *dwMonoFace) analyze(index uint16, x, y float32) (*dwObject, dwRect, error) {
	run := dwGlyphRun{face: f.fonts.faces[f.index], size: float32(f.size), count: 1, indices: &index}
	var analysis *dwObject
	// Original Skia's DirectWrite selection uses the font's gasp-v1 ranges.
	// YaHei's symmetric-but-unfitted range requires disabled grid fitting;
	// applying the small-size fit there changes stems by whole pixels. The
	// 414 independent source masks include both sides of each boundary.
	// NSimSun retains its separately verified embedded-bitmap behavior.
	mode, measure, grid := uint32(5), uint32(0), uint32(2)
	for _, r := range f.fonts.gasp[f.index] {
		if math.Round(f.size) <= float64(r.max) {
			if r.flags&8 == 0 {
				mode = 4
			} else if !f.fonts.classicStrikes && r.flags&4 == 0 {
				grid = 1
			}
			break
		}
	}
	if f.usesBitmapMetrics() {
		mode, measure = 2, 1
	}
	hr := f.fonts.analysis(f.fonts.factory, &run, 0, mode, measure, grid, 0, x, y, &analysis)
	runtime.KeepAlive(run)
	if err := dwError(hr); err != nil {
		return nil, dwRect{}, err
	}
	var bounds dwRect
	if err := dwError(dwMethod[func(*dwObject, uint32, *dwRect) uintptr](analysis, 3)(analysis, 1, &bounds)); err != nil {
		dwRelease(analysis)
		return nil, bounds, err
	}
	return analysis, bounds, nil
}
func (f *dwMonoFace) Glyph(dot fixed.Point26_6, r rune) (image.Rectangle, image.Image, image.Point, fixed.Int26_6, bool) {
	return f.glyphMask(float32(dot.X)/64, float32(dot.Y)/64, r, &f.fonts.coverage)
}

func (f *dwMonoFace) glyphMask(x, y float32, r rune, coverage *[256]uint8) (image.Rectangle, image.Image, image.Point, fixed.Int26_6, bool) {
	v := f.glyph(r)
	if !v.ok {
		return image.Rectangle{}, nil, image.Point{}, 0, false
	}
	dr, mask, ok := f.glyphIndexMask(x, y, v.index, coverage)
	return dr, mask, image.Point{}, v.advance, ok
}

// Use the shaped glyph ID, including ligatures and tabular alternates. Looking
// the first rune up again would silently substitute a different glyph.
func (f *dwMonoFace) glyphIndexMask(x, y float32, index uint16, coverage *[256]uint8) (image.Rectangle, image.Image, bool) {
	a, b, err := f.analyze(index, x, y)
	if err != nil {
		return image.Rectangle{}, nil, false
	}
	defer dwRelease(a)
	dr := image.Rect(int(b.left), int(b.top), int(b.right), int(b.bottom))
	mask := image.NewAlpha(image.Rect(0, 0, dr.Dx(), dr.Dy()))
	data := make([]byte, len(mask.Pix)*3)
	if len(mask.Pix) > 0 {
		err = dwError(dwMethod[func(*dwObject, uint32, *dwRect, *byte, uint32) uintptr](a, 4)(a, 1, &b, &data[0], uint32(len(data))))
	}
	for i := range mask.Pix {
		raw := (uint16(data[i*3]) + uint16(data[i*3+1]) + uint16(data[i*3+2])) / 3
		// White paint's contrast multiplier is zero in Skia's destination-luma
		// taper. Its gamma is quantized to 2.6 fixed point before table lookup.
		mask.Pix[i] = coverage[raw]
	}
	return dr, mask, err == nil
}
