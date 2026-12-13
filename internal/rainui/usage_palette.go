package rainui

import (
	"image"
	"image/color"
	"math"

	"github.com/hajimehoshi/ebiten/v2"
)

// One small immutable ramp, shared by every day and DPI. Interpolate the
// actual anchor colours in a perceptual space, with matching tangents at
// 20/40 GB. Separate easing curves in HSV created bright rainbow stripes.
const usagePaletteSize = 1024

var usageColorAnchors = [4]color.NRGBA{
	{164, 220, 255, 255}, {26, 109, 247, 255},
	{255, 196, 24, 255}, {238, 57, 59, 255},
}

func usageToLab(c color.NRGBA) [3]float64 {
	linear := func(v uint8) float64 {
		x := float64(v) / 255
		if x <= .04045 {
			return x / 12.92
		}
		return math.Pow((x+.055)/1.055, 2.4)
	}
	r, g, b := linear(c.R), linear(c.G), linear(c.B)
	l := math.Cbrt(.4122214708*r + .5363325363*g + .0514459929*b)
	m := math.Cbrt(.2119034982*r + .6806995451*g + .1073969566*b)
	s := math.Cbrt(.0883024619*r + .2817188376*g + .6299787005*b)
	return [3]float64{.2104542553*l + .793617785*m - .0040720468*s, 1.9779984951*l - 2.428592205*m + .4505937099*s, .0259040371*l + .7827717662*m - .808675766*s}
}

func usageFromLab(c [3]float64) color.NRGBA {
	l, m, s := c[0]+.3963377774*c[1]+.2158037573*c[2], c[0]-.1055613458*c[1]-.0638541728*c[2], c[0]-.0894841775*c[1]-1.291485548*c[2]
	l, m, s = l*l*l, m*m*m, s*s*s
	encode := func(v float64) uint8 {
		v = max(0, min(1, v))
		if v <= .0031308 {
			v *= 12.92
		} else {
			v = 1.055*math.Pow(v, 1/2.4) - .055
		}
		return uint8(math.Round(v * 255))
	}
	return color.NRGBA{encode(4.0767416621*l - 3.3077115913*m + .2309699292*s), encode(-1.2684380046*l + 2.6097574011*m - .3413193965*s), encode(-.0041960863*l - .7034186147*m + 1.707614701*s), 255}
}

// Shape-preserving cubic Hermite: no per-segment restart or channel overshoot.
func usageSpline(values [4]float64, level float64) float64 {
	d := [3]float64{values[1] - values[0], values[2] - values[1], values[3] - values[2]}
	var slope [4]float64
	for i := 1; i < 3; i++ {
		if d[i-1]*d[i] > 0 {
			slope[i] = 2 * d[i-1] * d[i] / (d[i-1] + d[i])
		}
	}
	endpoint := func(a, b float64) float64 {
		m := (3*a - b) / 2
		if m*a <= 0 {
			return 0
		}
		if a*b < 0 && math.Abs(m) > 3*math.Abs(a) {
			return 3 * a
		}
		return m
	}
	slope[0], slope[3] = endpoint(d[0], d[1]), endpoint(d[2], d[1])
	level = max(0, min(3, level))
	i := min(2, int(level))
	t := level - float64(i)
	t2, t3 := t*t, t*t*t
	return (2*t3-3*t2+1)*values[i] + (t3-2*t2+t)*slope[i] + (-2*t3+3*t2)*values[i+1] + (t3-t2)*slope[i+1]
}

func usageRampLab(level float64) [3]float64 {
	var anchors [4][3]float64
	for i, c := range usageColorAnchors {
		anchors[i] = usageToLab(c)
	}
	var c [3]float64
	for channel := range c {
		c[channel] = usageSpline([4]float64{anchors[0][channel], anchors[1][channel], anchors[2][channel], anchors[3][channel]}, level)
	}
	return c
}

func newUsagePalette() *ebiten.Image {
	ramp := image.NewNRGBA(image.Rect(0, 0, usagePaletteSize, 1))
	for x := 0; x < usagePaletteSize; x++ {
		ramp.SetNRGBA(x, 0, usageFromLab(usageRampLab(float64(x)*3/(usagePaletteSize-1))))
	}
	return ebiten.NewImageFromImage(ramp)
}

func (g *Game) usageImages() [4]*ebiten.Image {
	if g.usagePalette == nil {
		g.usagePalette = newUsagePalette()
	}
	return [4]*ebiten.Image{g.usagePalette}
}
