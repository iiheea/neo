package client

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"rain/internal/kernel"
	"rain/internal/model"
	"rain/internal/platform"
	"rain/internal/probe"
	"rain/internal/store"
)

func actualHealthPort(t *testing.T) int {
	t.Helper()
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}
func actualHealthServer(t *testing.T, exe string, targetPort int) (model.Node, func()) {
	t.Helper()
	n := model.Node{Name: "controlled failover", Protocol: "vless", Server: "127.0.0.1", Port: actualHealthPort(t), UUID: "00000000-0000-4000-8000-000000000042", Network: "tcp", Security: "none"}
	if e := n.Normalize(); e != nil {
		t.Fatal(e)
	}
	type obj = map[string]any
	cfg := obj{"log": obj{"loglevel": "error", "access": "none"}, "inbounds": []any{obj{"listen": "127.0.0.1", "port": n.Port, "protocol": "vless", "settings": obj{"clients": []any{obj{"id": n.UUID}}, "decryption": "none"}}}, "outbounds": []any{obj{"protocol": "freedom", "settings": obj{"finalRules": []any{obj{"action": "allow", "ip": []string{"127.0.0.1/32"}, "port": strconv.Itoa(targetPort)}}}}}}
	data, _ := json.Marshal(cfg)
	path := filepath.Join(t.TempDir(), "server.json")
	if e := os.WriteFile(path, data, 0600); e != nil {
		t.Fatal(e)
	}
	cmd := exec.Command(exe, "run", "-config", path)
	platform.HideCommand(cmd)
	if e := cmd.Start(); e != nil {
		t.Fatal(e)
	}
	release, e := platform.OwnProcess(cmd.Process.Pid)
	if e != nil {
		cmd.Process.Kill()
		cmd.Wait()
		t.Fatal(e)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var once sync.Once
	stop := func() { once.Do(func() { cmd.Process.Kill(); <-done; release() }) }
	t.Cleanup(stop)
	end := time.Now().Add(5 * time.Second)
	for {
		c, e := net.DialTimeout("tcp4", n.Address(), 20*time.Millisecond)
		if e == nil {
			c.Close()
			break
		}
		if time.Now().After(end) {
			t.Fatal("actual Xray server never listened")
		}
		time.Sleep(10 * time.Millisecond)
	}
	return n, stop
}
func actualHealthRequest(target string) func(context.Context, int) error {
	return func(ctx context.Context, port int) error {
		proxy, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", port))
		tr := &http.Transport{Proxy: http.ProxyURL(proxy), DisableKeepAlives: true}
		defer tr.CloseIdleConnections()
		c := &http.Client{Transport: tr, Timeout: 2 * time.Second}
		req, e := http.NewRequestWithContext(ctx, "GET", target, nil)
		if e != nil {
			return e
		}
		resp, e := c.Do(req)
		if e != nil {
			return e
		}
		defer resp.Body.Close()
		io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
		if resp.StatusCode != 204 {
			return fmt.Errorf("HTTP %d", resp.StatusCode)
		}
		return nil
	}
}
func TestActualXrayHealthFailoverAndManualOwnership(t *testing.T) {
	exe := os.Getenv("RAIN_XRAY_TEST")
	if exe == "" {
		t.Skip("actual Xray required")
	}
	var received atomic.Int64
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { received.Add(1); w.WriteHeader(204) }))
	defer target.Close()
	targetPort := target.Listener.Addr().(*net.TCPAddr).Port
	main, stopMain := actualHealthServer(t, exe, targetPort)
	backup, _ := actualHealthServer(t, exe, targetPort)
	main.SubscriptionID = "one"
	main.Normalize()
	backup.SubscriptionID = "two"
	backup.Normalize()
	manual := backup

	manual.Name = "manual choice"
	manual.SubscriptionID = "three"
	manual.Normalize()
	dir := t.TempDir()
	state := model.Default()
	state.Nodes = []model.Node{main, backup, manual}
	state.Subscriptions = []model.Subscription{{ID: "one"}, {ID: "two"}, {ID: "three"}}
	state.SelectedID = main.ID
	state.Settings.KernelPath = exe
	state.Settings.HTTPPort = actualHealthPort(t)
	state.Settings.SOCKSPort = actualHealthPort(t)
	state.Settings.RoutingMode = "global"
	state.Settings.BackupNodeIDs = []string{backup.ID}
	if e := store.Save(dir, state); e != nil {
		t.Fatal(e)
	}
	c := New(dir, false)
	defer c.Close()
	c.exitProbe = func(context.Context, int) (probe.Exit, error) { return probe.Exit{}, nil }
	check := actualHealthRequest(target.URL)
	c.health.check = check
	await := func(label string, p func() bool) {
		t.Helper()
		end := time.Now().Add(10 * time.Second)
		for time.Now().Before(end) {
			c.Poll()
			if p() {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("%s phase=%v pending=%s network=%+v", label, c.status.Phase, c.health.pending, c.network)
	}
	c.Connect()
	await("initial running", func() bool { return c.status.Phase == kernel.Running && !c.network.Busy })
	if e := check(context.Background(), state.Settings.HTTPPort); e != nil {
		t.Fatal("main real request", e)
	}
	stopMain()
	for attempt := 0; attempt < 2; attempt++ {
		c.health.next = time.Time{}
		c.health.lastSession = c.status.Since
		c.tickHealth(time.Now())
		await("real health result", func() bool { return c.health.cancel == nil })
		if attempt == 0 && (c.state.SelectedID != main.ID || c.health.pending != "" || c.health.failures != 1) {
			t.Fatalf("first failure switched prematurely: selected=%s pending=%s failures=%d phase=%v", c.state.SelectedID, c.health.pending, c.health.failures, c.status.Phase)
		}
	}
	await("main stopped for failover", func() bool { return c.status.Phase == kernel.Idle && !c.ingressBusy() })
	if c.health.pending != backup.ID {
		t.Fatal("wrong cross-subscription backup")
	}
	c.tickHealth(time.Now())
	await("backup connected", func() bool { return c.status.Phase == kernel.Running && !c.network.Busy })
	if c.state.SelectedID != backup.ID || c.status.NodeID != backup.ID {
		t.Fatal("backup identity incorrect")
	}
	if e := check(context.Background(), state.Settings.HTTPPort); e != nil {
		t.Fatal("backup real request", e)
	}
	if received.Load() < 2 {
		t.Fatal("requests never reached actual target")
	}
	t.Log("two real failed requests switched to cross-subscription backup; actual backup request passed")
	// Return to the now-dead main and leave its second real failure queued.
	// Disconnect before consuming it; it must not queue a backup later.
	c.Connect()
	await("stop before stale failure", func() bool { return c.status.Phase == kernel.Idle && !c.ingressBusy() })
	c.Select(main.ID)
	c.Connect()
	await("dead main session ready", func() bool { return c.status.Phase == kernel.Running && !c.network.Busy })
	c.health.next = time.Time{}
	c.health.lastSession = c.status.Since
	c.tickHealth(time.Now())
	await("prime actual stale failure", func() bool { return c.health.cancel == nil })
	if c.health.failures != 1 {
		t.Fatal("stale test did not record first actual failure")
	}
	c.health.next = time.Time{}
	c.health.lastSession = c.status.Since
	c.tickHealth(time.Now())
	end := time.Now().Add(5 * time.Second)
	for len(c.posted) == 0 && time.Now().Before(end) {
		time.Sleep(10 * time.Millisecond)
	}
	if len(c.posted) == 0 {
		t.Fatal("real stale health response never queued")
	}
	c.Connect()
	await("manual disconnect", func() bool { return c.status.Phase == kernel.Idle && !c.ingressBusy() })
	c.Select(manual.ID)
	c.Connect()
	await("manual session", func() bool { return c.status.Phase == kernel.Running && !c.network.Busy })
	if c.state.SelectedID != manual.ID || c.status.NodeID != manual.ID || c.health.failures != 0 {
		t.Fatal("old worker overwrote manual session")
	}
	if e := check(context.Background(), state.Settings.HTTPPort); e != nil {
		t.Fatal(e)
	}
	c.Connect()
	await("stop for pending race", func() bool { return c.status.Phase == kernel.Idle && !c.ingressBusy() })
	// Reproduce the interval after an automatic stop and before its next tick.
	c.health.wantConnected = true
	c.health.pending = backup.ID
	c.health.next = time.Time{}
	c.Select(main.ID)
	c.tickHealth(time.Now())
	c.Poll()
	if c.health.pending != "" || c.health.wantConnected || c.state.SelectedID != main.ID || c.status.Phase != kernel.Idle {
		t.Fatal("queued backup overrode manual selection")
	}
	t.Log("cancelled/queued old response and pending failover cannot replace manual choice")
	// Exactly five cross-subscription backups persist; a sixth is rejected.
	s := c.state
	ids := []string{}
	for i := 0; i < 6; i++ {
		n := backup
		n.SubscriptionID = fmt.Sprintf("subscription-%d", i)
		n.Normalize()
		s.Nodes = append(s.Nodes, n)
		s.Subscriptions = append(s.Subscriptions, model.Subscription{ID: n.SubscriptionID})
		ids = append(ids, n.ID)
	}
	if !c.commit(s) {
		t.Fatal("test identities failed to save")
	}
	if !c.SaveBackups(ids[:5]) {
		t.Fatal("five cross-subscription backups rejected")
	}
	if c.SaveBackups(ids) {
		t.Fatal("sixth backup accepted")
	}
	loaded, e := store.Load(dir)
	if e != nil || len(loaded.Settings.BackupNodeIDs) != 5 {
		t.Fatal("backup cap lost", e)
	}
	t.Log("five cross-subscription backups retained; sixth rejected without changing saved settings")
}
