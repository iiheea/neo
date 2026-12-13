package rainui

import (
	"rain/internal/client"
	"rain/internal/model"
	"testing"
)

func TestDisabledAndEmptySourcesNeverLeakIntoOverviewOrNodeSheet(t *testing.T) {
	f, err := loadFonts()
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	g := &Game{fonts: f, scale: 1.25, w: 1280, h: 800}
	g.controller = client.New(t.TempDir(), true)
	defer g.controller.Close()
	g.view.State = model.Default()
	g.view.State.Subscriptions = []model.Subscription{{ID: "a", Name: "A", Disabled: true}, {ID: "b", Name: "B"}, {ID: "empty", Name: "Empty"}}
	g.view.State.Nodes = []model.Node{{ID: "off", SubscriptionID: "a", Name: "disabled"}, {ID: "on", SubscriptionID: "b", Name: "enabled"}, {ID: "manual-node", Name: "manual"}, {ID: "orphan", SubscriptionID: "missing", Name: "orphan"}}
	sources := overviewNodeSources(g.view.State)
	if len(sources) != 2 || sources[0].ID != "b" || sources[1].ID != "manual" {
		t.Fatal("groups must match original usable catalog", sources)
	}
	for _, tc := range []struct {
		source string
		count  int
	}{{"", 2}, {"a", 0}, {"b", 1}, {"manual", 1}, {"empty", 0}, {"missing", 0}} {
		g.view.ModalID = tc.source
		l := g.prepareNodeSheetLayout()
		if len(l.items) != tc.count {
			t.Fatalf("source %q: got %d want %d", tc.source, len(l.items), tc.count)
		}
		for _, item := range l.items {
			if !g.view.State.NodeEnabled(item.node) {
				t.Fatal("disabled sheet node")
			}
		}
	}
	g.view.State.Subscriptions[0].Disabled = false
	g.view.Revision++
	g.view.ModalID = "a"
	if len(g.prepareNodeSheetLayout().items) != 1 || len(overviewNodeSources(g.view.State)) != 3 {
		t.Fatal("reenabling must restore both entry points")
	}
}
