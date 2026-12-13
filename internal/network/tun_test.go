package network

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"rain/internal/platform"
)

func TestBoundedOutputKeepsCompleteCharacters(t *testing.T) {
	for _, tc := range []struct {
		name, input, want string
	}{
		{"trim", " \t启动失败\r\n", "启动失败"},
		{"exact", strings.Repeat("a", 1597) + "错", strings.Repeat("a", 1597) + "错"},
		{"chinese", strings.Repeat("a", 1599) + "错误", strings.Repeat("a", 1599)},
		{"four-byte", strings.Repeat("a", 1598) + "\U00020000", strings.Repeat("a", 1598)},
		{"malformed", "bad\xff\xfe:配置", "bad\ufffd:配置"},
		{"large", strings.Repeat("错", 1<<20), strings.Repeat("错", 533)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := boundedOutput([]byte(tc.input))
			if !utf8.ValidString(got) || len(got) > 1600 || got != tc.want {
				t.Fatalf("output bytes=%d valid=%v, expected %d complete bytes", len(got), utf8.ValidString(got), len(tc.want))
			}
		})
	}
}

func TestTUNBridgeKeepsNodeTransportAndExcludesItsOwnSockets(t *testing.T) {
	b, err := TUNConfig(TUNOptions{Binary: `C:\Rain\runtime\sing-box.exe`, KernelPath: `C:\Rain\runtime\xray.exe`, SOCKSPort: 17890, DNS: "https://1.1.1.1/dns-query"})
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err = json.Unmarshal(b, &cfg); err != nil {
		t.Fatal(err)
	}
	in := cfg["inbounds"].([]any)
	if len(in) != 1 || in[0].(map[string]any)["type"] != "tun" {
		t.Fatal("bridge must not open duplicate SOCKS/HTTP/API listeners")
	}
	out := cfg["outbounds"].([]any)[0].(map[string]any)
	if out["type"] != "socks" || out["server"] != "127.0.0.1" || out["server_port"] != float64(17890) {
		t.Fatal("not forwarding to current node session")
	}
	route := cfg["route"].(map[string]any)
	first := route["rules"].([]any)[0].(map[string]any)
	if first["outbound"] != "direct" || len(first["process_path"].([]any)) != 2 {
		t.Fatal("node transport can route back into itself")
	}
	if strings.Contains(string(b), "rule_set") {
		t.Fatal("bridge cannot require unrelated rule assets")
	}
}

func TestActualSingBoxAcceptsTUNBridgeWithoutChangingNetwork(t *testing.T) {
	binary := os.Getenv("RAIN_SINGBOX_TEST")
	if binary == "" {
		t.Skip("set RAIN_SINGBOX_TEST for actual config-only validation")
	}
	for _, dns := range []string{"223.5.5.5", "1.1.1.1:5353", "https://1.1.1.1/dns-query", "tls://dns.google", "tcp://1.1.1.1", "quic://1.1.1.1"} {
		t.Run(dns, func(t *testing.T) {
			b, err := TUNConfig(TUNOptions{Binary: binary, KernelPath: filepath.Join(filepath.Dir(binary), "xray.exe"), SOCKSPort: 17890, DNS: dns, NodeServer: "203.0.113.15", NodePort: 443})
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "bridge.json")
			if err = os.WriteFile(path, b, 0600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, binary, "check", "-c", path)
			platform.HideCommand(cmd)
			output, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("actual bridge config rejected: %v\n%s", err, output)
			}
		})
	}
}

func TestTUNServerFallbackAndRestartSafeDNS(t *testing.T) {
	b, err := TUNConfig(TUNOptions{Binary: `C:\Rain\sing-box.exe`, KernelPath: `C:\Rain\xray.exe`, SOCKSPort: 17890, NodeServer: "203.0.113.15", NodePort: 443})
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err = json.Unmarshal(b, &cfg); err != nil {
		t.Fatal(err)
	}
	rules := cfg["route"].(map[string]any)["rules"].([]any)
	fallback := rules[0].(map[string]any)
	if fallback["ip_cidr"].([]any)[0] != "203.0.113.15/32" || fallback["port"].([]any)[0] != float64(443) || fallback["outbound"] != "direct" {
		t.Fatal("missing precise transport loop fallback")
	}
	if strings.Contains(string(b), "fakeip") || strings.Contains(string(b), "cache_file") {
		t.Fatal("restart-unsafe or disk-unbounded DNS cache returned")
	}
	in := cfg["inbounds"].([]any)[0].(map[string]any)
	if got := in["route_exclude_address"].([]any); len(got) != 1 || got[0] != "203.0.113.15/32" {
		t.Fatal("transport must bypass its own TUN at the host-route layer")
	}
	if in["stack"] != "gvisor" || in["mtu"] != float64(1500) {
		t.Fatal("validated Windows stack changed")
	}
	dns := cfg["dns"].(map[string]any)
	servers := dns["servers"].([]any)
	remote := servers[len(servers)-1].(map[string]any)
	if remote["type"] != "https" || remote["detour"] != "proxy" {
		t.Fatal("public DNS is no longer encrypted through node")
	}
}

func TestTUNTransportExclusionsContainOnlyResolvedHosts(t *testing.T) {
	b, err := TUNConfig(TUNOptions{Binary: `C:\Rain\sing-box.exe`, KernelPath: `C:\Rain\xray.exe`, SOCKSPort: 17890, NodeServer: "node.example", ResolvedServers: []string{"203.0.113.15", "203.0.113.15", "2001:db8::15", "not-an-ip"}})
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err = json.Unmarshal(b, &cfg); err != nil {
		t.Fatal(err)
	}
	got := cfg["inbounds"].([]any)[0].(map[string]any)["route_exclude_address"].([]any)
	if len(got) != 2 || got[0] != "203.0.113.15/32" || got[1] != "2001:db8::15/128" {
		t.Fatalf("broad or duplicate bypass: %v", got)
	}
}
