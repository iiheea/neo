package rainui

import (
	"encoding/json"
	"math"
	"os"
	"testing"
)

// The reference is measured from production index.html with all of its CSS
// and scripts loaded. It is independent of these Go layout calculations.
func TestDashboardAndSettingsAgainstFullProductionPage(t *testing.T) {
	b, err := os.ReadFile("testdata/full-layout-source.json")
	if err != nil {
		t.Fatal(err)
	}
	type box struct{ X, Y, W, H float64 }
	var ref struct {
		FullDOM bool
		Frames  []struct {
			Width, Height float64
			View          string
			Layout        map[string][]box
		}
	}
	if err = json.Unmarshal(b, &ref); err != nil {
		t.Fatal(err)
	}
	if !ref.FullDOM {
		t.Fatal("reference must come from the complete production page")
	}
	check := func(got rect, want box, context string) {
		t.Helper()
		for i, pair := range [][2]float64{{got.x, want.X}, {got.y, want.Y}, {got.w, want.W}, {got.h, want.H}} {
			if math.Abs(pair[0]-pair[1]) > .03 {
				t.Fatalf("%s dimension %d got %v want %v", context, i, got, want)
			}
		}
	}
	f, err := loadFonts()
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	for _, frame := range ref.Frames {
		if frame.View == "dashboard" {
			area := frame.Layout[".bento-row-1"][0]
			d := dashboardGrid(rect{area.X, area.Y, area.W, frame.Height - 68}, frame.Width, 184, 144)
			check(d.hero, frame.Layout[".hero-card"][0], "hero")
			check(d.speed[0], frame.Layout[".speed-card-body"][0], "speed")
			check(d.mode, frame.Layout[".mode-strip"][0], "mode")
			check(d.toggle[0], frame.Layout[".toggle-tile"][0], "switch card")
			check(d.info[0], frame.Layout[".card-inner"][0], "info card")
			if frame.Width > 1160 {
				row := frame.Layout[".bento-row-4"][0]
				check(d.telemetry, box{row.X, row.Y, (row.W - 12) * .6, row.H}, "telemetry")
			}
		} else if frame.View == "settings" {
			content := frame.Layout[".set-items-host"][0]
			g := &Game{fonts: f, scale: 1}
			row := g.settingLayout(settingItem{Title: "开机自动启动", Desc: "登录系统时启动并驻留托盘", Type: "sw"}, rect{content.X, content.Y, content.W, content.H}, content.Y+14)
			want := frame.Layout[".set-item-row"][0]
			// The user explicitly requested larger text. A 21px title + 4px gap
			// + 19px description + the original 26px padding needs 70px.
			want.H = 70
			check(row.box, want, "setting row with readable type")
		}
	}
}

func TestExportedOverviewAssetsExist(t *testing.T) {
	for _, name := range []string{"lan", "service", "memory", "outbound", "next", "copy", "window-min", "window-max", "window-close"} {
		if _, err := resources.ReadFile("assets/" + name + ".png"); err != nil {
			t.Fatal(err)
		}
	}
}

func TestHeroFractionalTracksAgainstFullProductionDOM(t *testing.T) {
	data, err := os.ReadFile("testdata/hero-tracks-source.json")
	if err != nil {
		t.Fatal(err)
	}
	var source struct {
		FullDOM bool
		Frames  []struct {
			Name      string
			Available float64
			Tracks    []float64
		}
	}
	if err = json.Unmarshal(data, &source); err != nil {
		t.Fatal(err)
	}
	if !source.FullDOM || len(source.Frames) != 8 {
		t.Fatal("expected all eight independent complete-DOM hero measurements")
	}
	for _, frame := range source.Frames {
		got := cssFlexTracks(frame.Available, 1.2, .85, 1)
		if len(frame.Tracks) != len(got) {
			t.Fatal("incomplete source tracks")
		}
		for i, width := range got {
			if width != frame.Tracks[i] {
				t.Fatalf("%s track %d: %v vs source %v", frame.Name, i, width, frame.Tracks[i])
			}
		}
	}
}

func TestNodeTracksAgainstMeasuredProductionCards(t *testing.T) {
	data, err := os.ReadFile("testdata/node-grid-source.json")
	if err != nil {
		t.Fatal(err)
	}
	var source struct {
		FullDOM bool
		Frames  []struct {
			Name   string
			Layout map[string][]geometryBox
		}
	}
	if err = json.Unmarshal(data, &source); err != nil {
		t.Fatal(err)
	}
	if !source.FullDOM || len(source.Frames) != 4 {
		t.Fatal("expected all four complete production DOM viewports")
	}
	for _, frame := range source.Frames {
		grids := frame.Layout[".node-grid"]
		if len(grids) != 2 || len(frame.Layout[".node-card"]) != 9 {
			t.Fatalf("%s: expected both subscriptions and all nine source cards", frame.Name)
		}
		for _, want := range frame.Layout[".node-card"] {
			found := false
			for _, grid := range grids {
				if want.Y < grid.Y || want.Y >= grid.Y+grid.H {
					continue
				}
				columns := max(1, int((grid.W+6)/182))
				for index := range columns {
					left, width := equalGridTrack(grid.W, 6, columns, index)
					if math.Abs(grid.X+left-want.X) < 1e-7 && math.Abs(width-want.W) < 1e-7 {
						found = true
					}
				}
			}
			if !found {
				t.Fatalf("%s: production card x=%v width=%v is absent from native tracks", frame.Name, want.X, want.W)
			}
		}
	}
}
