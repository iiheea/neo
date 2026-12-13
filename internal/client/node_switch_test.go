package client

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"rain/internal/kernel"
	"rain/internal/model"
	"rain/internal/probe"
	"rain/internal/store"
)

func TestActualRunningNodeSelectionSwitchRollbackAndCancel(t *testing.T) {
	exe := os.Getenv("RAIN_XRAY_TEST")
	if exe == "" {
		t.Skip("actual Xray required")
	}
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	defer target.Close()
	port := target.Listener.Addr().(*net.TCPAddr).Port
	a, stopA := actualHealthServer(t, exe, port)
	b, _ := actualHealthServer(t, exe, port)
	a.SubscriptionID, b.SubscriptionID = "one", "two"
	a.Normalize()
	b.Normalize()
	s := model.Default()
	s.Nodes, s.Subscriptions = []model.Node{a, b}, []model.Subscription{{ID: "one"}, {ID: "two"}}
	s.SelectedID, s.Settings.KernelPath = a.ID, exe
	s.Settings.HTTPPort, s.Settings.SOCKSPort = actualHealthPort(t), actualHealthPort(t)
	s.Settings.RoutingMode = "global"
	dir := t.TempDir()
	if err := store.Save(dir, s); err != nil {
		t.Fatal(err)
	}
	c := New(dir, false)
	defer c.Close()
	c.exitProbe = func(context.Context, int) (probe.Exit, error) { return probe.Exit{}, nil }
	request := actualHealthRequest(target.URL)
	c.switchIngressProbe = request
	// This overrides the public destination only. Both candidate and final
	// checks still use real kernels, protocol handshakes and HTTP requests.
	c.switchProbe = func(ctx context.Context, n model.Node, settings model.Settings, work string) error {
		core := kernel.New(work, func() {})
		defer core.Close()
		settings.HTTPPort, settings.SOCKSPort = actualHealthPort(t), actualHealthPort(t)
		if err := core.Start(n, settings); err != nil {
			return err
		}
		deadline := time.NewTimer(8 * time.Second)
		defer deadline.Stop()
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		for {
			status, _ := core.Snapshot()
			if status.Phase == kernel.Running {
				return request(ctx, settings.HTTPPort)
			}
			if status.Phase == kernel.Idle {
				return errors.New("candidate did not start")
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-deadline.C:
				return errors.New("candidate timed out")
			case <-tick.C:
			}
		}
	}
	await := func(label string, predicate func() bool) {
		t.Helper()
		until := time.Now().Add(20 * time.Second)
		for time.Now().Before(until) {
			c.Poll()
			c.tickHealth(time.Now())
			if predicate() {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("%s: phase=%v switching=%+v notice=%s", label, c.status.Phase, c.switching, c.noticeText)
	}
	c.Connect()
	await("initial connection", func() bool { return c.status.Phase == kernel.Running && !c.network.Busy })
	c.Select(b.ID)
	if c.switching == nil || c.state.SelectedID != a.ID {
		t.Fatal("selection changed before target validation")
	}
	await("live selection", func() bool { return c.switching == nil && c.status.Phase == kernel.Running && c.status.NodeID == b.ID })
	if c.state.SelectedID != b.ID {
		t.Fatal("confirmed selection not saved")
	}
	if err := request(context.Background(), s.Settings.HTTPPort); err != nil {
		t.Fatal(err)
	}
	beforeSession := c.status.Since
	actualCandidateCheck := c.switchProbe
	c.switchProbe = func(context.Context, model.Node, model.Settings, string) error {
		return errors.New("controlled preflight failure")
	}
	c.Select(a.ID)
	await("failed preflight preserves session", func() bool { return c.switching == nil })
	if !c.status.Since.Equal(beforeSession) || c.state.SelectedID != b.ID {
		t.Fatal("failed preflight disrupted original session")
	}
	c.switchProbe = func(ctx context.Context, n model.Node, settings model.Settings, work string) error {
		err := actualCandidateCheck(ctx, n, settings, work)
		if err == nil {
			stopA()
		}
		return err
	}
	c.Select(a.ID)
	await("rollback after target becomes unavailable", func() bool { return c.switching == nil })
	if c.status.NodeID != b.ID || c.state.SelectedID != b.ID || c.status.Since.Equal(beforeSession) {
		t.Fatal("target failure did not restore original node")
	}
	if err := request(context.Background(), s.Settings.HTTPPort); err != nil {
		t.Fatal("restored request", err)
	}
	entered := make(chan struct{})
	c.switchProbe = func(ctx context.Context, _ model.Node, _ model.Settings, _ string) error {
		close(entered)
		<-ctx.Done()
		return ctx.Err()
	}
	c.Select(a.ID)
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("switch check never started")
	}
	c.Connect()
	await("cancel by disconnect", func() bool { return c.status.Phase == kernel.Idle && !c.ingressBusy() })
	for range 20 {
		c.Poll()
		c.tickHealth(time.Now())
		time.Sleep(5 * time.Millisecond)
	}
	if c.switching != nil || c.health.wantConnected || c.status.Phase != kernel.Idle {
		t.Fatal("cancelled switch revived the connection")
	}
	stored, err := store.Load(dir)
	if err != nil || stored.SelectedID != b.ID {
		t.Fatal("rollback selection not durable", err)
	}
}
