package rainui

// Blink accumulates shaped advances before rounding its inline box to 1/64px.
// The renderer's public text.Advance rounds each glyph earlier. Keep the
// original high-precision layout for CSS content-sized settings controls.
import (
	"math"
	"unicode"

	tf "github.com/go-text/typesetting/font"
	"github.com/go-text/typesetting/harfbuzz"
	"github.com/hajimehoshi/ebiten/v2/text/v2"
)

type cssWidthKey struct {
	text    string
	size    float64
	weight  int
	tabular bool
}
type cssShaperKey struct {
	weight  int
	tabular bool
	mono    bool
}
type cssShaper struct {
	font     *harfbuzz.Font
	buffer   *harfbuzz.Buffer
	features []harfbuzz.Feature
}

// Match MultiFace's actual font coverage. Full-width punctuation is not Han;
// shaping it as a missing Latin glyph shortens each advance by about 5px.
func (f *fonts) usesFallbackGlyph(r rune, mono bool) bool {
	source := f.variable
	if mono && f.mono != nil {
		source = f.mono
	}
	if source == nil {
		return unicode.Is(unicode.Han, r)
	}
	_, present := source.UnsafeInternal().(*tf.Face).NominalGlyph(r)
	return !present
}

// Windows exposes the named Text instances to Chromium, rather than a free
// wght axis. These boundaries are measured from the original DOM with
// CSS.getPlatformFontsForNode; 620 resolves to Semibold and 660 to Bold.
func segoeTextWeight(weight int) int {
	switch {
	case weight <= 325:
		return 300
	case weight <= 375:
		return 350
	case weight < 500:
		return 400
	case weight < 650:
		return 600
	default:
		return 700
	}
}

func (f *fonts) cssShaper(weight int, tabular bool) *cssShaper {
	return f.cssShaperForFont(weight, tabular, false)
}

func (f *fonts) cssShaperForFont(weight int, tabular, mono bool) *cssShaper {
	if f.cssShapers == nil {
		f.cssShapers = map[cssShaperKey]*cssShaper{}
	}
	sk := cssShaperKey{segoeTextWeight(weight), tabular, mono}
	shaper := f.cssShapers[sk]
	if shaper == nil {
		source := f.variable
		if mono {
			source = f.mono
		}
		original := source.UnsafeInternal().(*tf.Face)
		face := tf.NewFace(original.Font)
		variations := []tf.Variation{{Tag: tf.Tag(text.MustParseTag("wght")), Value: float32(sk.weight)}}
		if !mono {
			variations = append(variations, tf.Variation{Tag: tf.Tag(text.MustParseTag("opsz")), Value: 10.5})
		}
		face.SetVariations(variations)
		shaper = &cssShaper{font: harfbuzz.NewFont(face), buffer: harfbuzz.NewBuffer()}
		if tabular {
			shaper.features = []harfbuzz.Feature{{Tag: tf.Tag(text.MustParseTag("tnum")), Value: 1, Start: harfbuzz.FeatureGlobalStart, End: harfbuzz.FeatureGlobalEnd}}
		}
		f.cssShapers[sk] = shaper
	}
	return shaper
}

func (f *fonts) cssTextWidth(s string, size float64, weight int, tabular bool) float64 {
	if f.variable == nil {
		return text.Advance(s, f.weight(size, weight, false))
	}
	key := cssWidthKey{s, size, weight, tabular}
	if width, ok := f.cssWidths[key]; ok {
		return width
	}
	shaper := f.cssShaper(weight, tabular)
	width := 0.0
	runes := []rune(s)
	for start := 0; start < len(runes); {
		cjk := f.usesFallbackGlyph(runes[start], false)
		end := start + 1
		for end < len(runes) && f.usesFallbackGlyph(runes[end], false) == cjk {
			end++
		}
		if cjk {
			width += text.Advance(string(runes[start:end]), f.weight(size, weight, false))
		} else {
			shaper.font.XScale = int32(math.Round(size * 65536))
			shaper.font.YScale = shaper.font.XScale
			shaper.buffer.Clear()
			shaper.buffer.AddRunes(runes[start:end], 0, -1)
			shaper.buffer.GuessSegmentProperties()
			shaper.buffer.Shape(shaper.font, shaper.features)
			for _, glyph := range shaper.buffer.Pos {
				width += float64(glyph.XAdvance) / 65536
			}
		}
		start = end
	}
	// Long arbitrary values are measured but never retained in the cache.
	if len(s) <= 512 {
		if f.cssWidths == nil {
			f.cssWidths = map[cssWidthKey]float64{}
		}
		if len(f.cssWidths) >= 256 {
			clear(f.cssWidths)
		}
		f.cssWidths[key] = width
	}
	return width
}
