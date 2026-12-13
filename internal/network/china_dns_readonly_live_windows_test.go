//go:build windows

package network

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"rain/internal/kernel"
	"rain/internal/store"
)

func TestReadOnlyForeignTransportConfigurationUnchanged(t *testing.T) {
	if os.Getenv("RAIN_DOMESTIC_CONFIG_COMPARE") != "1" {
		t.Skip("requires explicit real-account configuration comparison")
	}
	data, formalPath, reportPath := os.Getenv("RAIN_DATA_DIR"), os.Getenv("RAIN_FORMAL_XRAY_CONFIG"), os.Getenv("RAIN_LIVE_REPORT")
	for _, path := range []string{data, formalPath, reportPath} {
		if !filepath.IsAbs(path) {
			t.Fatal("absolute paths required")
		}
	}
	state, err := store.Load(data)
	if err != nil {
		t.Fatal("cannot load account for read-only comparison")
	}
	node, ok := state.Selected()
	if !ok {
		t.Fatal("selected node required")
	}
	b, err := kernel.ConfigWithOptions(node, state.Settings, kernel.OptionsFromSettings(state.Settings))
	if err != nil {
		t.Fatal("cannot build candidate configuration")
	}
	var candidate, formal map[string]any
	if err = json.Unmarshal(b, &candidate); err != nil {
		t.Fatal(err)
	}
	fb, err := os.ReadFile(formalPath)
	if err != nil {
		t.Fatal("cannot read formal configuration")
	}
	if err = json.Unmarshal(fb, &formal); err != nil {
		t.Fatal("cannot parse formal configuration")
	}
	proxy := func(cfg map[string]any) []byte {
		for _, raw := range cfg["outbounds"].([]any) {
			o := raw.(map[string]any)
			if o["tag"] == "proxy" {
				b, _ := json.Marshal(o)
				return b
			}
		}
		return nil
	}
	oldProxy, newProxy := proxy(formal), proxy(candidate)
	oldDNS, _ := json.Marshal(formal["dns"])
	newDNS, _ := json.Marshal(candidate["dns"])
	oldRouting, newRouting := formal["routing"].(map[string]any), candidate["routing"].(map[string]any)
	report := map[string]any{"proxy_transport_identical": len(oldProxy) > 0 && bytes.Equal(oldProxy, newProxy), "xray_dns_identical": bytes.Equal(oldDNS, newDNS), "domain_strategy_identical": oldRouting["domainStrategy"] == newRouting["domainStrategy"], "candidate_china_bypass": state.Settings.BypassChina}
	for k, v := range report {
		if v != true {
			t.Errorf("configuration comparison failed: %s", k)
		}
	}
	report["passed"] = !t.Failed()
	out, err := json.MarshalIndent(report, "", "  ")
	if err == nil {
		err = os.WriteFile(reportPath, out, 0600)
	}
	if err != nil {
		t.Fatal("cannot save safe comparison")
	}
}

// Opt-in, small-traffic diagnostic. The formal TUN and proxy stay untouched.
// Real credentials remain in the caller's isolated EFS directory; only public
// hostnames, status codes and times are written to the external report.
func TestReadOnlyDomesticDNSAndForwarding(t *testing.T) {
	if os.Getenv("RAIN_DOMESTIC_READONLY_LIVE") != "1" {
		t.Skip("requires explicit isolated real-account diagnostic")
	}
	data, work, reportPath := os.Getenv("RAIN_DATA_DIR"), os.Getenv("RAIN_LIVE_WORK_DIR"), os.Getenv("RAIN_LIVE_REPORT")
	binaryPath := os.Getenv("RAIN_SINGBOX_TEST")
	xray := os.Getenv("RAIN_XRAY_TEST")
	for _, path := range []string{data, work, reportPath, binaryPath, xray} {
		if !filepath.IsAbs(path) {
			t.Fatal("absolute paths required")
		}
	}
	if !strings.HasPrefix(strings.ToLower(filepath.Clean(work)), strings.ToLower(filepath.Join(data, "checks"))+string(filepath.Separator)) {
		t.Fatal("isolated work must be inside the account checks directory")
	}
	wp, err := windows.UTF16PtrFromString(work)
	if err != nil {
		t.Fatal(err)
	}
	attrs, err := windows.GetFileAttributes(wp)
	if err != nil || attrs&windows.FILE_ATTRIBUTE_ENCRYPTED == 0 {
		t.Fatal("isolated credential directory must be EFS encrypted")
	}
	before, err := os.ReadFile(filepath.Join(data, "state.json"))
	if err != nil {
		t.Fatal("cannot read formal account")
	}
	state, err := store.Load(data)
	if err != nil {
		t.Fatal("cannot decode formal account")
	}
	node, ok := state.Selected()
	if !ok || !state.NodeEnabled(node) {
		t.Fatal("selected enabled node required")
	}
	report := map[string]any{"passed": false, "protocol": node.Protocol, "formal_state_unchanged": false, "scope": "isolated DNS listener and local HTTP session; formal TUN unchanged"}
	defer func() {
		after, e := os.ReadFile(filepath.Join(data, "state.json"))
		unchanged := e == nil && sha256.Sum256(before) == sha256.Sum256(after)
		report["formal_state_unchanged"] = unchanged
		if !unchanged {
			t.Error("formal account changed during diagnostic")
		}
		report["passed"] = !t.Failed()
		b, e := json.MarshalIndent(report, "", "  ")
		if e == nil {
			e = os.WriteFile(reportPath, b, 0600)
		}
		if e != nil {
			t.Error("cannot save safe report")
		}
	}()
	s := state.Settings.Copy()
	s.KernelPath = xray
	s.SystemProxy = false
	s.TUN = false
	ports := []int{}
	for len(ports) < 2 {
		l, e := net.Listen("tcp4", "127.0.0.1:0")
		if e != nil {
			t.Fatal(e)
		}
		p := l.Addr().(*net.TCPAddr).Port
		l.Close()
		if len(ports) == 0 || p != ports[0] {
			ports = append(ports, p)
		}
	}
	s.SOCKSPort, s.HTTPPort = ports[0], ports[1]
	manager := kernel.New(work, func() {})
	defer manager.Close()
	if err = manager.StartWithOptions(node, s, kernel.OptionsFromSettings(s)); err != nil {
		t.Fatal(desktopSafeError(err, node))
	}
	ready := false
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); {
		status, _, _ := manager.SnapshotSince(0, nil)
		if status.Phase == kernel.Running {
			ready = true
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !ready {
		t.Fatal("isolated node session did not become ready")
	}
	dnsRows := []map[string]any{}
	for _, bypass := range []bool{false, true} {
		config, e := TUNConfig(TUNOptions{Binary: binaryPath, KernelPath: xray, SOCKSPort: s.SOCKSPort, DNS: s.DNS, RoutingMode: s.Route(), BypassChina: bypass})
		if e != nil {
			t.Fatal(e)
		}
		var cfg map[string]any
		if e = json.Unmarshal(config, &cfg); e != nil {
			t.Fatal(e)
		}
		address := startChinaDNSOnly(t, cfg, binaryPath)
		for _, host := range []string{"www.baidu.com", "www.bilibili.com", "www.jd.com", "www.google.com"} {
			start := time.Now()
			answer, e := chinaDNSExchange(address, host, 1, 5*time.Second)
			row := map[string]any{"host": host, "cn_dns_direct": bypass, "elapsed_ms": float64(time.Since(start).Microseconds()) / 1000}
			if e == nil {
				var counts map[string]any
				counts, e = desktopDNSWireCounts(chinaDNSQuestion(host, 1), answer)
				if e == nil {
					row["ipv4_count"] = counts["ipv4_count"]
				}
			}
			if e != nil {
				row["error"] = desktopSafeError(e, node)
				if bypass {
					t.Errorf("candidate public DNS failed for %s: %s", host, desktopSafeError(e, node))
				}
			}
			dnsRows = append(dnsRows, row)
		}
	}
	report["dns"] = dnsRows
	rows := []map[string]any{}
	for _, host := range []string{"www.baidu.com", "www.bilibili.com", "www.jd.com", "www.google.com", "www.wikipedia.org"} {
		formalStatus := 0
		for _, mode := range []string{"formal-http", "candidate-http"} {
			port := state.Settings.HTTPPort
			if mode == "candidate-http" {
				port = s.HTTPPort
			}
			proxyURL, _ := url.Parse("http://127.0.0.1:" + strconv.Itoa(port))
			tr := &http.Transport{Proxy: http.ProxyURL(proxyURL), DisableKeepAlives: true}
			client := &http.Client{Transport: tr, Timeout: 8 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			target := "https://" + host + "/"
			if host == "www.google.com" {
				target += "generate_204"
			}
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
			start := time.Now()
			resp, e := client.Do(req)
			row := map[string]any{"host": host, "mode": mode, "headers_ms": float64(time.Since(start).Microseconds()) / 1000}
			if e == nil {
				row["http"] = resp.StatusCode
				row["transport_ok"] = true
				row["site_accepted"] = resp.StatusCode >= 200 && resp.StatusCode < 400
				if mode == "formal-http" {
					formalStatus = resp.StatusCode
				}
				n, readErr := io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
				row["sampled_bytes"] = n
				resp.Body.Close()
				if readErr != nil {
					row["body_error"] = desktopSafeError(readErr, node)
				}
			} else {
				row["error"] = desktopSafeError(e, node)
			}
			cancel()
			tr.CloseIdleConnections()
			rows = append(rows, row)
			if mode == "candidate-http" {
				if e != nil {
					t.Errorf("candidate transport failed for %s", host)
				} else if resp.StatusCode < 200 || resp.StatusCode >= 400 {
					if host == "www.wikipedia.org" && resp.StatusCode == formalStatus {
						// Preserve this refusal as a limitation, not a successful
						// page fetch or a DNS/TLS transport failure.
						report["existing_site_refusal"] = map[string]any{"host": host, "http": resp.StatusCode, "same_on_formal_and_candidate": true}
						t.Logf("both versions received HTTP %d from %s; content availability not validated", resp.StatusCode, host)
					} else {
						t.Errorf("candidate site failed for %s: HTTP %d", host, resp.StatusCode)
					}
				}
			}
		}
	}
	report["requests"] = rows
}
