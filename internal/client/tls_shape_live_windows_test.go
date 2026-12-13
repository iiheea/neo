//go:build windows

package client

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"rain/internal/kernel"
	"rain/internal/platform"
	"rain/internal/probe"
	"rain/internal/store"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Diagnostic only. The alternate curve list is never applied to production:
// compare TLS hello sizes without changing certificates, timeouts or routing.
func TestLiveTLSHelloShape(t *testing.T) {
	if os.Getenv("RAIN_TLS_SHAPE_LIVE") != "1" {
		t.Skip("explicit isolated TLS-shape diagnostic required")
	}
	formal, work := os.Getenv("RAIN_DATA_DIR"), os.Getenv("RAIN_CONTROLLER_WORK")
	rel, err := filepath.Rel(filepath.Join(formal, "checks"), work)
	if err != nil || formal == "" || work == "" || rel == "." || rel == ".." || filepath.IsAbs(rel) || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		t.Fatal("isolated checks directory required")
	}
	original, err := os.ReadFile(filepath.Join(formal, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256(original)
	state, err := store.Load(formal)
	if err != nil {
		t.Fatal(err)
	}
	if state.SelectedID == "" {
		t.Fatal("real selected node required")
	}
	state.Settings = state.Settings.Copy()
	state.Settings.KernelPath = filepath.Join(filepath.Dir(work), "runtime", "xray.exe")
	state.Settings.SystemProxy, state.Settings.TUN = false, false
	state.Settings.AutoStart, state.Settings.AutoUpdate = false, false
	for _, p := range []*int{&state.Settings.HTTPPort, &state.Settings.SOCKSPort} {
		l, e := net.Listen("tcp4", "127.0.0.1:0")
		if e != nil {
			t.Fatal(e)
		}
		*p = l.Addr().(*net.TCPAddr).Port
		l.Close()
	}
	if err = store.Save(work, state); err != nil {
		t.Fatal(err)
	}
	report := map[string]any{"diagnostic_completed": false, "certificate_validation": true, "production_tls_unchanged": true, "tun_or_system_proxy_used": false, "automatic_retries": false}
	defer func() {
		current, e := os.ReadFile(filepath.Join(formal, "state.json"))
		same := e == nil && sha256.Sum256(current) == hash
		report["formal_account_unchanged"] = same
		if !same {
			t.Error("formal account changed")
		}
		b, e := json.MarshalIndent(report, "", "  ")
		if e == nil {
			e = os.WriteFile(filepath.Join(work, "tls-shape.json"), b, 0600)
		}
		if e != nil {
			t.Error("protected diagnostic report failed")
		}
	}()
	c := New(work, false)
	defer func() {
		c.Close()
		var reader platform.MemoryReader
		after := reader.Read()
		report["resources_after_close"] = after
		if after.KernelProcesses != 0 {
			t.Error("owned core remains")
		}
	}()
	c.exitProbe = func(context.Context, int) (probe.Exit, error) { return probe.Exit{}, nil }
	c.Connect()
	for deadline := time.Now().Add(20 * time.Second); ; {
		c.Poll()
		if c.status.Phase == kernel.Running && !c.network.Busy {
			break
		}
		if time.Now().After(deadline) || (c.status.Phase == kernel.Idle && !c.network.Busy) {
			t.Fatal("isolated proxy did not become ready")
		}
		time.Sleep(20 * time.Millisecond)
	}
	route, ok := c.core.DiagnosticRoute()
	if !ok {
		t.Fatal("no committed proxy context")
	}
	targets := []string{"https://cp.cloudflare.com/generate_204", "https://www.gstatic.com/generate_204"}
	var requests []map[string]any
	all := true
	for round := range 3 {
		for turn := range 4 {
			compact := (round+turn)%2 == 1
			raw := turn >= 2
			port := state.Settings.HTTPPort
			if raw {
				port = route.HTTPPort
			}
			var hello atomic.Int64
			tr := &http.Transport{Proxy: http.ProxyURL(&url.URL{Scheme: "http", Host: fmt.Sprintf("127.0.0.1:%d", port)}), TLSHandshakeTimeout: 5 * time.Second, ResponseHeaderTimeout: 5 * time.Second, DisableKeepAlives: true, MaxResponseHeaderBytes: 8192}
			tr.DialContext = func(ctx context.Context, _, addr string) (net.Conn, error) {
				conn, e := (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "tcp4", addr)
				if e != nil {
					return nil, e
				}
				return &tlsHelloCountConn{Conn: conn, first: &hello}, nil
			}
			profile := "go-default"
			if compact {
				profile = "diagnostic-x25519"
				tr.TLSClientConfig = &tls.Config{CurvePreferences: []tls.CurveID{tls.X25519}}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, targets[(round+turn/2)%len(targets)], nil)
			start := time.Now()
			resp, e := (&http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
			item := map[string]any{"profile": profile, "round": round, "raw_core_http": raw, "target": req.URL.Host, "elapsed_ms": time.Since(start).Milliseconds(), "first_tls_write_bytes": hello.Load(), "passed": false}
			if e == nil {
				_, e = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
				resp.Body.Close()
				item["http"] = resp.StatusCode
				if resp.TLS != nil {
					item["tls_version"] = resp.TLS.Version
				}
				item["passed"] = e == nil && resp.StatusCode == 204
			}
			if e != nil {
				item["error"] = e.Error()
			}
			if item["passed"] != true {
				all = false
			}
			requests = append(requests, item)
			cancel()
			tr.CloseIdleConnections()
		}
	}
	report["requests"], report["all_requests_passed"], report["diagnostic_completed"] = requests, all, true
	if !all {
		t.Error("some TLS diagnostic requests failed; retained unchanged")
	}
}

type tlsHelloCountConn struct {
	net.Conn
	first *atomic.Int64
}

func (c *tlsHelloCountConn) Write(p []byte) (int, error) {
	if len(p) >= 5 && p[0] == 22 && p[1] == 3 {
		c.first.CompareAndSwap(0, int64(len(p)))
	}
	return c.Conn.Write(p)
}
