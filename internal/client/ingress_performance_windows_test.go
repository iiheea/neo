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
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"rain/internal/kernel"
	"rain/internal/platform"
	"rain/internal/probe"
	"rain/internal/store"
)

// Explicit opt-in, isolated account copies, bounded downloads and serialized
// network ownership. This compares ingress paths, not different node protocols
// or browser HTTP/3 against HTTP/2. No production account is written.
func TestLiveControllerIngressPerformance(t *testing.T) {
	if os.Getenv("RAIN_INGRESS_PERFORMANCE") != "1" {
		t.Skip("explicit same-node network performance diagnostic required")
	}
	formal, root := os.Getenv("RAIN_DATA_DIR"), os.Getenv("RAIN_CONTROLLER_WORK")
	if formal == "" || root == "" || filepath.Clean(formal) == filepath.Clean(root) {
		t.Fatal("isolated account required")
	}
	original, err := os.ReadFile(filepath.Join(formal, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	fingerprint := sha256.Sum256(original)
	source, err := store.Load(formal)
	if err != nil {
		t.Fatal(err)
	}
	if source.SelectedID == "" {
		t.Fatal("no real selected node")
	}
	requestBytes := 1 << 20
	if os.Getenv("RAIN_INGRESS_LARGER") == "1" {
		requestBytes = 2 << 20
	}
	report := map[string]any{"passed": false, "scope": "Same selected node, IPv4 HTTPS over TCP; not browser HTTP/3 or long-term throughput", "maximum_transfer_bytes": 16 * requestBytes, "bytes_per_request": requestBytes}
	var modes []map[string]any
	defer func() {
		current, e := os.ReadFile(filepath.Join(formal, "state.json"))
		report["formal_account_unchanged"] = e == nil && sha256.Sum256(current) == fingerprint
		if e != nil || sha256.Sum256(current) != fingerprint {
			t.Error("formal account changed")
		}
		report["modes"] = modes
		b, _ := json.MarshalIndent(report, "", "  ")
		if e := os.WriteFile(filepath.Join(root, "ingress-performance.json"), b, 0600); e != nil {
			t.Error(e)
		}
	}()
	// ABBA reduces drift from node/CDN load. Each path has cold and reused requests.
	for round, tun := range []bool{false, true, true, false} {
		func() {
			work := filepath.Join(root, fmt.Sprintf("mode-%d", round))
			if err := os.MkdirAll(work, 0700); err != nil {
				t.Fatal(err)
			}
			state := source
			state.Settings = source.Settings.Copy()
			state.Settings.KernelPath = filepath.Join(root, "runtime", "xray.exe")
			state.Settings.SystemProxy, state.Settings.TUN = false, tun
			state.Settings.AutoStart, state.Settings.AutoUpdate = false, false
			for _, target := range []*int{&state.Settings.HTTPPort, &state.Settings.SOCKSPort} {
				l, e := net.Listen("tcp4", "127.0.0.1:0")
				if e != nil {
					t.Fatal(e)
				}
				*target = l.Addr().(*net.TCPAddr).Port
				l.Close()
			}
			if err := store.Save(work, state); err != nil {
				t.Fatal(err)
			}
			c := New(work, false)
			closed := false
			mode := map[string]any{"round": round, "tun": tun}
			modes = append(modes, mode)
			stopResources := captureIngressResources()
			defer func() {
				if !closed {
					c.Close()
				}
				mode["resource_samples"] = stopResources()
				var reader platform.MemoryReader
				mode["resources_after_close"] = reader.Read()
			}()
			c.exitProbe = func(context.Context, int) (probe.Exit, error) { return probe.Exit{}, nil }
			started := time.Now()
			c.toggleConnect()
			for deadline := time.Now().Add(30 * time.Second); ; {
				c.Poll()
				if c.status.Phase == kernel.Running && !c.network.Busy {
					break
				}
				if time.Now().After(deadline) || (c.status.Phase == kernel.Idle && !c.network.Busy) {
					t.Fatal("isolated connection did not become ready", c.network.Error, c.noticeText)
				}
				time.Sleep(20 * time.Millisecond)
			}
			mode["startup_ms"] = time.Since(started).Milliseconds()
			if c.network.TUN != tun {
				t.Fatal("wrong measured ingress state")
			}
			route, ok := c.core.DiagnosticRoute()
			if !ok {
				t.Fatal("no committed Xray context")
			}
			mode["public_and_core_http_same"] = route.HTTPPort == state.Settings.HTTPPort
			rules, _ := filepath.Glob(filepath.Join(work, "tun-session-*", "china-dns.srs"))
			mode["compiled_china_rules"] = len(rules) > 0
			ports := []int{state.Settings.HTTPPort, route.HTTPPort}
			names := []string{"public-http-relay", "xray-http-direct"}
			if tun {
				ports = []int{state.Settings.HTTPPort, 0}
				names = []string{"xray-http-with-tun", "system-tun"}
			}
			clients := make([]*http.Client, 2)
			for i, p := range ports {
				tr := &http.Transport{Proxy: nil, ForceAttemptHTTP2: true, DisableCompression: true, MaxIdleConnsPerHost: 2, TLSHandshakeTimeout: 8 * time.Second, ResponseHeaderTimeout: 10 * time.Second,
					DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
						return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp4", addr)
					}}
				if p != 0 {
					tr.Proxy = http.ProxyURL(&url.URL{Scheme: "http", Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(p))})
				}
				defer tr.CloseIdleConnections()
				clients[i] = &http.Client{Transport: tr, Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
			}
			var requests []map[string]any
			for pass := range 2 {
				for _, i := range []int{pass % 2, 1 - pass%2} {
					item := measureIngressDownloadBytes(clients[i], names[i], pass, requestBytes)
					requests = append(requests, item)
					c.Poll()
				}
			}
			mode["requests"] = requests
			var reader platform.MemoryReader
			mode["memory"] = reader.Read()
			mode["controller_process"] = platform.UsageNow()
			for _, r := range requests {
				if r["passed"] != true {
					t.Error("bounded performance request failed; original failure retained", r["path"], r["error"])
				}
			}
			started = time.Now()
			c.Close()
			closed = true
			mode["close_ms"] = time.Since(started).Milliseconds()
			for _, name := range []string{"tun-lease.json", "system-proxy-lease.json"} {
				if _, e := os.Stat(filepath.Join(work, name)); !os.IsNotExist(e) {
					t.Error("lease remains", name, e)
				}
			}
			left, _ := filepath.Glob(filepath.Join(work, "*session-*"))
			mode["temporary_sessions_clear"] = len(left) == 0
			if len(left) != 0 {
				t.Error("temporary session remains")
			}
		}()
	}
	report["passed"] = !t.Failed()
}

func measureIngressDownload(client *http.Client, path string, pass int) map[string]any {
	return measureIngressDownloadBytes(client, path, pass, 1<<20)
}

// Sample registered child handles on an independent worker. No Process.Path
// lookup, global process-name summation, working-set trim or forced collection.
// A single owner reads each MemoryReader and publication waits for it to stop.
func captureIngressResources() func() []map[string]any {
	stop, done := make(chan struct{}), make(chan struct{})
	var once sync.Once
	var rows []map[string]any
	start := time.Now()
	go func() {
		defer close(done)
		var reader platform.MemoryReader
		tick := time.NewTicker(500 * time.Millisecond)
		defer tick.Stop()
		for {
			if len(rows) < 1200 {
				rows = append(rows, map[string]any{"seconds": time.Since(start).Seconds(), "memory": reader.Read(), "controller": platform.UsageNow()})
			}
			select {
			case <-stop:
				return
			case <-tick.C:
			}
		}
	}()
	return func() []map[string]any { once.Do(func() { close(stop) }); <-done; return rows }
}

func measureIngressDownloadBytes(client *http.Client, path string, pass, requestBytes int) map[string]any {
	start := time.Now()
	item := map[string]any{"path": path, "pass": pass, "passed": false}
	// Transport callbacks can finish after Do reports an error. Lock callback
	// state and publish detached snapshots even on failed TLS/DNS requests.
	var mu sync.Mutex
	var firstByte, tlsStart, tlsDone time.Duration
	var reused bool
	var negotiated string
	var events []map[string]any
	mark := func(stage, detail string) {
		if len(events) < 32 {
			events = append(events, map[string]any{"stage": stage, "ms": float64(time.Since(start)) / float64(time.Millisecond), "detail": detail})
		}
	}
	defer func() {
		mu.Lock()
		defer mu.Unlock()
		item["events"] = append([]map[string]any(nil), events...)
		item["connection_reused"], item["negotiated_protocol"] = reused, negotiated
		item["elapsed_ms"] = float64(time.Since(start)) / float64(time.Millisecond)
		item["first_byte_ms"] = float64(firstByte) / float64(time.Millisecond)
		if tlsStart != 0 && tlsDone >= tlsStart {
			item["tls_ms"] = float64(tlsDone-tlsStart) / float64(time.Millisecond)
		}
	}()
	trace := &httptrace.ClientTrace{
		DNSStart: func(i httptrace.DNSStartInfo) { mu.Lock(); defer mu.Unlock(); mark("dns_start", i.Host) },
		DNSDone: func(i httptrace.DNSDoneInfo) {
			mu.Lock()
			defer mu.Unlock()
			detail := fmt.Sprint(i.Addrs)
			if i.Err != nil {
				detail = i.Err.Error()
			}
			mark("dns_done", detail)
		},
		ConnectStart: func(network, addr string) { mu.Lock(); defer mu.Unlock(); mark("tcp_start", network+" "+addr) },
		ConnectDone: func(_, _ string, e error) {
			mu.Lock()
			defer mu.Unlock()
			detail := ""
			if e != nil {
				detail = e.Error()
			}
			mark("tcp_done", detail)
		},
		GotConn: func(i httptrace.GotConnInfo) {
			mu.Lock()
			defer mu.Unlock()
			reused = i.Reused
			mark("connected", fmt.Sprint(i.Reused))
		},
		TLSHandshakeStart: func() { mu.Lock(); defer mu.Unlock(); tlsStart = time.Since(start); mark("tls_start", "") },
		TLSHandshakeDone: func(s tls.ConnectionState, e error) {
			mu.Lock()
			defer mu.Unlock()
			tlsDone = time.Since(start)
			negotiated = s.NegotiatedProtocol
			detail := ""
			if e != nil {
				detail = e.Error()
			}
			mark("tls_done", detail)
		},
		GotFirstResponseByte: func() { mu.Lock(); defer mu.Unlock(); firstByte = time.Since(start); mark("first_byte", "") },
	}
	ctx, cancel := context.WithTimeout(httptrace.WithClientTrace(context.Background(), trace), 25*time.Second)
	defer cancel()
	endpoint := "https://speed.cloudflare.com/__down?bytes=" + strconv.Itoa(requestBytes) + "&rain-diagnostic=" + strconv.FormatInt(start.UnixNano(), 10)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		item["error"] = err.Error()
		return item
	}
	req.Header.Set("Cache-Control", "no-cache")
	response, err := client.Do(req)
	if err != nil {
		item["error"] = err.Error()
		return item
	}
	defer response.Body.Close()
	n, err := io.Copy(io.Discard, io.LimitReader(response.Body, int64(requestBytes)+1))
	elapsed := time.Since(start)
	item["http"], item["protocol"], item["bytes"] = response.StatusCode, response.Proto, n
	mu.Lock()
	defer mu.Unlock()
	if elapsed > firstByte {
		item["body_mbps"] = float64(n) * 8 / (elapsed - firstByte).Seconds() / 1e6
	}
	item["passed"] = err == nil && response.StatusCode == 200 && n == int64(requestBytes)
	if err != nil {
		item["error"] = err.Error()
	}
	return item
}
