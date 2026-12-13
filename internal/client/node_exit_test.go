package client

import (
	"context"
	"testing"
	"time"

	"rain/internal/model"
	"rain/internal/probe"
)

func awaitNodeExit(t *testing.T, c *Controller, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		c.Poll()
		if done() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("node exit operation did not finish")
}

func TestNodeExitScopeResultsAreImmutableAndCached(t *testing.T) {
	c := New(t.TempDir(), true)
	defer c.Close()
	c.check = false
	c.state.Nodes = healthNodes(t)
	c.state.Subscriptions = []model.Subscription{{ID: "one"}, {ID: "two"}}
	c.Filter("two")
	count := 0
	c.nodeExitProbe = func(_ context.Context, n model.Node, _ model.Settings, _ string) (probe.Exit, error) {
		if n.SubscriptionID != "two" {
			t.Error("tested node outside selected source")
		}
		count++
		return probe.Exit{IP: "1.1.1.1", Country: "AU"}, nil
	}
	ids := []string{c.state.Nodes[0].ID, c.state.Nodes[1].ID, "stale"}
	c.CheckNodeExits(ids)
	awaitNodeExit(t, c, func() bool { return c.nodeExits.cancel == nil })
	view := c.View()
	if len(view.NodeExits) != 1 || count != 1 || view.ExitDone != 1 {
		t.Fatal("wrong result set")
	}
	c.CheckNodeExits(ids)
	if c.nodeExits.cancel != nil || count != 1 {
		t.Fatal("fresh verified exit was queried again")
	}
	c.pruneNodeExits(model.Default())
	if len(view.NodeExits) != 1 || len(c.View().NodeExits) != 0 {
		t.Fatal("published result cache was mutated")
	}
}

func TestNodeExitCancelAndCloseWaitForCleanup(t *testing.T) {
	c := New(t.TempDir(), true)
	c.check = false
	c.state.Nodes = healthNodes(t)
	c.state.Subscriptions = []model.Subscription{{ID: "one"}, {ID: "two"}}
	entered, cleaning, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	c.nodeExitProbe = func(ctx context.Context, _ model.Node, _ model.Settings, _ string) (probe.Exit, error) {
		close(entered)
		<-ctx.Done()
		close(cleaning)
		<-release
		return probe.Exit{IP: "1.1.1.1"}, nil
	}
	c.CheckNodeExits([]string{c.state.Nodes[0].ID})
	awaitExitSignal(t, entered)
	returned := make(chan struct{})
	go func() { c.Close(); close(returned) }()
	awaitExitSignal(t, cleaning)
	select {
	case <-returned:
		t.Error("Close did not wait for node worker cleanup")
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	awaitExitSignal(t, returned)
	if len(c.nodeExits.results) != 0 {
		t.Fatal("canceled worker published a result")
	}
}
