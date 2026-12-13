package rainui

import (
	"fmt"
	"rain/internal/client"
	"rain/internal/model"
	"testing"
)

func navigationCountFixture(t *testing.T) *Game {
	t.Helper()
	c := client.New(t.TempDir(), true)
	t.Cleanup(c.Close)
	s := model.Default()
	s.Subscriptions = []model.Subscription{{ID: "off", Name: "Off", Disabled: true}, {ID: "on", Name: "On"}}
	for i := range 58 {
		source := "off"
		if i < 3 {
			source = "on"
		}
		s.Nodes = append(s.Nodes, model.Node{Name: fmt.Sprintf("node-%d", i), Protocol: "socks", Server: "192.0.2.1", Port: 10000 + i, SubscriptionID: source})
	}
	if err := c.PreviewState(s); err != nil {
		t.Fatal(err)
	}
	return &Game{controller: c, view: c.View(), fields: map[string]*editField{}}
}

func TestNavigationNodeBadgeCountsEnabledCatalogInsteadOfSavedNodes(t *testing.T) {
	g := navigationCountFixture(t)
	if len(g.view.State.Nodes) != 58 || len(g.view.Nodes) != 3 {
		t.Fatal("fixture must preserve 58 saved nodes and publish three enabled nodes")
	}
	if got := g.navigationBadge(1); got != "3" {
		t.Fatalf("node badge=%s; expected 3 enabled nodes, not 58 saved nodes", got)
	}
	if got := g.navigationBadge(2); got != "2" {
		t.Fatalf("subscription badge=%s", got)
	}
	for _, page := range []int{0, 3, 4} {
		if g.navigationBadge(page) != "" {
			t.Fatal("unexpected navigation badge")
		}
	}
}

func TestNavigationNodeBadgeStaysGlobalAcrossGroupSearchAndStatusFilters(t *testing.T) {
	g := navigationCountFixture(t)
	for _, source := range []string{"", "on", "off", "manual", "missing"} {
		g.controller.Filter(source)
		g.view = g.controller.View()
		for _, status := range []int{0, 1, 2, 3} {
			g.nodeStatus = status
			if got := g.navigationBadge(1); got != "3" {
				t.Fatalf("source=%q status=%d badge=%s", source, status, got)
			}
		}
	}
	// Search edits never modify the controller catalog or navigation total.
	g.controller.Filter("on")
	g.view = g.controller.View()
	g.nodeStatus = 0
	g.setField("nodeSearch", "not-a-node")
	if len(g.visibleNodes()) != 0 || g.navigationBadge(1) != "3" {
		t.Fatal("search results leaked into global count")
	}
}

func TestNavigationNodeBadgeUpdatesOnEnableDisableAndKeepsSavedNodes(t *testing.T) {
	g := navigationCountFixture(t)
	for _, step := range []struct{ id, want string }{{"off", "58"}, {"on", "55"}, {"off", "0"}, {"on", "3"}} {
		g.controller.ToggleSubscription(step.id)
		g.view = g.controller.View()
		if got := g.navigationBadge(1); got != step.want {
			t.Fatalf("toggle %s badge=%s want=%s", step.id, got, step.want)
		}
		if len(g.view.State.Nodes) != 58 {
			t.Fatal("disabling a source deleted saved nodes")
		}
	}
}

func TestNavigationNodeBadgeCountsManualAndExcludesOrphanSources(t *testing.T) {
	c := client.New(t.TempDir(), true)
	defer c.Close()
	s := model.Default()
	s.Subscriptions = []model.Subscription{{ID: "off", Disabled: true}}
	for i, source := range []string{"", "missing", "off"} {
		s.Nodes = append(s.Nodes, model.Node{Name: source, Protocol: "socks", Server: "192.0.2.1", Port: 1080 + i, SubscriptionID: source})
	}
	if err := c.PreviewState(s); err != nil {
		t.Fatal(err)
	}
	g := &Game{controller: c, view: c.View()}
	if g.navigationBadge(1) != "1" {
		t.Fatal("manual/orphan source count incorrect")
	}
}
