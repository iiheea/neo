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
	"net/http/httptrace"
	"net/url"
	"os"
	"os/exec"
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

// Both public targets use the selected proxy in either mode. Compare the
// ordinary rule/sniffing path to global routing; never change the source
// account, system proxy, TUN, certificates or production configuration.
func TestLiveRoutingSniffingComparison(t *testing.T) {
	if os.Getenv("RAIN_TLS_SHAPE_LIVE") != "1" {
		t.Skip("explicit isolated routing diagnostic required")
	}
	formal, base := os.Getenv("RAIN_DATA_DIR"), os.Getenv("RAIN_CONTROLLER_WORK")
	rel, err := filepath.Rel(filepath.Join(formal, "checks"), base)
	if err != nil || formal == "" || base == "" || rel == "." || rel == ".." || filepath.IsAbs(rel) || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		t.Fatal("isolated checks directory required")
	}
	original, err := os.ReadFile(filepath.Join(formal, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(original)
	source, err := store.Load(formal)
	if err != nil {
		t.Fatal(err)
	}
	if source.SelectedID == "" {
		t.Fatal("real selected node required")
	}
	if os.Getenv("RAIN_TLS_SHAPE_ALTERNATE") == "1" {
		selected, ok := source.Selected()
		if !ok {
			t.Fatal("selected node missing")
		}
		found := false
		for _, node := range source.Nodes {
			if node.ID != selected.ID && node.Server != selected.Server && source.NodeEnabled(node) && node.Protocol == selected.Protocol && node.Network == selected.Network && node.Security == selected.Security {
				source.SelectedID = node.ID
				found = true
				break
			}
		}
		if !found {
			t.Skip("no enabled alternate node with matching protocol, transport and security")
		}
	}
	report := map[string]any{"diagnostic_only": true, "automatic_retries": false, "production_tls_unchanged": true, "tun_or_system_proxy_used": false}
	modes := []map[string]any{}
	defer func() {
		current, e := os.ReadFile(filepath.Join(formal, "state.json"))
		same := e == nil && sha256.Sum256(current) == digest
		report["formal_account_unchanged"], report["modes"] = same, modes
		if !same {
			t.Error("formal account changed")
		}
		b, e := json.MarshalIndent(report, "", "  ")
		if e == nil {
			e = os.WriteFile(filepath.Join(base, "tls-routing.json"), b, 0600)
		}
		if e != nil {
			t.Error("could not save protected routing report")
		}
	}()
	for round, mode := range []string{"rule", "global", "global", "rule"} {
		compareClients := os.Getenv("RAIN_TLS_SHAPE_CLIENTS") == "1"
		if compareClients {
			mode = "global"
		}
		result := map[string]any{"round": round, "mode": mode}
		modes = append(modes, result)
		t.Run(fmt.Sprintf("%d-%s", round, mode), func(t *testing.T) {
			work := filepath.Join(base, fmt.Sprintf("mode-%d", round))
			state := source
			state.Settings = source.Settings.Copy()
			state.Settings.KernelPath = filepath.Join(filepath.Dir(base), "runtime", "xray.exe")
			state.Settings.SystemProxy, state.Settings.TUN = false, false
			state.Settings.AutoStart, state.Settings.AutoUpdate = false, false
			state.Settings.RoutingMode = mode
			for _, p := range []*int{&state.Settings.HTTPPort, &state.Settings.SOCKSPort} {
				l, e := net.Listen("tcp4", "127.0.0.1:0")
				if e != nil {
					t.Fatal(e)
				}
				*p = l.Addr().(*net.TCPAddr).Port
				l.Close()
			}
			if e := store.Save(work, state); e != nil {
				t.Fatal(e)
			}
			c := New(work, false)
			defer func() {
				c.Close()
				var r platform.MemoryReader
				after := r.Read()
				result["owned_cores_after_close"] = after.KernelProcesses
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
				t.Fatal("no committed core ingress")
			}
			requests := []map[string]any{}
			passed := 0
			for turn := range 4 {
				target := []string{"https://cp.cloudflare.com/generate_204", "https://www.gstatic.com/generate_204"}[(turn+round)%2]
				if compareClients {
					target = []string{"https://cp.cloudflare.com/generate_204", "https://www.gstatic.com/generate_204"}[(turn/2+round)%2]
					if (turn+round)%2 == 1 {
						ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
						cmd := exec.CommandContext(ctx, "curl.exe", "--silent", "--show-error", "--ipv4", "--proxy", fmt.Sprintf("http://127.0.0.1:%d", route.HTTPPort), "--noproxy", "", "--connect-timeout", "5", "--max-time", "10", "--output", "NUL", "--write-out", "%{http_code} %{time_connect} %{time_appconnect} %{time_starttransfer}", target)
						platform.HideCommand(cmd)
						start := time.Now()
						output, e := cmd.CombinedOutput()
						cancel()
						fields := strings.Fields(string(output))
						ok := e == nil && len(fields) == 4 && fields[0] == "204"
						item := map[string]any{"client": "Windows-curl-Schannel", "target": strings.TrimSuffix(strings.TrimPrefix(target, "https://"), "/generate_204"), "elapsed_ms": time.Since(start).Milliseconds(), "passed": ok, "curl_result": strings.TrimSpace(string(output))}
						if e != nil {
							item["error"] = e.Error()
						}
						if ok {
							passed++
						}
						requests = append(requests, item)
						continue
					}
				}
				var hello atomic.Int64
				tr := &http.Transport{Proxy: http.ProxyURL(&url.URL{Scheme: "http", Host: fmt.Sprintf("127.0.0.1:%d", route.HTTPPort)}), TLSHandshakeTimeout: 5 * time.Second, ResponseHeaderTimeout: 5 * time.Second, DisableKeepAlives: true, ForceAttemptHTTP2: true, MaxResponseHeaderBytes: 8192}
				tr.DialContext = func(ctx context.Context, _, addr string) (net.Conn, error) {
					conn, e := (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "tcp4", addr)
					if e != nil {
						return nil, e
					}
					return &tlsHelloCountConn{Conn: conn, first: &hello}, nil
				}
				start := time.Now()
				var tlsStart, tlsDone, firstByte atomic.Int64
				trace := &httptrace.ClientTrace{TLSHandshakeStart: func() { tlsStart.Store(time.Since(start).Nanoseconds()) }, TLSHandshakeDone: func(_ tls.ConnectionState, _ error) { tlsDone.Store(time.Since(start).Nanoseconds()) }, GotFirstResponseByte: func() { firstByte.Store(time.Since(start).Nanoseconds()) }}
				ctx, cancel := context.WithTimeout(httptrace.WithClientTrace(context.Background(), trace), 12*time.Second)
				req, e := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
				if e != nil {
					cancel()
					t.Fatal(e)
				}
				resp, e := (&http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
				item := map[string]any{"target": req.URL.Host, "elapsed_ms": time.Since(start).Milliseconds(), "first_tls_write_bytes": hello.Load(), "tls_start_ms": tlsStart.Load() / int64(time.Millisecond), "tls_done_ms": tlsDone.Load() / int64(time.Millisecond), "first_byte_ms": firstByte.Load() / int64(time.Millisecond), "passed": false}
				if e == nil {
					_, e = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
					resp.Body.Close()
					item["http"], item["http_protocol"] = resp.StatusCode, resp.Proto
					item["passed"] = e == nil && resp.StatusCode == 204
				}
				if e != nil {
					item["error"] = e.Error()
				}
				if item["passed"] == true {
					passed++
				}
				requests = append(requests, item)
				cancel()
				tr.CloseIdleConnections()
			}
			result["requests"], result["passed_requests"] = requests, passed
			if passed != len(requests) {
				t.Error("routing diagnostic retained failed HTTPS requests")
			}
		})
	}
}
