package rainui

// Geometry evidence is collected from the rectangles used by Draw, after the
// real fixture has been laid out. It does not supply the expected card height.
import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"rain/internal/model"
	"strings"

	"github.com/hajimehoshi/ebiten/v2"
)

type geometryBox struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
}

func geometryRect(r rect) geometryBox { return geometryBox{r.x, r.y, r.w, r.h} }

func nodeOverflowVisualState(long bool) model.State {
	s := isolatedVisualState(long)
	s.Subscriptions[1].Name = strings.Repeat("Seattle-订阅标题-very-long-", 4)
	for i := len(s.Nodes); i < 72; i++ {
		source := "preview-a"
		if i%2 == 1 {
			source = "preview-b"
		}
		name := fmt.Sprintf("东京 · 节点-%02d", i+1)
		if long && i%8 == 0 {
			name = "长节点名称-" + strings.Repeat("very-long-", 5) + fmt.Sprintf("-%02d", i+1)
		}
		s.Nodes = append(s.Nodes, model.Node{
			Name: name, Protocol: "vless", Server: "192.0.2.1", Port: 443,
			UUID:           fmt.Sprintf("00000000-0000-4000-8000-%012d", i+1),
			SubscriptionID: source, Network: "tcp", Security: "tls", SNI: "example.invalid",
		})
	}
	return s
}

func (v *visualCheck) recordGeometry(selector string, boxes ...rect) {
	if v.geometryRects == nil {
		v.geometryRects = make(map[string][]geometryBox)
	}
	v.geometryRects[selector] = nil
	for _, r := range boxes {
		v.geometryRects[selector] = append(v.geometryRects[selector], geometryRect(r))
	}
}

func (v *visualCheck) geometrySteps(g *Game) {
	if g.options.ConnectivityCheck {
		v.connectivitySteps(g)
		return
	}
	if g.options.SubscriptionCheck {
		v.subscriptionGeometrySteps(g)
		return
	}
	if g.options.ControlsCheck {
		v.pageGeometrySteps(g)
		return
	}
	set := func(g *Game, width int, kind string) {
		v.geometryWidth = width
		s := isolatedVisualState(kind == "long")
		if kind == "empty" {
			s = model.Default()
		}
		if err := g.controller.PreviewState(s); err != nil {
			v.failures = append(v.failures, err.Error())
		}
		g.controller.Poll()
		g.view = g.controller.View()
		g.scroll[0] = 0
		g.dirty = true
		ebiten.SetWindowSize(width, 800)
	}
	g.setPage(0)
	set(g, 1913, "normal")
	v.steps = nil
	for i, c := range []struct {
		width int
		kind  string
	}{{1913, "normal"}, {1280, "normal"}, {1160, "normal"}, {900, "normal"}, {1280, "long"}, {900, "long"}, {1280, "empty"}, {900, "empty"}} {
		width, kind := c.width, c.kind
		var action func(*Game)
		if i > 0 {
			action = func(g *Game) { set(g, width, kind) }
		}
		v.steps = append(v.steps, checkStep{float64(i)*.9 + .6, fmt.Sprintf("geometry-%d-%s", width, kind), action})
	}
	v.steps = append(v.steps, checkStep{8.2, "", func(g *Game) { v.finish(g) }})
	v.stepReady = g.clock + v.steps[0].at
}

func (v *visualCheck) pageGeometrySteps(g *Game) {
	v.steps = nil
	i := 0
	for _, width := range []int{1913, 1280, 1160, 900} {
		for _, scenario := range []struct {
			page, category int
			long           bool
		}{{1, 0, false}, {1, 0, true}, {4, 0, false}, {4, 1, false}, {4, 2, false}, {4, 3, false}, {4, 4, false}} {
			width, page, category, long := width, scenario.page, scenario.category, scenario.long
			kind := fmt.Sprintf("category-%d", category)
			if page == 1 {
				kind = "normal"
				if long {
					kind = "long"
				}
			}
			v.steps = append(v.steps, checkStep{float64(i)*1.2 + .5, "", func(g *Game) {
				v.geometryWidth = width
				v.geometryRects = make(map[string][]geometryBox)
				if err := g.controller.PreviewState(isolatedVisualState(long)); err != nil {
					v.failures = append(v.failures, err.Error())
				}
				g.controller.Poll()
				g.view = g.controller.View()
				g.settingsCategory = category
				g.scroll[page] = 0
				g.setPage(page)
				g.nodeInspectorOpen = false
				g.dirty = true
				ebiten.SetWindowSize(width, 800)
			}})
			v.steps = append(v.steps, checkStep{float64(i)*1.2 + 1, fmt.Sprintf("pages-%d-%d-%s", width, page, kind), nil})
			i++
		}
	}
	for _, width := range []int{1280, 900} {
		width := width
		v.steps = append(v.steps, checkStep{float64(i)*1.2 + .5, "", func(g *Game) {
			v.geometryWidth = width
			v.geometryRects = make(map[string][]geometryBox)
			if err := g.controller.PreviewState(nodeOverflowVisualState(true)); err != nil {
				v.failures = append(v.failures, err.Error())
			}
			g.controller.Poll()
			g.view = g.controller.View()
			g.scroll[1] = 0
			g.nodeInspectorOpen = false
			g.setPage(1)
			g.dirty = true
			ebiten.SetWindowSize(width, 800)
		}})
		v.steps = append(v.steps, checkStep{float64(i)*1.2 + 1, fmt.Sprintf("pages-%d-1-overflow-top", width), nil})
		i++
		v.steps = append(v.steps, checkStep{float64(i)*1.2 + .5, "", func(g *Game) {
			g.scroll[1] = max(0, g.totalHeight-g.content.h)
			g.dirty = true
		}})
		v.steps = append(v.steps, checkStep{float64(i)*1.2 + 1, fmt.Sprintf("pages-%d-1-overflow-bottom", width), nil})
		i++
	}
	v.steps = append(v.steps, checkStep{float64(i)*1.2 + .8, "", func(g *Game) { v.finish(g) }})
	v.stepReady = g.clock + v.steps[0].at
}

func (v *visualCheck) subscriptionGeometrySteps(g *Game) {
	v.steps = nil
	for i, c := range []struct {
		width int
		kind  string
		open  bool
	}{{1913, "normal", false}, {1913, "normal", true}, {1280, "normal", false}, {1280, "normal", true}, {1160, "normal", false}, {1160, "normal", true}, {900, "normal", false}, {900, "normal", true}, {1280, "long", false}, {1280, "long", true}, {900, "long", false}, {900, "long", true}} {
		width, kind, open := c.width, c.kind, c.open
		state := "closed"
		if open {
			state = "open"
		}
		v.steps = append(v.steps, checkStep{float64(i)*1.2 + .5, "", func(g *Game) {
			v.geometryWidth = width
			s := isolatedVisualState(false)
			if kind == "long" {
				s.Subscriptions[0].Name = "用于核对长名称自然换行的订阅名称 Rain Tokyo"
			}
			if err := g.controller.PreviewState(s); err != nil {
				v.failures = append(v.failures, err.Error())
			}
			g.controller.Poll()
			g.view = g.controller.View()
			g.setPage(2)
			g.scroll[2] = 0
			g.subscriptionListScroll = 0
			for _, sub := range s.Subscriptions {
				value := 0.0
				if open && sub.ID == "preview-a" {
					value = 1
				}
				scene := g.scene(sub.ID)
				scene.value, scene.target, scene.from = value, value, value
			}
			g.dirty = true
			ebiten.SetWindowSize(width, 800)
		}})
		v.steps = append(v.steps, checkStep{float64(i)*1.2 + 1, fmt.Sprintf("subscriptions-%d-%s-%s", width, kind, state), nil})
	}
	v.steps = append(v.steps, checkStep{15.2, "", func(g *Game) { v.finish(g) }})
	v.stepReady = g.clock + v.steps[0].at
}

func (v *visualCheck) captureGeometry(g *Game, name string) {
	if g.page == 1 {
		content := v.geometryRects[".node-grid-content"]
		viewport := v.geometryRects[".node-scroll-viewport"]
		cards := v.geometryRects[".node-card"]
		thumbs := v.geometryRects[".node-scrollbar"]
		if len(content) != 1 || len(viewport) != 1 {
			v.failures = append(v.failures, name+": node scroll viewport geometry missing")
		} else {
			contentRight := content[0].X + content[0].W
			viewportRight := viewport[0].X + viewport[0].W
			if content[0].W != viewport[0].W-nodeScrollGutter || content[0].Y != viewport[0].Y || content[0].H != viewport[0].H {
				v.failures = append(v.failures, name+": card grid does not reserve the stable scrollbar gutter")
			}
			for _, card := range cards {
				if card.X < content[0].X || card.X+card.W > contentRight {
					v.failures = append(v.failures, name+": node card escaped the card content viewport")
					break
				}
			}
			for _, thumb := range thumbs {
				if thumb.X < contentRight && thumb.X+thumb.W > content[0].X || thumb.X+thumb.W > viewportRight {
					v.failures = append(v.failures, name+": scrollbar overlaps node cards or leaves its viewport")
					break
				}
			}
		}
	}
	if g.page == 2 {
		// These are the same rectangles used by the shell and card painter.
		d := subscriptionGrid(g.content, g.w)
		g.layoutSubscriptions(&d)
		v.recordGeometry(".prof-usage-card", d.usage)
		v.recordGeometry(".prof-plan-card", d.schedule)
		v.recordGeometry(".prof-list-card", d.list)
		v.recordGeometry(".prof-logs-card", d.records)
		v.recordGeometry("#profiles-list-host", subscriptionListHost(d.list))
		var cards, triggers, clips, details []rect
		for _, p := range g.subscriptionCards {
			cards = append(cards, p.box)
			triggers = append(triggers, rect{p.box.x + 1, p.box.y + 1, p.box.w - 2, p.collapsed - 2})
			clip := rect{}
			if p.box.h > p.collapsed {
				clip = rect{p.box.x + 1, p.box.y + p.collapsed - 1, p.box.w - 2, p.box.h - p.collapsed}
			}
			clips = append(clips, clip)
			if p.box.h > p.collapsed {
				details = append(details, rect{p.box.x + 1, p.box.y + p.collapsed - 1, p.box.w - 2, p.details})
			}
		}
		v.recordGeometry(".nr-card", cards...)
		v.recordGeometry(".nr-trigger", triggers...)
		v.recordGeometry(".nr-details-clip", clips...)
		v.recordGeometry(".nr-details-clip:not([hidden])>.nr-details", details...)
	} else if g.page == 0 {
		d := g.overview.layout
		v.recordGeometry(".hero-card", d.hero)
		v.recordGeometry(".speed-card-body", d.speed[:]...)
		v.recordGeometry(".mode-strip", d.mode)
		v.recordGeometry(".toggle-tile", d.toggle[:]...)
		v.recordGeometry(".bento-row-3>.lg-card", d.info[:]...)
		v.recordGeometry(".connection-orb", g.orbRect)
		v.recordGeometry(".bento-row-4>.lg-card", d.telemetry, d.groups)
	}
	// Freeze this frame's map: later draws must not mutate previous evidence.
	boxes := make(map[string][]geometryBox, len(v.geometryRects))
	for k, b := range v.geometryRects {
		boxes[k] = append([]geometryBox(nil), b...)
	}
	entry := map[string]any{"name": name, "page": g.page, "width": g.w, "height": g.h, "scale": g.scale, "state": g.view.State, "appearance": g.appearance, "layout": boxes}
	if g.page == 4 {
		entry["settingsCategory"] = sourceSettings()[g.settingsCategory].ID
		entry["settingItems"] = g.settingRows(g.settingsCategory)
	}
	v.geometryEvidence = append(v.geometryEvidence, entry)
	b, err := json.MarshalIndent(v.geometryEvidence, "", "  ")
	if err == nil {
		err = os.MkdirAll(g.options.CaptureDir, 0700)
	}
	if err == nil {
		err = os.WriteFile(filepath.Join(g.options.CaptureDir, "geometry.json"), b, 0600)
	}
	if err != nil {
		v.failures = append(v.failures, err.Error())
	}
}
