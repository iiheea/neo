package neoimport

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"rain/internal/importer"
)

// Opt-in source audit reports only bounded, known error categories and query
// field presence; it never prints links, node names, server/key values or URLs.
func TestLiveSourceImportCompatibility(t *testing.T) {
	dir := os.Getenv("RAIN_IMPORT_AUDIT_DATA")
	if dir == "" {
		t.Skip("requires explicit read-only source audit")
	}
	b, err := readBounded(filepath.Join(dir, "state.json"), maxStateBytes)
	if err != nil {
		t.Fatal("cannot read source")
	}
	var state sourceState
	if json.Unmarshal(b, &state) != nil {
		t.Fatal("invalid source")
	}
	cache := map[string]string{}
	b, err = readBounded(filepath.Join(dir, "subscription-cache.json"), maxCacheBytes)
	if err != nil {
		t.Fatal("cannot read cache")
	}
	if json.Unmarshal(b, &cache) != nil {
		t.Fatal("invalid cache")
	}
	raw := append([]string(nil), state.ManualLinks...)
	for _, value := range cache {
		raw = append(raw, value)
	}
	errorsByCategory, fieldPresence := map[string]int{}, map[string]int{}
	for _, text := range raw {
		for level := 0; level < 2 && !strings.Contains(text, "://"); level++ {
			decoded, ok := decodeBase64(text)
			if !ok {
				break
			}
			text = decoded
		}
		for _, line := range strings.Split(strings.ReplaceAll(text, "\r", ""), "\n") {
			if !strings.Contains(line, "://") {
				continue
			}
			if _, err := importer.Parse(strings.TrimSpace(line), ""); err != nil {
				category := "other"
				for _, known := range []string{"含重复或尚未支持的参数", "flow 与传输或安全方式不匹配", "TLS 参数与节点安全方式不匹配", "传输方式与传输参数不匹配", "Hysteria2 传输或安全参数冲突", "Reality 参数与协议或安全方式不匹配", "证书校验", "混淆参数", "ALPN", "UUID", "端口", "链接格式"} {
					if strings.Contains(err.Error(), known) {
						category = known
						break
					}
				}
				errorsByCategory[category]++
				if u, e := url.Parse(strings.TrimSpace(line)); e == nil {
					q := u.Query()
					for _, key := range []string{"pcs", "quicSecurity"} {
						if q.Get(key) != "" {
							fieldPresence["nonempty:"+key]++
						}
					}
					if q.Get("quicSecurity") == "none" {
						fieldPresence["quicSecurity:default-none"]++
					}
					for key := range q {
						if regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,30}$`).MatchString(key) {
							fieldPresence["query-name:"+key]++
						}
					}
					for _, key := range strings.Fields("security type sni peer pbk sid fp host path serviceName flow allowInsecure insecure skip-cert-verify encryption headerType obfs obfs-password alpn mport pinSHA256") {
						if q.Has(key) {
							fieldPresence[key]++
						}
					}
				}
			}
		}
	}
	t.Logf("rejected categories=%v; rejected field presence=%v", errorsByCategory, fieldPresence)
	_, report, err := Read(dir)
	if err != nil {
		t.Fatal("source conversion failed")
	}
	if report.SkippedNodes != 0 || report.UnsupportedSubscriptions != 0 {
		t.Fatalf("unsupported count=%d full configurations=%d", report.SkippedNodes, report.UnsupportedSubscriptions)
	}
}
