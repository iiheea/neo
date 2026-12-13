//go:build windows

package network

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"rain/internal/platform"
	"testing"
	"time"
)

// Produces credential-free equivalent configs for a startup-only memory
// experiment. The inbound is strictly loopback, never a TUN or system proxy.
func TestPrepareChinaRuleMemoryComparison(t *testing.T) {
	dir, binary := os.Getenv("RAIN_CHINA_MEMORY_OUT"), os.Getenv("RAIN_SINGBOX_TEST")
	if dir == "" || binary == "" {
		t.Skip("explicit isolated memory experiment required")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	china, err := chinaDNSRule(filepath.Join(filepath.Dir(binary), "geosite.dat"))
	if err != nil {
		t.Fatal(err)
	}
	source, err := json.Marshal(map[string]any{"version": 3, "rules": []any{china}})
	if err != nil {
		t.Fatal(err)
	}
	sourcePath := filepath.Join(dir, "china-source.json")
	if err = os.WriteFile(sourcePath, source, 0600); err != nil {
		t.Fatal(err)
	}
	rulesPath := filepath.Join(dir, "china.srs")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "rule-set", "compile", sourcePath, "--output", rulesPath)
	platform.HideCommand(cmd)
	if output, e := cmd.CombinedOutput(); e != nil {
		t.Fatalf("compile: %v %s", e, output)
	}
	for _, name := range []string{"inline", "compiled"} {
		listener, e := net.Listen("tcp4", "127.0.0.1:0")
		if e != nil {
			t.Fatal(e)
		}
		port := listener.Addr().(*net.TCPAddr).Port
		listener.Close()
		b, e := TUNConfig(TUNOptions{Binary: binary, KernelPath: filepath.Join(filepath.Dir(binary), "xray.exe"), SOCKSPort: 17890, BypassChina: true})
		if e != nil {
			t.Fatal(e)
		}
		var cfg map[string]any
		if e = json.Unmarshal(b, &cfg); e != nil {
			t.Fatal(e)
		}
		cfg["inbounds"] = []any{map[string]any{"type": "mixed", "tag": "loopback-memory-fixture", "listen": "127.0.0.1", "listen_port": port}}
		route := cfg["route"].(map[string]any)
		route["auto_detect_interface"] = false
		if name == "compiled" {
			route["rule_set"] = []any{map[string]any{"type": "local", "tag": "rain-cn", "format": "binary", "path": rulesPath}}
			dns := cfg["dns"].(map[string]any)
			rules := dns["rules"].([]any)
			rules[1] = map[string]any{"rule_set": []string{"rain-cn"}, "server": "dns-direct"}
		}
		b, e = json.Marshal(cfg)
		if e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(filepath.Join(dir, name+".json"), b, 0600); e != nil {
			t.Fatal(e)
		}
	}
}
