package network

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"rain/internal/platform"
)

func TestChinaRuleSetFailureFallsBackWithoutLeakingFiles(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "geosite.dat"), chinaFixture(), 0600); err != nil {
		t.Fatal(err)
	}
	o := TUNOptions{Binary: filepath.Join(dir, "missing-compiler.exe"), KernelPath: filepath.Join(dir, "xray.exe"), SOCKSPort: 17890, BypassChina: true}
	var messages []string
	tun := NewTUN(dir, func(s string) { messages = append(messages, s) })
	// A compiler failure must remove any incomplete result before fallback.
	if err := os.WriteFile(filepath.Join(dir, "china-dns.srs"), []byte{1}, 0600); err != nil {
		t.Fatal(err)
	}
	got, err := tun.prepareConfig(context.Background(), dir, o)
	if err != nil {
		t.Fatal(err)
	}
	want, err := TUNConfig(o)
	if err != nil || string(got) != string(want) {
		t.Fatal("fallback lost complete inline semantics", err)
	}
	if len(messages) != 1 {
		t.Fatal("expected one useful fallback warning", len(messages))
	}
	for _, name := range []string{"china-dns-source.json", "china-dns.srs"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("compiler left a temporary file", name, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err = tun.prepareConfig(ctx, dir, o); !errors.Is(err, context.Canceled) {
		t.Fatal("cancel fell through to inline", err)
	}
	if len(messages) != 1 {
		t.Fatal("cancel generated misleading fallback warning")
	}
	// Bad/missing CN data is still a hard failure, never silently disabled.
	if err = os.Remove(filepath.Join(dir, "geosite.dat")); err != nil {
		t.Fatal(err)
	}
	if _, err = tun.prepareConfig(context.Background(), dir, o); err == nil {
		t.Fatal("missing CN rules silently accepted")
	}
}

func TestActualChinaRuleSetRoundTripAndAssetRefresh(t *testing.T) {
	binary := os.Getenv("RAIN_SINGBOX_TEST")
	if binary == "" {
		t.Skip("set RAIN_SINGBOX_TEST for local installed compiler regression")
	}
	dir := t.TempDir()
	asset := filepath.Join(dir, "geosite.dat")
	for _, suffix := range []string{"before.cn", "after.cn"} {
		data := geoCountry("CN", geoDomain(3, "EXACT.CN"), geoDomain(0, "keyword"), geoDomain(1, "^KeepCASE[0-9]+$"), geoDomain(2, suffix))
		if err := os.WriteFile(asset, data, 0600); err != nil {
			t.Fatal(err)
		}
		path, err := prepareChinaDNSRuleSet(context.Background(), dir, binary, filepath.Join(dir, "xray.exe"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err = os.Stat(filepath.Join(dir, "china-dns-source.json")); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("source was retained", err)
		}
		outputPath := filepath.Join(dir, "roundtrip.json")
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		cmd := exec.CommandContext(ctx, binary, "rule-set", "decompile", path, "--output", outputPath)
		platform.HideCommand(cmd)
		output, err := cmd.CombinedOutput()
		cancel()
		if err != nil {
			t.Fatalf("decompile: %v %s", err, output)
		}
		gotBytes, err := os.ReadFile(outputPath)
		if err != nil {
			t.Fatal(err)
		}
		var got struct {
			Version int
			Rules   []map[string]any
		}
		if err = json.Unmarshal(gotBytes, &got); err != nil {
			t.Fatal(err)
		}
		wantRule, err := chinaDNSRuleBytes(data)
		if err != nil {
			t.Fatal(err)
		}
		// Decode both through JSON to compare []string and []any identically.
		wantBytes, _ := json.Marshal(wantRule)
		var want map[string]any
		json.Unmarshal(wantBytes, &want)
		// The installed compiler normalizes single-value lists to strings and
		// writes the lowest compatible rule-set version when decompiling.
		for _, rule := range got.Rules {
			for key, value := range rule {
				if s, ok := value.(string); ok {
					rule[key] = []any{s}
				}
			}
		}
		if got.Version < 2 || got.Version > 3 || len(got.Rules) != 1 || !reflect.DeepEqual(got.Rules[0], want) {
			t.Fatalf("compiled CN rule changed types or retained stale asset: %s", gotBytes)
		}
	}
}
