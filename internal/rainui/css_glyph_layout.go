package rainui

import (
	"math"
	"strings"

	"github.com/hajimehoshi/ebiten/v2/text/v2"
)

type cssGlyphPosition struct {
	id                  uint32
	start               int
	x, offsetX, offsetY float64
}

type cssGlyphRunKey struct {
	cssWidthKey
	scale float64
	mono  bool
}

// Blink keeps fractional shaped positions until the final glyph mask phase.
// Ebitengine's public positions round each advance to 1/64px first. A run like
// "ffi" can then cross a quarter-pixel boundary even though each single glyph
// is correct. Reuse the existing source HarfBuzz configuration at 16.16 scale.
// Only use a run when every original shaped glyph/cluster agrees below.
func (f *fonts) cssGlyphRun(s string, key fontKey, face text.Face, scale float64) []cssGlyphPosition {
	if (!key.mono && f.variable == nil) || (key.mono && !f.monoVariable) || strings.ContainsAny(s, "\r\n\t") || len(s) > 512 {
		return nil
	}
	tabular := f.tabularFaces[key] == face
	if scale <= 0 {
		scale = 1
	}
	cacheKey := cssGlyphRunKey{cssWidthKey{s, float64(key.size) / 64, segoeTextWeight(key.weight), tabular}, scale, key.mono}
	if run, ok := f.cssRuns[cacheKey]; ok {
		return run
	}
	shaper := f.cssShaperForFont(key.weight, tabular, key.mono)
	runes := []rune(s)
	bytes := make([]int, 0, len(runes)+1)
	for at := range s {
		bytes = append(bytes, at)
	}
	bytes = append(bytes, len(s))
	run := make([]cssGlyphPosition, 0, len(runes))
	x := 0.0
	// The source font cache's hundredth-pixel size is independent of the
	// final CSS inline-box rounding. Keep that fractional shaping scale here;
	// do not change the layout width or the actual device glyph mask size.
	shapeSize := math.Floor(cacheKey.size/scale*100) / 100 * scale
	var chinese *dwMonoFace
	for start := 0; start < len(runes); {
		if f.usesFallbackGlyph(runes[start], key.mono) {
			run = append(run, cssGlyphPosition{start: bytes[start], x: x})
			if chinese == nil {
				logicalSize := cacheKey.size
				if key.mono {
					logicalSize = cacheKey.size / scale
				}
				f.weight(logicalSize, key.weight, key.mono)
				chinese = f.cjkFaces[cjkKey(fontSizeKey(logicalSize), key.weight, key.mono && f.systemMono != nil)].(*text.GoXFace).UnsafeInternal().(*dwMonoFace)
			}
			v := chinese.glyph(runes[start])
			if chinese.usesBitmapMetrics() {
				x += v.exactAdvance * scale
			} else {
				x += v.exactAdvance / chinese.size * float64(int32(shapeSize*65536)) / 65536
			}
			start++
			continue
		}
		end := start + 1
		for end < len(runes) && !f.usesFallbackGlyph(runes[end], key.mono) {
			end++
		}
		shaper.font.XScale = int32(shapeSize * 65536)
		shaper.font.YScale = shaper.font.XScale
		shaper.buffer.Clear()
		shaper.buffer.AddRunes(runes[start:end], 0, -1)
		shaper.buffer.GuessSegmentProperties()
		shaper.buffer.Shape(shaper.font, shaper.features)
		for i, info := range shaper.buffer.Info {
			pos := shaper.buffer.Pos[i]
			run = append(run, cssGlyphPosition{id: uint32(info.Glyph), start: bytes[start+info.Cluster], x: x, offsetX: float64(pos.XOffset) / 65536, offsetY: -float64(pos.YOffset) / 65536})
			x += float64(pos.XAdvance) / 65536
		}
		start = end
	}
	if len(run) <= 256 {
		if f.cssRuns == nil {
			f.cssRuns = map[cssGlyphRunKey][]cssGlyphPosition{}
		}
		if len(f.cssRuns) >= 128 || f.cssRunGlyphs+len(run) > 4096 {
			clear(f.cssRuns)
			f.cssRunGlyphs = 0
		}
		f.cssRuns[cacheKey] = run
		f.cssRunGlyphs += len(run)
	}
	return run
}

func cssRunMatches(run []cssGlyphPosition, glyphs []text.LazyGlyph) bool {
	if len(run) != len(glyphs) || len(run) == 0 {
		return false
	}
	for i, p := range run {
		if p.id != glyphs[i].GID || p.start != glyphs[i].StartIndexInBytes {
			return false
		}
	}
	return true
}
