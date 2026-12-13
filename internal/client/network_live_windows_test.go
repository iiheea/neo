//go:build windows

package client

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"rain/internal/kernel"
	"rain/internal/model"
	"rain/internal/network"
	"rain/internal/probe"
	"rain/internal/store"
)

// Opt-in and serialized with the network package live test by the supervisor.
func TestLiveControllerNetworkLifecycle(t *testing.T) {
	testLiveControllerNetworkLifecycle(t, 3)
}

// Independent coverage of disconnect and Close with real ingress still active.
// This does not replace failures from the full hot-switch scenario.
func TestLiveControllerCloseWhileIngressActive(t *testing.T) {
	testLiveControllerNetworkLifecycle(t, 0)
}

// One active-ingress Close, independently of hot-switch/reconnect coverage.
func TestLiveControllerActiveIngressClose(t *testing.T) {
	testLiveControllerNetworkLifecycle(t, -1)
}

func testLiveControllerNetworkLifecycle(t *testing.T, hotSwitchRounds int) {
	if os.Getenv("RAIN_CONTROLLER_INGRESS_LIVE") != "1" {
		t.Skip("explicit real network authorization required")
	}
	formal, work := os.Getenv("RAIN_DATA_DIR"), os.Getenv("RAIN_CONTROLLER_WORK")
	if formal == "" || work == "" || filepath.Clean(formal) == filepath.Clean(work) {
		t.Fatal("isolated paths required")
	}
	before, err := os.ReadFile(filepath.Join(formal, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	fingerprint := sha256.Sum256(before)
	source, err := store.Load(formal)
	if err != nil {
		t.Fatal(err)
	}
	state := model.Default()
	state.Nodes = source.Nodes
	state.Subscriptions = source.Subscriptions
	state.SelectedID = source.SelectedID
	if os.Getenv("RAIN_CONTROLLER_ALTERNATE_NODE") == "1" {
		found := false
		for _, node := range source.Nodes {
			if node.ID != source.SelectedID && source.NodeEnabled(node) && node.Protocol == "vless" {
				state.SelectedID, found = node.ID, true
				break
			}
		}
		if !found {
			t.Fatal("no enabled alternate VLESS node available for the isolated test")
		}
	}
	state.Settings.KernelPath = filepath.Join(work, "runtime", "xray.exe")
	a, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	b, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		a.Close()
		t.Fatal(err)
	}
	state.Settings.SOCKSPort = a.Addr().(*net.TCPAddr).Port
	state.Settings.HTTPPort = b.Addr().(*net.TCPAddr).Port
	a.Close()
	b.Close()
	state.Settings.SystemProxy = false
	state.Settings.TUN = false
	state.Settings.AutoStart = false
	state.Settings.AutoUpdate = false
	if err = store.Save(work, state); err != nil {
		t.Fatal(err)
	}
	c := New(work, false)
	closed := false
	defer func() {
		if !closed {
			c.Close()
		}
		latest, e := os.ReadFile(filepath.Join(formal, "state.json"))
		if e != nil || sha256.Sum256(latest) != fingerprint {
			t.Error("formal state changed")
		}
	}()
	// No location service dependency is needed to verify ingress ownership.
	c.exitProbe = func(context.Context, int) (probe.Exit, error) { return probe.Exit{}, nil }
	report := map[string]any{"passed": false, "formal_selected_node_used": state.SelectedID == source.SelectedID}
	transitions := []map[string]any{}
	defer func() {
		report["transitions"] = transitions
		bytes, _ := json.MarshalIndent(report, "", "  ")
		os.WriteFile(filepath.Join(work, "controller-network-report.json"), bytes, 0600)
	}()
	await := func(label string, predicate func() bool) {
		t.Helper()
		end := time.Now().Add(25 * time.Second)
		for time.Now().Before(end) {
			c.Poll()
			if predicate() {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("%s timed out: phase=%v network=%+v notice=%s", label, c.status.Phase, c.network, c.noticeText)
	}
	connect := func() {
		t.Helper()
		started := time.Now()
		c.toggleConnect()
		await("connect", func() bool { return c.status.Phase == kernel.Running && !c.network.Busy })
		transitions = append(transitions, map[string]any{"kind": "connect", "elapsed_ms": time.Since(started).Milliseconds()})
	}
	toggle := func(kind string, on bool) {
		t.Helper()
		started := time.Now()
		if !c.SetProxyMode(kind, on) {
			t.Fatalf("%s toggle rejected: %s", kind, c.noticeText)
		}
		await(kind, func() bool {
			if c.network.Busy {
				return false
			}
			matched := (kind == "system" && c.network.SystemProxy == on) || (kind == "tun" && c.network.TUN == on)
			if !matched {
				transitions = append(transitions, map[string]any{"kind": kind, "on": on, "passed": false, "elapsed_ms": time.Since(started).Milliseconds()})
				t.Fatalf("%s switch completed without the requested state; inspect encrypted kernel log", kind)
			}
			return true
		})
		transitions = append(transitions, map[string]any{"kind": kind, "on": on, "passed": true, "elapsed_ms": time.Since(started).Milliseconds()})
	}
	connect()
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	err = probe.CheckConnectivity(ctx, state.Settings.HTTPPort)
	cancel()
	if err != nil {
		if os.Getenv("RAIN_CONTROLLER_DNS_DIAGNOSTICS") == "1" {
			controllerProxyFailureTrace(t, report, state.Settings.HTTPPort)
		}
		t.Fatal("baseline", err)
	}
	for round := 0; round < hotSwitchRounds; round++ {
		toggle("system", true)
		actual, e := network.NewProxyLease(work).State(state.Settings.HTTPPort)
		if e != nil || !actual.Effective {
			t.Fatal("system state", e)
		}
		toggle("tun", true)
		if err := controllerDirect204(); err != nil {
			if os.Getenv("RAIN_CONTROLLER_DNS_DIAGNOSTICS") == "1" {
				controllerDNSDiagnostics(t, report)
			}
			t.Fatal("TUN traffic", err)
		}
		toggle("tun", false)
		toggle("system", false)
		t.Logf("controller hot switch round %d passed", round+1)
	}
	report["hot_switch_rounds"] = max(0, hotSwitchRounds)
	toggle("system", true)
	toggle("tun", true)
	if hotSwitchRounds >= 0 {
		c.toggleConnect()
		await("disconnect", func() bool {
			return c.status.Phase == kernel.Idle && !c.network.SystemProxy && !c.network.TUN && !c.network.Busy
		})
		for _, name := range []string{"tun-lease.json", "system-proxy-lease.json"} {
			if _, e := os.Stat(filepath.Join(work, name)); !os.IsNotExist(e) {
				t.Fatal("disconnect lease remains", name, e)
			}
		}
		report["disconnect_restored"] = true
		// Saved ingress intent remains enabled for the next explicit connection.
		connect()
		if !c.network.SystemProxy || !c.network.TUN {
			t.Fatal("saved ingress intent not applied")
		}
	} else {
		if err := controllerDirect204(); err != nil {
			controllerDNSDiagnostics(t, report)
			t.Fatal("active TUN traffic before Close", err)
		}
		report["active_tun_https_verified"] = true
	}
	report["active_ingress_before_close"] = c.network.SystemProxy && c.network.TUN && !c.network.Busy
	if gate := os.Getenv("RAIN_CONTROLLER_EXIT_GATE"); gate != "" {
		ready, _ := json.Marshal(map[string]any{"pid": os.Getpid(), "http_port": state.Settings.HTTPPort, "socks_port": state.Settings.SOCKSPort, "tun": c.network.TUN, "system_proxy": c.network.SystemProxy})
		if err := os.WriteFile(gate+".ready", ready, 0600); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(20 * time.Second)
		for {
			if _, err := os.Stat(gate + ".continue"); err == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("external active-TUN snapshot gate timed out")
			}
			c.Poll()
			time.Sleep(20 * time.Millisecond)
		}
	}
	started := time.Now()
	c.Close()
	closed = true
	report["close_ms"] = time.Since(started).Milliseconds()
	for _, name := range []string{"tun-lease.json", "system-proxy-lease.json"} {
		if _, e := os.Stat(filepath.Join(work, name)); !os.IsNotExist(e) {
			t.Fatal("Close lease remains", name, e)
		}
	}
	actual, e := network.NewProxyLease(work).State(state.Settings.HTTPPort)
	if e != nil || actual.Effective {
		t.Fatal("Close left system proxy", e)
	}
	report["close_restored"] = true
	report["passed"] = true
}

// Only used by explicitly requested live diagnostics after the assertion has
// already failed. A later successful lookup cannot turn that failure into a pass.
func controllerDNSDiagnostics(t *testing.T, report map[string]any) {
	t.Helper()
	results := []map[string]any{}
	for _, server := range []string{"system", "172.19.8.2:53", "1.1.1.1:53"} {
		resolver := net.DefaultResolver
		if server != "system" {
			resolver = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "udp4", server)
			}}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		started := time.Now()
		addresses, err := resolver.LookupIP(ctx, "ip4", "cp.cloudflare.com")
		cancel()
		item := map[string]any{"resolver": server, "answers": len(addresses), "elapsed_ms": time.Since(started).Milliseconds()}
		if err != nil {
			item["error"] = err.Error()
		}
		results = append(results, item)
		t.Logf("DNS diagnosis %s: answers=%d err=%v", server, len(addresses), err)
	}
	report["failure_dns_diagnostics"] = results
}

func controllerDirect204() error {
	tr := &http.Transport{Proxy: nil, DisableKeepAlives: true, TLSHandshakeTimeout: 8 * time.Second}
	defer tr.CloseIdleConnections()
	c := &http.Client{Transport: tr, Timeout: 15 * time.Second}
	resp, e := c.Get("https://cp.cloudflare.com/generate_204")
	if e != nil {
		return e
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != 204 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}
