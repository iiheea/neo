package rainui

import (
	"github.com/hajimehoshi/ebiten/v2/text/v2"
	"math"
	"testing"
)

func TestLogMixedPunctuationKeepsFallbackGlyphPositions(t *testing.T) {
	fonts, err := loadFonts()
	if err != nil {
		t.Fatal(err)
	}
	defer fonts.close()
	for _, scale := range []float64{1, 1.25, 1.5, 2} {
		for _, value := range []string{"开始连接（vless）", "更新订阅：HTTP 503；稍后重试", "TUN 已关闭；网络恢复"} {
			face := fonts.weight(14*scale, 600, false)
			key := fontKey{fontSizeKey(14 * scale), 600, false}
			glyphs := text.AppendLazyGlyphs(nil, value, face, nil)
			run := fonts.cssGlyphRun(value, key, face, scale)
			if !cssRunMatches(run, glyphs) {
				continue
			}
			for i, p := range run {
				want := glyphs[i].OriginX - glyphs[0].OriginX
				if delta := math.Abs(p.x - want); delta > .6*scale {
					t.Errorf("DPI %g %q byte%d: accepted position=%g fallback=%g delta=%g", scale, value, p.start, p.x, want, delta)
				}
			}
		}
	}
}
