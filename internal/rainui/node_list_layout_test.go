package rainui

import (
	"fmt"
	"rain/internal/client"
	"rain/internal/model"
	"testing"
)

func TestNodeGridScrollGutterNeverOverlapsCards(t *testing.T) {
	for _, view := range []rect{
		{x: 225, y: 180, w: 739, h: 610},
		{x: 225, y: 215, w: 660, h: 550},
		{x: 120, y: 200, w: 420, h: 500},
	} {
		content, viewport := nodeGridViewports(view)
		if content.x != viewport.x || content.y != viewport.y || content.h != viewport.h {
			t.Fatalf("card content moved outside its scroll viewport: content=%+v viewport=%+v", content, viewport)
		}
		if content.w != view.w-nodeScrollGutter {
			t.Fatalf("card content did not reserve the scrollbar gutter: content=%+v viewport=%+v", content, viewport)
		}
		for _, offset := range []float64{0, 2000} {
			thumb, visible := scrollThumb(viewport, viewport.h*3, offset)
			if !visible {
				t.Fatal("overflowing node content should show a scrollbar")
			}
			if content.x+content.w > thumb.x || thumb.x+thumb.w > viewport.x+viewport.w {
				t.Fatalf("scrollbar overlaps node cards or leaves the viewport: content=%+v thumb=%+v", content, thumb)
			}
		}
	}
}

func TestNodeListLayoutKeepsCurrentMeasurementsAndInvalidatesChanges(t *testing.T) {
	f, err := loadFonts()
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	g := &Game{fonts: f, fields: map[string]*editField{}, scale: 1, w: 1280, h: 800, page: 1}
	g.controller = client.New(t.TempDir(), true)
	defer g.controller.Close()
	g.view.State.Subscriptions = []model.Subscription{{ID: "a", Name: "Rain Tokyo"}, {ID: "b", Name: "Rain Europe"}}
	for i := range 64 {
		source := "a"
		if i%2 == 1 {
			source = "b"
		}
		g.view.Nodes = append(g.view.Nodes, model.Node{ID: fmt.Sprint(i), SubscriptionID: source, Name: fmt.Sprintf("长节点完整名字-very-long-fully-visible-name-东京-%d", i), Protocol: "vless"})
	}
	c := g.preparedNodeList()
	group := &c.groups[0].nodes[0]
	for _, scale := range []float64{1, 1.25, 2} {
		g.scale = scale
		for _, width := range []float64{330, 654, 900, 1450} {
			layout := g.preparedNodeList().prepareLayout(g, width)
			first := &layout[0].names[0][0]
			for frame := range 120 {
				g.clock += 1.0 / 60
				g.scroll[1] = float64(frame)
				next := g.preparedNodeList().prepareLayout(g, width)
				if &next[0].names[0][0] != first || &g.nodeList.groups[0].nodes[0] != group {
					t.Fatal("scroll or clock changed a measurement owned by an unchanged view")
				}
			}
			cols := max(1, int((width+6)/182))
			for i, item := range layout {
				if len(item.names) != len(c.groups[i].nodes) || len(item.rowHeights) != (len(item.names)+cols-1)/cols {
					t.Fatal("layout omitted a node or row")
				}
				for j, lines := range item.names {
					if item.rowHeights[j/cols] < 22+max(cssFloor(36.4), float64(len(lines))*17.5)+27 {
						t.Fatal("row does not contain its complete name")
					}
				}
			}
		}
	}
	assertRebuilt := func(change func()) {
		t.Helper()
		previous := &g.preparedNodeList().groups[0].nodes[0]
		change()
		if &g.preparedNodeList().groups[0].nodes[0] == previous {
			t.Fatal("changed view reused old grouping or measurements")
		}
	}
	assertRebuilt(func() { g.view.State.SelectedID = "1" })
	assertRebuilt(func() { g.view.PresentationRevision++ }) // probe publication
	assertRebuilt(func() {
		g.view.Nodes[0].Name = "edited"
		g.view.State.Subscriptions[0].Name = "renamed"
		g.view.Revision++
	})
	if g.nodeList.groups[0].nodes[0].Name != "edited" || g.nodeList.groups[0].name != "renamed" {
		t.Fatal("node or subscription rename stayed stale")
	}
	g.setField("nodeSearch", "edited")
	if got := g.preparedNodeList(); len(got.nodes) != 1 || got.nodes[0].ID != "0" {
		t.Fatal("search did not update")
	}
	g.setField("nodeSearch", "")
	g.nodeStatus = 1
	if len(g.preparedNodeList().nodes) != 0 {
		t.Fatal("untested nodes passed the successful-only filter")
	}
	g.nodeStatus = 0
	g.view.Nodes = g.view.Nodes[1:]
	if got := g.preparedNodeList(); len(got.nodes) != 63 || got.nodes[0].ID != "1" {
		t.Fatal("replacement source slice stayed stale")
	}
	g.setPage(4)
	if g.nodeList.valid || g.nodeList.nodes != nil || g.nodeList.groups != nil || g.nodeList.layouts != nil {
		t.Fatal("leaving the page retained the node layout")
	}
}
