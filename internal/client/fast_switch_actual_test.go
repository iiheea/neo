package client

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"rain/internal/kernel"
	"rain/internal/model"
	"rain/internal/probe"
	"rain/internal/store"
)

func TestActualFastSwitchKeepsStreamAndRoutingRollback(t *testing.T) {
	exe := os.Getenv("RAIN_XRAY_TEST")
	if exe == "" {
		t.Skip("actual Xray required")
	}
	finish := make(chan struct{})
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/subscription" {
			fmt.Fprint(w, refreshNode)
			return
		}
		if r.URL.Path != "/stream" {
			w.WriteHeader(204)
			return
		}
		fmt.Fprintln(w, "before")
		w.(http.Flusher).Flush()
		select {
		case <-finish:
			fmt.Fprintln(w, "after")
		case <-r.Context().Done():
		}
	}))
	defer target.Close()
	port := target.Listener.Addr().(*net.TCPAddr).Port
	a, _ := actualHealthServer(t, exe, port)
	b, _ := actualHealthServer(t, exe, port)
	a.SubscriptionID = "one"
	a.Normalize()
	s := model.Default()
	s.Subscriptions = []model.Subscription{{ID: "one", Name: "live source", URL: target.URL + "/subscription"}}
	s.Nodes = []model.Node{a, b}
	s.SelectedID = a.ID
	s.Settings.KernelPath = exe
	s.Settings.HTTPPort, s.Settings.SOCKSPort = actualHealthPort(t), actualHealthPort(t)
	s.Settings.RoutingMode = "global"
	dir := t.TempDir()
	if e := store.Save(dir, s); e != nil {
		t.Fatal(e)
	}
	c := New(dir, false)
	defer c.Close()
	c.exitProbe = func(context.Context, int) (probe.Exit, error) { return probe.Exit{}, nil }
	request := actualHealthRequest(target.URL + "/check")
	c.switchIngressProbe = request
	await := func(label string, predicate func() bool) {
		t.Helper()
		deadline := time.Now().Add(20 * time.Second)
		for time.Now().Before(deadline) {
			c.Poll()
			c.tickHealth(time.Now())
			if predicate() {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("%s: phase=%v switch=%+v notice=%s", label, c.status.Phase, c.switching, c.noticeText)
	}
	c.Connect()
	await("connected", func() bool { return c.status.Phase == kernel.Running && !c.network.Busy })
	checkActualRelayUDP(t, s.Settings.SOCKSPort, port)
	proxy, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", s.Settings.HTTPPort))
	tr := &http.Transport{Proxy: http.ProxyURL(proxy), DisableKeepAlives: true}
	defer tr.CloseIdleConnections()
	hc := &http.Client{Transport: tr, Timeout: 20 * time.Second}
	resp, e := hc.Get(target.URL + "/stream")
	if e != nil {
		t.Fatal(e)
	}
	defer resp.Body.Close()
	reader := bufio.NewReader(resp.Body)
	line, e := reader.ReadString('\n')
	if e != nil || line != "before\n" {
		t.Fatal("initial stream", line, e)
	}
	c.Select(b.ID)
	await("fast switch", func() bool { return c.switching == nil && c.status.NodeID == b.ID })
	checkActualRelayUDP(t, s.Settings.SOCKSPort, port)
	if e = request(context.Background(), s.Settings.HTTPPort); e != nil {
		t.Fatal("new stream", e)
	}
	c.Select(a.ID)
	await("bounded slots", func() bool { return c.switching == nil })
	if c.state.SelectedID != b.ID || c.status.NodeID != b.ID {
		t.Fatal("busy retiring slot changed selection")
	}
	close(finish)
	line, e = reader.ReadString('\n')
	if e != nil || line != "after\n" {
		t.Fatal("old stream interrupted by switch", line, e)
	}
	resp.Body.Close()
	time.Sleep(3200 * time.Millisecond)
	c.Select(a.ID)
	await("retired slot reusable", func() bool { return c.switching == nil && c.status.NodeID == a.ID })
	if !c.SetRoutingMode("direct") {
		t.Fatal("routing change rejected", c.noticeText)
	}
	await("routing direct", func() bool { return c.switching == nil && c.status.Phase == kernel.Running })
	if c.state.Settings.RoutingMode != "direct" {
		t.Fatal("routing mode not saved")
	}
	var checks atomic.Int32
	c.switchIngressProbe = func(ctx context.Context, p int) error {
		if checks.Add(1) == 1 {
			return errors.New("controlled new routing failure")
		}
		return request(ctx, p)
	}
	if !c.SetRoutingMode("global") {
		t.Fatal("rollback scenario rejected")
	}
	await("routing rollback", func() bool { return c.switching == nil && c.status.Phase == kernel.Running })
	if checks.Load() != 2 || c.state.Settings.RoutingMode != "direct" {
		t.Fatal("failed routing did not restore and revalidate old mode")
	}
	saved, e := store.Load(dir)
	if e != nil || saved.Settings.RoutingMode != "direct" || saved.SelectedID != a.ID {
		t.Fatal("rollback not durable", e)
	}
	session := c.status.Since
	c.Update("one")
	awaitRefresh(t, c)
	c.Poll()
	connected, ok := c.View().ConnectionNode()
	if !ok || connected.ID != a.ID || c.status.NodeID != a.ID || !c.status.Since.Equal(session) {
		t.Fatal("catalog refresh changed the live session or its UI identity")
	}
	for _, n := range c.state.Nodes {
		if n.ID == a.ID {
			t.Fatal("stale active node retained in fresh catalog")
		}
	}
	if e = request(context.Background(), s.Settings.HTTPPort); e != nil {
		t.Fatal("refreshed active session", e)
	}
	entered := make(chan struct{})
	c.switchIngressProbe = func(ctx context.Context, _ int) error { close(entered); <-ctx.Done(); return ctx.Err() }
	c.Select(b.ID)
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("candidate never started")
	}
	c.Connect()
	await("cancelled fast switch disconnect", func() bool { return c.status.Phase == kernel.Idle && !c.ingressBusy() })
	for range 20 {
		c.Poll()
		c.tickHealth(time.Now())
		time.Sleep(5 * time.Millisecond)
	}
	if c.switching != nil || c.health.wantConnected || c.status.Phase != kernel.Idle {
		t.Fatal("cancelled fast switch revived session")
	}
	for _, p := range []int{s.Settings.HTTPPort, s.Settings.SOCKSPort} {
		l, e := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", p))
		if e != nil {
			t.Fatal("public port leaked", e)
		}
		l.Close()
	}
	entries, e := filepath.Glob(filepath.Join(dir, "relay-session-*"))
	if e != nil || len(entries) != 0 {
		t.Fatal("session resources leaked", entries, e)
	}
}
