package network

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"rain/internal/platform"
)

func geoBytes(field uint64, value []byte) []byte {
	b := binary.AppendUvarint(nil, field<<3|2)
	b = binary.AppendUvarint(b, uint64(len(value)))
	return append(b, value...)
}
func geoDomain(kind uint64, name string) []byte {
	b := binary.AppendUvarint(nil, 1<<3)
	b = binary.AppendUvarint(b, kind)
	return geoBytes(2, append(b, geoBytes(2, []byte(name))...))
}
func geoCountry(country string, domains ...[]byte) []byte {
	b := geoBytes(1, []byte(country))
	for _, domain := range domains {
		b = append(b, domain...)
	}
	return geoBytes(1, b)
}
func chinaFixture() []byte {
	return geoCountry("CN", geoDomain(2, "baidu.com"), geoDomain(3, "example.cn"))
}

func TestChinaDNSPortsAllDomainTypesWithoutLosingOrBroadeningRules(t *testing.T) {
	b := geoCountry("US", geoDomain(2, "foreign.example"))
	b = append(b, geoCountry("cn", geoDomain(3, "EXACT.CN"), geoDomain(0, "Keyword"), geoDomain(1, "^KeepCASE[0-9]+$"), geoDomain(2, "BAIDU.COM"), geoDomain(2, "baidu.com"))...)
	got, err := chinaDNSRuleBytes(b)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"domain": []string{"exact.cn"}, "domain_keyword": []string{"keyword"}, "domain_regex": []string{"^KeepCASE[0-9]+$"}, "domain_suffix": []string{"baidu.com"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("rule types changed: %#v", got)
	}
}

func TestChinaDNSRejectsMissingCorruptAndUnsupportedConditions(t *testing.T) {
	for name, data := range map[string][]byte{
		"missing": geoCountry("US", geoDomain(2, "foreign.example")),
		"empty":   geoCountry("CN"), "truncated": {10, 255},
		"bad-length": {10, 255, 255, 127}, "bad-wire": {15},
		"bad-varint": {128}, "zero-field": {0, 0},
		"unknown-type": geoCountry("CN", geoDomain(9, "example.cn")),
		"empty-domain": geoCountry("CN", geoDomain(2, "")),
		"invalid-utf8": geoCountry("CN", geoDomain(2, string([]byte{255}))),
		"too-long":     geoCountry("CN", geoDomain(2, strings.Repeat("a", 4097))),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := chinaDNSRuleBytes(data); err == nil {
				t.Fatal("unsafe or missing rules accepted")
			}
		})
	}
	if _, err := chinaDNSRule(filepath.Join(t.TempDir(), "missing.dat")); err == nil {
		t.Fatal("missing asset accepted")
	}
}

func TestChinaDNSRespectsCountryAfterDomainAndSkipsUnknownFields(t *testing.T) {
	entry := append(geoDomain(2, "example.cn"), geoBytes(1, []byte("CN"))...)
	entry = append(entry, 32, 1, 41, 0, 0, 0, 0, 0, 0, 0, 0, 53, 0, 0, 0, 0)
	if _, err := chinaDNSRuleBytes(geoBytes(1, entry)); err != nil {
		t.Fatal(err)
	}
}

func TestTUNChinaDNSFollowsModeSettingAndGuards(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "geosite.dat"), chinaFixture(), 0600); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"", "rule", "global", "direct"} {
		for _, bypass := range []bool{false, true} {
			for _, node := range []string{"", "node.example"} {
				o := TUNOptions{Binary: filepath.Join(dir, "sing-box.exe"), KernelPath: filepath.Join(dir, "xray.exe"), SOCKSPort: 17890, RoutingMode: mode, BypassChina: bypass, NodeServer: node}
				b, err := TUNConfig(o)
				if err != nil {
					t.Fatal(err)
				}
				var cfg map[string]any
				if err = json.Unmarshal(b, &cfg); err != nil {
					t.Fatal(err)
				}
				dns := cfg["dns"].(map[string]any)
				cnIndex, aaaaIndex, remoteIndex := -1, -1, -1
				for i, raw := range dns["rules"].([]any) {
					r := raw.(map[string]any)
					if r["query_type"] != nil {
						q := r["query_type"].([]any)
						if len(q) > 0 && q[0] == "AAAA" {
							aaaaIndex = i
							if r["action"] != "predefined" {
								t.Fatal("unusable IPv6 guard changed")
							}
						}
					}
					if r["domain"] != nil && r["domain"].([]any)[0] == "example.cn" {
						cnIndex = i
						if r["server"] != "dns-direct" {
							t.Fatal("CN DNS still remote")
						}
					}
					if r["server"] == "dns-remote" {
						remoteIndex = i
					}
				}
				wantCN := bypass && (mode == "" || mode == "rule")
				if (cnIndex >= 0) != wantCN {
					t.Fatalf("mode=%q bypass=%v CN index=%d", mode, bypass, cnIndex)
				}
				if wantCN && !(aaaaIndex < cnIndex && cnIndex < remoteIndex) {
					t.Fatal("CN DNS or IPv6 rule shadowed by catch-all")
				}
				if mode == "direct" {
					if dns["final"] != "dns-direct" || remoteIndex != -1 {
						t.Fatal("direct mode uses remote DNS")
					}
				} else if dns["final"] != "dns-remote" {
					t.Fatal("foreign DNS left encrypted proxy path")
				}
			}
		}
	}
	o := TUNOptions{Binary: filepath.Join(dir, "sing-box.exe"), KernelPath: filepath.Join(dir, "xray.exe"), SOCKSPort: 17890, RoutingMode: "unexpected"}
	if _, err := TUNConfig(o); err == nil {
		t.Fatal("invalid mode accepted")
	}
	o.RoutingMode = "rule"
	o.BypassChina = true
	if err := os.WriteFile(filepath.Join(dir, "geosite.dat"), []byte{10, 255}, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := TUNConfig(o); err == nil {
		t.Fatal("CN silently disabled on corrupt asset")
	}
	o.BypassChina = false
	if _, err := TUNConfig(o); err != nil {
		t.Fatal("disabled CN unnecessarily requires asset", err)
	}
}

func TestChinaDNSUsesUpdatedAssetRatherThanStaleSnapshot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "geosite.dat")
	for _, domain := range []string{"before.cn", "after.cn"} {
		if err := os.WriteFile(path, geoCountry("CN", geoDomain(2, domain)), 0600); err != nil {
			t.Fatal(err)
		}
		r, err := chinaDNSRule(path)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(r["domain_suffix"], []string{domain}) {
			t.Fatal("stale CN list after asset update")
		}
	}
}

func TestActualSingBoxAcceptsCompleteChinaDNSWithoutChangingNetwork(t *testing.T) {
	binaryPath := os.Getenv("RAIN_SINGBOX_TEST")
	if binaryPath == "" {
		t.Skip("set RAIN_SINGBOX_TEST for installed-asset configuration validation")
	}
	dir := filepath.Dir(binaryPath)
	r, err := chinaDNSRule(filepath.Join(dir, "geosite.dat"))
	if err != nil {
		t.Fatal(err)
	}
	total := 0
	for _, v := range r {
		total += len(v.([]string))
	}
	t.Logf("complete CN conditions=%d", total)
	if total < 100_000 {
		t.Fatal("installed CN rules unexpectedly truncated")
	}
	for _, dns := range []string{"223.5.5.5", "https://1.1.1.1/dns-query"} {
		b, e := TUNConfig(TUNOptions{Binary: binaryPath, KernelPath: filepath.Join(dir, "xray.exe"), SOCKSPort: 17890, DNS: dns, BypassChina: true})
		if e != nil {
			t.Fatal(e)
		}
		path := filepath.Join(t.TempDir(), "cn-config.json")
		if e = os.WriteFile(path, b, 0600); e != nil {
			t.Fatal(e)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		cmd := exec.CommandContext(ctx, binaryPath, "check", "-c", path)
		cmd.Dir = dir
		platform.HideCommand(cmd)
		out, e := cmd.CombinedOutput()
		cancel()
		if e != nil {
			t.Fatalf("actual CN DNS rejected: %v %s", e, out)
		}
	}
}

func FuzzChinaDNSRuleNeverPanics(f *testing.F) {
	f.Add(chinaFixture())
	f.Add([]byte{10, 255})
	f.Add(geoCountry("CN", geoDomain(1, "^x$")))
	f.Fuzz(func(t *testing.T, b []byte) {
		if len(b) > 1<<20 {
			t.Skip()
		}
		_, _ = chinaDNSRuleBytes(b)
	})
}
