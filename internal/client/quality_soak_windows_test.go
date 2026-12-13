//go:build windows

package client

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"rain/internal/kernel"
	"rain/internal/model"
	"rain/internal/probe"
	"rain/internal/store"
)

// A real, opt-in thirty-minute run. Credentials stay inside the isolated data
// directory; the report contains counts/timings only. No system proxy or TUN.
func TestQualityProxySoak(t *testing.T) {
	if os.Getenv("RAIN_QUALITY_SOAK") != "1" {
		t.Skip("explicit live test only")
	}
	formal, work := os.Getenv("RAIN_DATA_DIR"), os.Getenv("RAIN_SOAK_WORK")
	if formal == "" || work == "" || filepath.Clean(formal) == filepath.Clean(work) {
		t.Fatal("isolated paths required")
	}
	before, err := os.ReadFile(filepath.Join(formal, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(before)
	state, err := store.Load(formal)
	if err != nil {
		t.Fatal(err)
	}
	s := model.Default().Settings
	s.KernelPath = os.Getenv("RAIN_XRAY_TEST")
	ports := []net.Listener{}
	for range 2 {
		p, e := net.Listen("tcp4", "127.0.0.1:0")
		if e != nil {
			t.Fatal(e)
		}
		ports = append(ports, p)
	}
	s.SOCKSPort = ports[0].Addr().(*net.TCPAddr).Port
	s.HTTPPort = ports[1].Addr().(*net.TCPAddr).Port
	for _, p := range ports {
		p.Close()
	}
	core := kernel.New(work, func() {})
	core.EnableTelemetry(nil)
	defer core.Close()
	report := map[string]any{"passed": false, "started": time.Now(), "system_proxy_changed": false, "tun_changed": false}
	rows := []map[string]any{}
	save := func() {
		report["protocols"] = rows
		b, _ := json.MarshalIndent(report, "", "  ")
		os.WriteFile(filepath.Join(work, "proxy-soak-report.json"), b, 0600)
	}
	defer func() {
		after, e := os.ReadFile(filepath.Join(formal, "state.json"))
		same := e == nil && sha256.Sum256(after) == digest
		report["formal_unchanged"] = same
		if !same {
			t.Error("formal account changed")
		}
		report["ended"] = time.Now()
		if t.Failed() {
			report["passed"] = false
		}
		save()
	}()
	candidates := map[string][]model.Node{}
	order := []string{}
	for _, n := range state.Nodes {
		if !state.NodeEnabled(n) {
			continue
		}
		if _, ok := candidates[n.Protocol]; !ok {
			order = append(order, n.Protocol)
		}
		candidates[n.Protocol] = append(candidates[n.Protocol], n)
	}
	if len(order) == 0 {
		t.Fatal("no enabled nodes")
	}
	interval := 30 * time.Minute / time.Duration(len(order))
	start := time.Now()
	for _, protocol := range order {
		row := map[string]any{"protocol": protocol, "passed": false}
		rows = append(rows, row)
		save()
		connected := false
		for i, n := range candidates[protocol] {
			if i >= 5 {
				break
			}
			if e := core.Start(n, s); e != nil {
				continue
			}
			end := time.Now().Add(10 * time.Second)
			for time.Now().Before(end) {
				st, _, _ := core.SnapshotSince(0, nil)
				if st.Phase == kernel.Running {
					break
				}
				time.Sleep(25 * time.Millisecond)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			e := probe.CheckConnectivity(ctx, s.HTTPPort)
			cancel()
			if e == nil {
				connected = true
				break
			}
			core.Stop()
			time.Sleep(300 * time.Millisecond)
		}
		if !connected {
			t.Errorf("protocol %s failed actual requests", protocol)
			continue
		}
		requests, failures := 0, 0
		var maxLatency int64
		began := time.Now()
		end := began.Add(interval)
		for time.Now().Before(end) {
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			at := time.Now()
			e := probe.CheckConnectivity(ctx, s.HTTPPort)
			cancel()
			requests++
			if e != nil {
				failures++
			}
			maxLatency = max(maxLatency, time.Since(at).Milliseconds())
			row["requests"], row["failures"], row["max_request_ms"] = requests, failures, maxLatency
			row["elapsed_seconds"] = time.Since(began).Seconds()
			save()
			time.Sleep(3 * time.Second)
		}
		row["passed"] = failures == 0
		row["elapsed_seconds"] = time.Since(began).Seconds()
		if failures > 0 {
			t.Errorf("%s: %d/%d requests failed", protocol, failures, requests)
		}
		core.Stop()
		deadline := time.Now().Add(8 * time.Second)
		for time.Now().Before(deadline) {
			st, _, _ := core.SnapshotSince(0, nil)
			if st.Phase == kernel.Idle {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		save()
	}
	report["elapsed_seconds"] = time.Since(start).Seconds()
	report["passed"] = !t.Failed()
	save()
}
