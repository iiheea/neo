package client

import (
	"rain/internal/kernel"
	"rain/internal/model"
	"rain/internal/store"
	"testing"
)

func TestDisabledSubscriptionStaysHiddenAfterSaveAndReload(t *testing.T) {
	c := subscriptionFixture(t)
	c.ToggleSubscription("a")
	dir := t.TempDir()
	if err := store.Save(dir, c.View().State); err != nil {
		t.Fatal(err)
	}
	reloaded := NewReadOnly(dir)
	defer reloaded.Close()
	if err := reloaded.LoadError(); err != nil {
		t.Fatal(err)
	}
	if len(reloaded.View().State.Nodes) != 2 {
		t.Fatal("saved disabled nodes were lost")
	}
	for _, source := range []string{"", "a", "b", "manual"} {
		reloaded.Filter(source)
		for _, n := range reloaded.View().Nodes {
			if n.SubscriptionID == "a" || !reloaded.View().State.NodeEnabled(n) {
				t.Fatal("reload revived disabled nodes")
			}
		}
	}
	reloaded.ToggleSubscription("a")
	reloaded.Filter("a")
	if len(reloaded.View().Nodes) != 1 {
		t.Fatal("saved node did not return on re-enable")
	}
}

func subscriptionFixture(t *testing.T) *Controller {
	t.Helper()
	c := New(t.TempDir(), true)
	t.Cleanup(c.Close)
	s := model.Default()
	s.Subscriptions = []model.Subscription{{ID: "a", Name: "A"}, {ID: "b", Name: "B"}}
	for i, id := range []string{"a", "b"} {
		n := model.Node{Name: id, SubscriptionID: id, Server: "192.0.2.1", Port: 443, Protocol: "vless", UUID: []string{"00000000-0000-4000-8000-000000000001", "00000000-0000-4000-8000-000000000002"}[i]}
		if err := n.Normalize(); err != nil {
			t.Fatal(err)
		}
		s.Nodes = append(s.Nodes, n)
	}
	if err := c.PreviewState(s); err != nil {
		t.Fatal(err)
	}
	c.Poll()
	return c
}

func TestPrimarySubscriptionChangesFilterWithoutLosingOthers(t *testing.T) {
	c := subscriptionFixture(t)
	c.SetPrimarySubscription("b")
	c.Poll()
	v := c.View()
	if v.State.PrimarySubscriptionID != "b" || v.Filter != "b" || len(v.Nodes) != 1 || v.Nodes[0].SubscriptionID != "b" {
		t.Fatal("primary and selected test group diverged")
	}
	if n, _ := v.State.Selected(); n.SubscriptionID != "b" {
		t.Fatal("idle selection did not follow primary")
	}
	if len(v.State.Nodes) != 2 {
		t.Fatal("switching primary lost nodes")
	}
}

func TestDisabledSubscriptionCannotBeSelectedOrUsed(t *testing.T) {
	c := subscriptionFixture(t)
	old := c.state.Nodes[0]
	c.ToggleSubscription("a")
	c.Poll()
	if !c.state.Subscriptions[0].Disabled || c.state.PrimarySubscriptionID != "b" {
		t.Fatal("disable did not repair primary")
	}
	c.Select(old.ID)
	if c.state.SelectedID == old.ID {
		t.Fatal("disabled node became selected")
	}
	c.SetPrimarySubscription("a")
	if c.state.PrimarySubscriptionID == "a" {
		t.Fatal("disabled subscription became primary")
	}
	c.ToggleSubscription("a")
	if c.state.Subscriptions[0].Disabled || len(c.state.Nodes) != 2 {
		t.Fatal("reenable lost nodes")
	}
}

func TestDisablingRunningSubscriptionKeepsState(t *testing.T) {
	c := subscriptionFixture(t)
	c.status = kernel.Status{Phase: kernel.Running, NodeID: c.state.SelectedID}
	c.ToggleSubscription("a")
	if c.state.Subscriptions[0].Disabled {
		t.Fatal("active subscription disabled during connection")
	}
}

func TestDisabledSubscriptionIsAbsentFromEveryPublishedNodeView(t *testing.T) {
	for _, source := range []string{"", "a", "b", "manual"} {
		t.Run("source-"+source, func(t *testing.T) {
			c := subscriptionFixture(t)
			manual := model.Node{ID: "manual-node", Name: "manual", Protocol: "socks", Server: "192.0.2.2", Port: 1080}
			next := c.state
			next.Nodes = append(append([]model.Node(nil), next.Nodes...), manual)
			if !c.commit(next) {
				t.Fatal("fixture commit failed")
			}
			c.Filter(source)
			before := append([]model.Node(nil), c.View().Nodes...)
			c.ToggleSubscription("a")
			for pass := 0; pass < 2; pass++ {
				v := c.View()
				for _, n := range v.Nodes {
					if !v.State.NodeEnabled(n) {
						t.Fatalf("disabled node %q remained visible", n.ID)
					}
				}
				want := 1
				if source == "" {
					want = 2
				}
				if source == "a" {
					want = 0
				}
				if len(v.Nodes) != want {
					t.Fatalf("visible=%d want=%d", len(v.Nodes), want)
				}
			}
			if len(c.state.Nodes) != 3 {
				t.Fatal("disabling removed stored nodes")
			}
			c.ToggleSubscription("a")
			if len(c.View().Nodes) != len(before) {
				t.Fatal("enabling did not restore the source")
			}
			c.ToggleSubscription("a")
			c.ToggleSubscription("b")
			c.Filter("")
			if got := c.View().Nodes; len(got) != 1 || got[0].ID != manual.ID {
				t.Fatal("all disabled must leave the manual node available")
			}
			c.Filter("a")
			if len(c.View().Nodes) != 0 {
				t.Fatal("switching back revived a disabled source")
			}
		})
	}
}
