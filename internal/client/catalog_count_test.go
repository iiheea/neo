package client

import (
	"rain/internal/model"
	"rain/internal/store"
	"testing"
)

func TestEnabledNodeCountIsCachedAndSurvivesSourceChangesAndReload(t *testing.T) {
	c := subscriptionFixture(t)
	c.ToggleSubscription("a")
	for _, source := range []string{"", "a", "b", "manual"} {
		c.Filter(source)
		v := c.View()
		if v.EnabledNodeCount != 1 {
			t.Fatalf("source=%q enabled=%d", source, v.EnabledNodeCount)
		}
		if got := testing.AllocsPerRun(100, func() { c.View() }); got != 0 {
			t.Fatalf("unchanged view allocated %g times", got)
		}
	}
	dir := t.TempDir()
	if err := store.Save(dir, c.View().State); err != nil {
		t.Fatal(err)
	}
	loaded := NewReadOnly(dir)
	defer loaded.Close()
	if v := loaded.View(); len(v.State.Nodes) != 2 || v.EnabledNodeCount != 1 {
		t.Fatal("reload changed catalog count or lost saved nodes")
	}
	c.ToggleSubscription("a")
	old := c.View()
	next := c.state
	next.Nodes = append(append([]model.Node(nil), next.Nodes...), model.Node{ID: "manual-count", Name: "manual", Protocol: "socks", Server: "192.0.2.3", Port: 1080})
	if !c.commit(next) || c.View().EnabledNodeCount != 3 || old.EnabledNodeCount != 2 {
		t.Fatal("catalog replacement failed to invalidate count or mutated old view")
	}
	next = c.state
	next.Nodes = nil
	if !c.commit(next) || c.View().EnabledNodeCount != 0 {
		t.Fatal("empty replacement retained stale count")
	}
}
