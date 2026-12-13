package rainui

import (
	"encoding/json"
	"math"
	"os"
	"rain/internal/client"
	"rain/internal/model"
	"testing"
)

func TestNodeSheetMatchesBundledMotionAtEveryFrame(t *testing.T) {
	b, err := os.ReadFile("testdata/node-sheet-motion-source.json")
	if err != nil {
		t.Fatal(err)
	}
	var source struct {
		Samples []struct{ Time, Y, Opacity float64 }
	}
	if err = json.Unmarshal(b, &source); err != nil {
		t.Fatal(err)
	}
	m := overlayMotion{kind: "nodeSheet"}
	m.to(1)
	for i, sample := range source.Samples {
		if i > 0 {
			m.step(sample.Time - source.Samples[i-1].Time)
		}
		y, a := m.sheetPose()
		// Motion uses separate completion tolerances per property. Its settled
		// tail may snap while ours still differs by a subpixel amount.
		if math.Abs(y-sample.Y) > .001 || math.Abs(a-clamp(sample.Opacity, 0, 1)) > .001 {
			t.Fatalf("at %.4f: y %.6f/%.6f alpha %.6f/%.6f", sample.Time, y, sample.Y, a, sample.Opacity)
		}
	}
	for _, steps := range []int{3, 9, 17, 36} {
		m = overlayMotion{kind: "nodeSheet"}
		m.to(1)
		for range steps {
			m.step(1.0 / 60)
		}
		y, a := m.sheetPose()
		m.to(0)
		y0, a0 := m.sheetPose()
		if math.Abs(y-y0) > 1e-9 || math.Abs(a-a0) > 1e-9 {
			t.Fatal("close jumped")
		}
		m.step(.06)
		y, a = m.sheetPose()
		m.to(1)
		y0, a0 = m.sheetPose()
		if math.Abs(y-y0) > 1e-9 || math.Abs(a-a0) > 1e-9 {
			t.Fatal("reopen jumped")
		}
	}
}

func TestNodeSheetLayoutReusesMeasurementsAndGrowsForNames(t *testing.T) {
	f, err := loadFonts()
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	for _, width := range []float64{460, 900, 1280, 1920} {
		g := &Game{fonts: f, scale: 1, w: width, h: 800}
		g.controller = client.New(t.TempDir(), true)
		defer g.controller.Close()
		g.view.State = model.Default()
		g.view.State.Subscriptions = []model.Subscription{{ID: "a", Name: "Rain Tokyo"}}
		for i := range 20 {
			g.view.State.Nodes = append(g.view.State.Nodes, model.Node{ID: string(rune('a' + i)), SubscriptionID: "a", Name: "长节点名字-very-long-fully-visible-name-东京"})
		}
		g.view.ModalID = "a"
		l := g.prepareNodeSheetLayout()
		for _, item := range l.items {
			if item.box.x < 0 || item.box.x+item.box.w > l.width || item.box.h < 49+float64(len(item.lines))*17.5 {
				t.Fatal("node escaped layout", item)
			}
		}
		builds := g.nodeSheetLayoutBuilds
		for range 120 {
			g.prepareNodeSheetLayout()
			g.nodeSheetGeometry()
		}
		if g.nodeSheetLayoutBuilds != builds {
			t.Fatal("animation remeasured nodes")
		}
		g.view.ModalID = "empty"
		empty := g.nodeSheetGeometry()
		if len(g.nodeSheetLayout.items) != 0 || empty.h >= min(480, g.h*.55) {
			t.Fatal("empty group retained full-height sheet")
		}
	}
}
