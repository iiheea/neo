package rainui

import (
	"image"
	"image/color"
	"math"
	"unicode/utf8"

	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/text/v2"
)

type sourceGlyphKey struct {
	font             cjkFontKey
	rune             rune
	phase, luminance uint8
	latinWeight      uint16
	glyphID          uint16
}

// A tiny, fixed numeric memo for masks successfully measured as empty.
// It owns no font/bitmap/GPU resources, does not grow, and does not change the
// existing image cache or its budget. Failed native reads are never recorded.
type emptyGlyphMemo struct {
	keys        [8]sourceGlyphKey
	count, next int
}

func (m *emptyGlyphMemo) contains(key sourceGlyphKey) bool {
	for _, previous := range m.keys[:m.count] {
		if previous == key {
			return true
		}
	}
	return false
}

func (m *emptyGlyphMemo) add(key sourceGlyphKey) {
	m.keys[m.next] = key
	m.next = (m.next + 1) % len(m.keys)
	m.count = min(m.count+1, len(m.keys))
}

type sourceGlyphImage struct {
	image  *ebiten.Image
	offset image.Point
	used   uint64
}

// The source grayscale scaler has four horizontal phases and an integer
// baseline. Normalize negative origins too, so phase 4 never creates a fifth
// bitmap and carrying into the next pixel keeps the same paint position.
func sourceGlyphOrigin(x, y float64) (int, int, uint8) {
	x4 := int(math.Floor(x*4 + .5))
	x0 := int(math.Floor(float64(x4) / 4))
	return x0, int(math.Floor(y + .5)), uint8(x4 - x0*4)
}

func (g *Game) sourceGlyph(face *dwMonoFace, key sourceGlyphKey) *sourceGlyphImage {
	if g.sourceGlyphs == nil {
		g.sourceGlyphs = make(map[sourceGlyphKey]*sourceGlyphImage)
	}
	g.cacheClock++
	if glyph := g.sourceGlyphs[key]; glyph != nil {
		glyph.used = g.cacheClock
		return glyph
	}
	if g.emptyGlyphs.contains(key) {
		return nil
	}
	var dr image.Rectangle
	var mask image.Image
	var ok bool
	if key.latinWeight != 0 {
		dr, mask, ok = face.glyphIndexMask(float32(key.phase)/4, 0, key.glyphID, &face.fonts.colorCoverage[key.luminance])
	} else {
		dr, mask, _, _, ok = face.glyphMask(float32(key.phase)/4, 0, key.rune, &face.fonts.colorCoverage[key.luminance])
	}
	if !ok || dr.Empty() {
		if ok && dr.Empty() {
			g.emptyGlyphs.add(key)
		}
		return nil
	}
	glyph := &sourceGlyphImage{image: ebiten.NewImageFromImage(mask), offset: dr.Min, used: g.cacheClock}
	g.sourceGlyphs[key] = glyph
	g.cacheBudgetDirty = true
	return glyph
}

// Preserve the original shaper, advances, ligatures and tabular alternates.
// Named Text and Chinese masks use their final source phase instead of
// tinting/interpolating an outline or white integer-positioned bitmap.
// This path does not allocate a page- or text-sized render surface.
func (g *Game) drawSourceText(dst *ebiten.Image, s string, face text.Face, font fontKey, paint color.NRGBA, options *text.DrawOptions) {
	g.drawSourceTextTracking(dst, s, face, font, paint, options, 0)
}

func (g *Game) drawSourceTextTracking(dst *ebiten.Image, s string, face text.Face, font fontKey, paint color.NRGBA, options *text.DrawOptions, tracking float64) {
	if s == "" {
		return
	}
	hasHan := false
	for _, r := range s {
		if g.fonts.usesFallbackGlyph(r, font.mono) {
			hasHan = true
			break
		}
	}
	latin := g.fonts.sourceLatinFace(font)
	if (!hasHan && latin == nil) || options.GeoM.Element(0, 0) != 1 || options.GeoM.Element(1, 1) != 1 || options.GeoM.Element(0, 1) != 0 || options.GeoM.Element(1, 0) != 0 {
		text.Draw(dst, s, face, options)
		return
	}
	ck := cjkKey(font.size, font.weight, font.mono && g.fonts.systemMono != nil)
	var chinese *dwMonoFace
	if hasHan {
		chinese = g.fonts.cjkFaces[ck].(*text.GoXFace).UnsafeInternal().(*dwMonoFace)
	}
	a := options.ColorScale.A()
	if a == 0 {
		return
	}
	// Keep the original paint channels separate from premultiplied alpha.
	// Recovering them by division loses channel bits during a very faint fade.
	luminance := sourcePaintLuminance(paint.R, paint.G, paint.B)
	g.textGlyphScratch = text.AppendLazyGlyphs(g.textGlyphScratch[:0], s, face, &options.LayoutOptions)
	positions := g.fonts.cssGlyphRun(s, font, face, g.scale)
	if !cssRunMatches(positions, g.textGlyphScratch) {
		positions = nil
	}
	g.textDrawScratch = g.textDrawScratch[:0]
	for i, glyph := range g.textGlyphScratch {
		r, _ := utf8.DecodeRuneInString(s[glyph.StartIndexInBytes:])
		var source *dwMonoFace
		key := sourceGlyphKey{font: ck, phase: 0, luminance: luminance}
		if glyph.GID == 0 && chinese != nil {
			source, key.rune = chinese, r
		} else if latin != nil && glyph.GID > 0 && glyph.GID <= math.MaxUint16 {
			source = latin
			key.font = cjkFontKey{size: font.size, mono: font.mono}
			key.latinWeight, key.glyphID = uint16(segoeTextWeight(font.weight)), uint16(glyph.GID)
		}
		if source != nil {
			gx, gy := glyph.OriginX+glyph.OriginOffsetX, glyph.OriginY+glyph.OriginOffsetY
			if positions != nil {
				gx = g.textGlyphScratch[0].OriginX + positions[i].x + positions[i].offsetX
				gy = glyph.OriginY + positions[i].offsetY
			}
			gx += float64(i) * tracking
			x, y := options.GeoM.Apply(gx, gy)
			margin := float64(font.size)/64*2 + 2
			bounds := dst.Bounds()
			if x+margin < float64(bounds.Min.X) || x-margin > float64(bounds.Max.X) || y+margin < float64(bounds.Min.Y) || y-margin > float64(bounds.Max.Y) {
				continue
			}
			x0, y0, phase := sourceGlyphOrigin(x, y)
			key.phase = phase
			img := g.sourceGlyph(source, key)
			if img != nil {
				g.textDrawScratch = append(g.textDrawScratch, sourceTextDraw{img.image, float64(x0 + img.offset.X), float64(y0 + img.offset.Y), false, true})
			}
			continue
		}
		if glyph.ImageBounds.Empty() {
			continue
		}
		if img := glyph.Image(); img != nil {
			x, y := options.GeoM.Apply(float64(glyph.ImageBounds.Min.X), float64(glyph.ImageBounds.Min.Y))
			g.textDrawScratch = append(g.textDrawScratch, sourceTextDraw{img, x, y, glyph.Colored(), false})
		}
	}
	// Realize before drawing, preserving the engine's batched atlas uploads.
	for _, glyph := range g.textDrawScratch {
		op := options.DrawImageOptions
		op.GeoM.Reset()
		op.GeoM.Translate(glyph.x, glyph.y)
		if glyph.source {
			// Original atlas text stores the premultiplied paint in RGBA8
			// vertices before multiplying by glyph coverage.
			q := func(v float32) float32 { return float32(math.Floor(float64(v)*255+.5)) / 255 }
			op.ColorScale.Set(q(op.ColorScale.R()), q(op.ColorScale.G()), q(op.ColorScale.B()), q(op.ColorScale.A()))
		}
		if glyph.colored {
			op.ColorScale.Reset()
			op.ColorScale.ScaleAlpha(a)
		}
		dst.DrawImage(glyph.image, &op)
	}
	clear(g.textDrawScratch)
	g.textDrawScratch = g.textDrawScratch[:0]
	clear(g.textGlyphScratch)
	g.textGlyphScratch = g.textGlyphScratch[:0]
}

type sourceTextDraw struct {
	image   *ebiten.Image
	x, y    float64
	colored bool
	source  bool
}

func (g *Game) releaseSourceGlyphs() {
	g.emptyGlyphs = emptyGlyphMemo{}
	for key, glyph := range g.sourceGlyphs {
		glyph.image.Dispose()
		delete(g.sourceGlyphs, key)
	}
	g.textGlyphScratch, g.textDrawScratch = nil, nil
}
