package rainui

import (
	"compress/gzip"
	"encoding/json"
	"fmt"
	"image/color"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/hajimehoshi/ebiten/v2"
)

func TestWallpaperHeaderActiveFollowsOriginalAppearanceInsteadOfPopover(t *testing.T) {
	// Identity is sufficient here: the state lookup never reads image pixels.
	g := &Game{wallpaper: new(ebiten.Image)}
	for _, open := range []bool{false, true} {
		g.wallpaperOpen = open
		background, foreground, scale := g.chromeControlTargets(0)
		if background != (color.NRGBA{255, 255, 255, 36}) || foreground != fg || scale != 1 {
			t.Fatalf("wallpaper active state changed with popover=%t: %v %v %g", open, background, foreground, scale)
		}
	}
	g.wallpaper = nil
	background, foreground, scale := g.chromeControlTargets(0)
	if background != (color.NRGBA{}) || foreground != text2 || scale != 1 {
		t.Fatal("opening the popover incorrectly marks an absent wallpaper active")
	}
}

type chromeSourceState struct {
	Pseudo []string
	Active bool
}

func (s chromeSourceState) flags() (hover, press, active bool) {
	for _, v := range s.Pseudo {
		hover = hover || v == "hover"
		press = press || v == "active"
	}
	return hover, press, s.Active
}

type chromeSourceSample struct {
	MS                float64
	Background, Color string
	Scale             float64
	Rect              [4]float64
}

func chromeSourceColor(t *testing.T, css string) color.NRGBA {
	t.Helper()
	var r, g, b int
	a := 1.0
	var err error
	if strings.HasPrefix(css, "rgba(") {
		_, err = fmt.Sscanf(css, "rgba(%d, %d, %d, %f)", &r, &g, &b, &a)
	} else {
		_, err = fmt.Sscanf(css, "rgb(%d, %d, %d)", &r, &g, &b)
	}
	if err != nil {
		t.Fatal(css, err)
	}
	return color.NRGBA{uint8(r), uint8(g), uint8(b), uint8(a*255 + .5)}
}

func TestChromeTransitionsMatchUnmodifiedOriginalAtEveryMillisecond(t *testing.T) {
	f, err := os.Open("testdata/chrome-timing-source.json.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	type metadata struct {
		Property         string
		Duration, Offset float64
	}
	var ref struct {
		FullDOM bool
		Cases   []struct {
			Name, Selector string
			From, To       chromeSourceState
			Before         chromeSourceSample
			Meta           []metadata
			Samples        []chromeSourceSample
		}
		Chains []struct {
			Name, Selector string
			Initial        chromeSourceState
			Stages         []struct {
				State   chromeSourceState
				Advance float64
				Before  chromeSourceSample
				Meta    []metadata
				Samples []chromeSourceSample
			}
		}
	}
	if err := json.NewDecoder(io.LimitReader(z, 4<<20)).Decode(&ref); err != nil {
		t.Fatal(err)
	}
	if !ref.FullDOM || len(ref.Cases) != 12 || len(ref.Chains) != 3 {
		t.Fatal("incomplete independent original header transition evidence")
	}
	index := func(selector string) int {
		return map[string]int{"#btn-wallpaper": 0, "#win-min": 1, "#win-max": 2, "#win-close": 3}[selector]
	}
	g := &Game{}
	geometry, err := os.ReadFile("testdata/chrome-source.json")
	if err != nil {
		t.Fatal(err)
	}
	var layout struct {
		Frames []struct {
			Width, DPR float64
			Measured   map[string]struct{ X, Y, W, H float64 }
		}
	}
	if err := json.Unmarshal(geometry, &layout); err != nil {
		t.Fatal(err)
	}
	parent := rect{}
	for _, frame := range layout.Frames {
		if frame.Width == 1280 && frame.DPR == 1 {
			p := frame.Measured[".floating-glass-bar"]
			parent = rect{p.X, p.Y, p.W, p.H}
		}
	}
	if parent.w == 0 {
		t.Fatal("missing original toolbar parent geometry")
	}
	boxes := map[string]rect{}
	for _, c := range ref.Cases {
		if strings.HasSuffix(c.Name, "-enter") {
			r := c.Before.Rect
			boxes[c.Selector] = rect{r[0], r[1], r[2], r[3]}
		}
	}
	initialize := func(i int, s chromeSourceState) chromeControlMotion {
		var m chromeControlMotion
		h, p, a := s.flags()
		m.initialize(g.chromeControlState(i, h, p, a))
		return m
	}
	retarget := func(m *chromeControlMotion, i int, s chromeSourceState) {
		h, p, a := s.flags()
		b, f, scale := g.chromeControlState(i, h, p, a)
		duration := .14
		if i == 0 {
			duration = .16
		}
		m.background.to(b, duration)
		m.foreground.to(f, duration)
		m.scale.to(scale, .1)
	}
	advance := func(m *chromeControlMotion, seconds float64) {
		m.background.advance(seconds)
		m.foreground.advance(seconds)
		m.scale.advance(seconds)
	}
	check := func(t *testing.T, m chromeControlMotion, sample chromeSourceSample, box rect) {
		t.Helper()
		advance(&m, sample.MS/1000)
		if got, want := m.background.value, chromeSourceColor(t, sample.Background); got != want {
			t.Fatalf("%gms background %v want %v (%s)", sample.MS, got, want, sample.Background)
		}
		if got, want := m.foreground.value, chromeSourceColor(t, sample.Color); got != want {
			t.Fatalf("%gms foreground %v want %v", sample.MS, got, want)
		}
		if got := float64(float32(m.scale.value)); got != sample.Scale {
			t.Fatalf("%gms transform %.16g want %.16g", sample.MS, got, sample.Scale)
		}
		if got, want := chromeTransformedRect(box, parent, m.scale.value), (rect{sample.Rect[0], sample.Rect[1], sample.Rect[2], sample.Rect[3]}); got != want {
			t.Fatalf("%gms pointer box %v want %v", sample.MS, got, want)
		}
	}
	checkDurations := func(t *testing.T, m chromeControlMotion, metas []metadata) {
		t.Helper()
		for _, meta := range metas {
			var duration float64
			switch meta.Property {
			case "background-color":
				duration = m.background.duration
			case "color":
				duration = m.foreground.duration
			case "transform":
				duration = m.scale.duration
			default:
				t.Fatal("unrecognized original property", meta.Property)
			}
			if float32(duration*1000) != float32(meta.Duration) {
				t.Fatalf("%s reversal duration %.16g want %.16g", meta.Property, duration*1000, meta.Duration)
			}
		}
	}
	for _, c := range ref.Cases {
		t.Run(c.Name, func(t *testing.T) {
			i := index(c.Selector)
			m := initialize(i, c.From)
			retarget(&m, i, c.To)
			checkDurations(t, m, c.Meta)
			for _, sample := range c.Samples {
				check(t, m, sample, boxes[c.Selector])
			}
		})
	}
	for _, c := range ref.Chains {
		t.Run(c.Name, func(t *testing.T) {
			i := index(c.Selector)
			m := initialize(i, c.Initial)
			for j, stage := range c.Stages {
				t.Run(fmt.Sprint(j), func(t *testing.T) {
					retarget(&m, i, stage.State)
					checkDurations(t, m, stage.Meta)
					for _, sample := range stage.Samples {
						check(t, m, sample, boxes[c.Selector])
					}
				})
				advance(&m, stage.Advance/1000)
			}
		})
	}
}
