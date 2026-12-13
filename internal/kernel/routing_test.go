package kernel

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"rain/internal/model"
	"rain/internal/platform"
)

func routingNode() model.Node { return model.Node{Protocol: "socks", Server: "127.0.0.1", Port: 19999} }

func TestStatsRetainsDirectAndChinaRouting(t *testing.T) {
	for _, mode := range []string{"rule", "global", "direct"} {
		b, err := ConfigWithOptions(routingNode(), model.Default().Settings, Options{Mode: mode, BypassChina: true, BypassPrivate: true})
		if err != nil {
			t.Fatal(err)
		}
		var before map[string]any
		json.Unmarshal(b, &before)
		b, err = withStats(b, 21881)
		if err != nil {
			t.Fatal(err)
		}
		var after map[string]any
		json.Unmarshal(b, &after)
		beforeRules := before["routing"].(map[string]any)["rules"].([]any)
		afterRules := after["routing"].(map[string]any)["rules"].([]any)
		if len(afterRules) != len(beforeRules)+1 {
			t.Fatal("stats replaced user routing")
		}
		first := afterRules[0].(map[string]any)
		if first["outboundTag"] != "api" {
			t.Fatal("direct catch-all intercepts stats API")
		}
	}
}

func TestActualXrayRoutingModeChangesRealForwarding(t *testing.T) {
	binary := os.Getenv("RAIN_XRAY_TEST")
	if binary == "" {
		t.Skip("set RAIN_XRAY_TEST for actual routing forwarding")
	}
	dest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "routing-live-ok") }))
	defer dest.Close()
	upstream, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer upstream.Close()
	var forwarded atomic.Int32
	go func() {
		for {
			c, e := upstream.Accept()
			if e != nil {
				return
			}
			go serveTestSOCKS(c, &forwarded)
		}
	}()
	for _, mode := range []string{"global", "direct", "rule"} {
		t.Run(mode, func(t *testing.T) {
			s := model.Default().Settings
			s.KernelPath = binary
			s.SOCKSPort, s.HTTPPort = freePorts(t)
			n := model.Node{Protocol: "socks", Server: "127.0.0.1", Port: upstream.Addr().(*net.TCPAddr).Port}
			m := New(t.TempDir(), func() {})
			m.EnableTelemetry(nil)
			defer m.Close()
			before := forwarded.Load()
			if err = m.StartWithOptions(n, s, Options{Mode: mode, BypassPrivate: true}); err != nil {
				t.Fatal(err)
			}
			await(t, m, Running)
			proxyURL, _ := url.Parse("http://127.0.0.1:" + itoa(s.HTTPPort))
			tr := &http.Transport{Proxy: http.ProxyURL(proxyURL)}
			defer tr.CloseIdleConnections()
			client := &http.Client{Transport: tr, Timeout: 3 * time.Second}
			resp, e := client.Get(dest.URL)
			if e != nil {
				t.Fatal(e)
			}
			body, e := io.ReadAll(resp.Body)
			resp.Body.Close()
			if e != nil || string(body) != "routing-live-ok" {
				t.Fatal("response failed", e)
			}
			delta := forwarded.Load() - before
			if mode == "global" && delta != 1 {
				t.Fatal("global did not use node", delta)
			}
			if mode != "global" && delta != 0 {
				t.Fatal("direct/private rule still used node", delta)
			}
			awaitTelemetry(t, m, func(v Telemetry) bool { return v.Traffic.Known })
			m.Stop()
			await(t, m, Idle)
		})
	}
}

func TestPureProbeConfigDoesNotInheritDirectMode(t *testing.T) {
	s := model.Default().Settings
	s.RoutingMode = "direct"
	s.BypassChina = true
	b, err := Config(routingNode(), s)
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	json.Unmarshal(b, &cfg)
	if _, ok := cfg["routing"]; ok {
		t.Fatal("node probe inherited direct routing")
	}
	if len(cfg["outbounds"].([]any)) != 1 {
		t.Fatal("node probe has a direct fallback")
	}
}

func TestActualXrayAcceptsRoutingAndDNS(t *testing.T) {
	binary := os.Getenv("RAIN_XRAY_TEST")
	if binary == "" {
		t.Skip("set RAIN_XRAY_TEST for actual config-only validation")
	}
	for _, dns := range []string{"223.5.5.5", "1.1.1.1:5353", "https://1.1.1.1/dns-query", "tls://1.1.1.1", "tcp://1.1.1.1", "quic://1.1.1.1"} {
		t.Run(dns, func(t *testing.T) {
			b, err := ConfigWithOptions(routingNode(), model.Default().Settings, Options{Mode: "rule", DNS: dns, BypassPrivate: true})
			if err != nil {
				t.Fatal(err)
			}
			b, err = withStats(b, 21881)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "routing.json")
			if err = os.WriteFile(path, b, 0600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(binary, "run", "-test", "-config", path)
			cmd.Dir = filepath.Dir(binary)
			platform.HideCommand(cmd)
			output, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("actual route config rejected: %v\n%s", err, output)
			}
		})
	}
}
