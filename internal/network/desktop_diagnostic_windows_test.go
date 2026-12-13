//go:build windows

package network

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"rain/internal/kernel"
	"rain/internal/model"
	"rain/internal/store"
)

const desktopDNSHost = "cp.cloudflare.com"

// The supervisor runs this opt-in diagnostic serially from the real desktop.
// A failed request is never retried or replaced by another node. Continue the
// current round to collect independent evidence, restore ingress, then stop.
func TestLiveDesktopDNSPaths(t *testing.T) {
	if os.Getenv("RAIN_DESKTOP_DNS_LIVE") != "1" {
		t.Skip("requires explicit RAIN_DESKTOP_DNS_LIVE=1 authorization")
	}
	data, work := os.Getenv("RAIN_DATA_DIR"), os.Getenv("RAIN_LIVE_WORK_DIR")
	reportPath := os.Getenv("RAIN_LIVE_REPORT")
	xray, singbox := os.Getenv("RAIN_XRAY_TEST"), os.Getenv("RAIN_SINGBOX_TEST")
	for _, path := range []string{data, work, reportPath, xray, singbox} {
		if !filepath.IsAbs(path) {
			t.Fatal("absolute data, work, report and kernel paths are required")
		}
	}
	if strings.EqualFold(filepath.Clean(data), filepath.Clean(work)) || !Elevated() {
		t.Fatal("an isolated work directory and administrator privileges are required")
	}
	wp, err := windows.UTF16PtrFromString(work)
	if err != nil {
		t.Fatal("invalid isolated work path")
	}
	attrs, err := windows.GetFileAttributes(wp)
	if err != nil || attrs&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || attrs&windows.FILE_ATTRIBUTE_ENCRYPTED == 0 {
		t.Fatal("prepare an EFS-encrypted isolated work directory first")
	}
	for _, path := range []string{tunLeasePath(work), filepath.Join(work, "system-proxy-lease.json")} {
		if _, e := os.Stat(path); !errors.Is(e, os.ErrNotExist) {
			t.Fatal("isolated work must not contain an existing ingress lease")
		}
	}
	rounds := 3
	if value := os.Getenv("RAIN_DESKTOP_DNS_ROUNDS"); value != "" {
		rounds, err = strconv.Atoi(value)
		if err != nil || rounds < 1 || rounds > 3 {
			t.Fatal("RAIN_DESKTOP_DNS_ROUNDS must be between 1 and 3")
		}
	}
	before, err := os.ReadFile(filepath.Join(data, "state.json"))
	if err != nil {
		t.Fatal("cannot read formal account file")
	}
	stateHash := sha256.Sum256(before)
	state, err := store.Load(data)
	if err != nil {
		t.Fatal("cannot load formal account file")
	}
	node, ok := state.Selected()
	if !ok || !state.NodeEnabled(node) {
		t.Fatal("the formally selected node must exist and be enabled")
	}
	backend := newProxyBackend()
	original, err := backend.read()
	if err != nil {
		t.Fatal("cannot snapshot the original system proxy")
	}
	proxyJSON, _ := json.Marshal(original)
	proxyHash := sha256.Sum256(proxyJSON)
	report := map[string]any{
		"passed": false, "state_sha256": hex.EncodeToString(stateHash[:]),
		"proxy_baseline_sha256": hex.EncodeToString(proxyHash[:]),
		"protocol":              node.Protocol, "round_limit": rounds,
		"resolver_environment": desktopResolverEnvironment(),
		"selected_node_only":   true, "automatic_request_retries": false,
	}
	defer func() {
		if t.Failed() {
			report["passed"] = false
		}
		b, e := json.MarshalIndent(report, "", "  ")
		if e == nil {
			e = os.WriteFile(reportPath, b, 0600)
		}
		if e != nil {
			t.Error("cannot write diagnostic report")
		}
	}()
	var logMu sync.Mutex
	logs := []string{}
	tun := NewTUN(work, func(line string) {
		logMu.Lock()
		defer logMu.Unlock()
		if len(logs) == 600 {
			copy(logs, logs[1:])
			logs = logs[:599]
		}
		logs = append(logs, line)
	})
	lease := NewProxyLease(work)
	core := kernel.New(work, func() {})
	core.EnableTelemetry(nil)
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if e := tun.Stop(ctx); e != nil {
			t.Error("final TUN cleanup failed")
		}
		if e := lease.Disable(); e != nil {
			t.Error("final system proxy cleanup failed")
		}
		core.Close()
		after, e := backend.read()
		report["final_proxy_restored"] = e == nil && reflect.DeepEqual(original, after)
		if report["final_proxy_restored"] != true {
			t.Error("the original system proxy was not restored exactly")
		}
		latest, e := os.ReadFile(filepath.Join(data, "state.json"))
		report["formal_state_unchanged"] = e == nil && sha256.Sum256(latest) == stateHash
		if report["formal_state_unchanged"] != true {
			t.Error("the formal account file changed")
		}
		exists, e := adapterExists(tunAdapterName(work))
		report["final_adapter_absent"] = e == nil && !exists
		if report["final_adapter_absent"] != true {
			t.Error("owned TUN adapter survived cleanup")
		}
		leasesAbsent := true
		for _, path := range []string{tunLeasePath(work), filepath.Join(work, "system-proxy-lease.json")} {
			if _, e := os.Stat(path); !errors.Is(e, os.ErrNotExist) {
				leasesAbsent = false
			}
		}
		report["final_leases_absent"] = leasesAbsent
		if !leasesAbsent {
			t.Error("ingress lease survived cleanup")
		}
		logMu.Lock()
		e = os.WriteFile(filepath.Join(work, "desktop-dns-debug.log"), []byte(strings.Join(logs, "\n")), 0600)
		report["debug_log_lines"] = len(logs)
		logMu.Unlock()
		if e != nil {
			t.Error("cannot preserve bounded encrypted debug log")
		}
	}()

	s := model.Default().Settings
	s.KernelPath, s.RoutingMode = xray, "global"
	s.SOCKSPort, s.HTTPPort = liveFreePorts(t)
	// Start exactly the selected transport once, with no candidate fallback.
	started := time.Now()
	err = core.Start(node, s)
	if err == nil {
		err = liveAwaitCore(core, kernel.Running, 8*time.Second)
	}
	report["core_start_ms"] = time.Since(started).Milliseconds()
	report["core_started"] = err == nil
	if err != nil {
		t.Fatal("the selected node core did not start; see encrypted work logs")
	}

	results := []map[string]any{}
	allPassed := true
	for round := 1; round <= rounds; round++ {
		result := map[string]any{"round": round, "passed": false}
		results = append(results, result)
		report["rounds"] = results
		steps := []map[string]any{}
		roundPassed := true
		run := func(name string, f func() (map[string]any, error)) bool {
			start := time.Now()
			detail, e := f()
			if detail == nil {
				detail = map[string]any{}
			}
			detail["name"], detail["elapsed_ms"], detail["passed"] = name, time.Since(start).Milliseconds(), e == nil
			if e != nil {
				detail["error"] = desktopSafeError(e, node)
				roundPassed = false
			}
			steps = append(steps, detail)
			result["steps"] = steps
			return e == nil
		}
		proxyEnabled := run("system_proxy_enable", func() (map[string]any, error) {
			if e := lease.Enable(s.HTTPPort); e != nil {
				return nil, e
			}
			actual, e := lease.State(s.HTTPPort)
			if e == nil && !actual.Effective {
				e = fmt.Errorf("system proxy did not become effective")
			}
			return map[string]any{"effective": actual.Effective}, e
		})
		baseline := run("before_tun_proxy_https204", func() (map[string]any, error) {
			return nil, explicit204("https://"+desktopDNSHost+"/generate_204", s.HTTPPort)
		})
		for _, upstream := range []string{"8.8.8.8", "1.1.1.1"} {
			run("before_tun_proxy_doh_"+upstream, func() (map[string]any, error) {
				return desktopDoH(s.HTTPPort, upstream)
			})
		}
		// Avoid extending network takeover after a known baseline failure, but
		// preserve all independent DoH results and run the recovery baseline.
		if proxyEnabled && baseline {
			tunStarted := run("tun_start", func() (map[string]any, error) {
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				e := tun.Start(ctx, TUNOptions{Binary: singbox, KernelPath: xray, SOCKSPort: s.SOCKSPort, DNS: state.Settings.DNS, LogLevel: "debug", NodeServer: node.Server, NodePort: node.Port, NodePortRange: node.PortRange, RoutingMode: "global"})
				return map[string]any{"running": tun.Running()}, e
			})
			if tunStarted {
				for _, family := range []string{"ip", "ip4"} {
					run("tun_system_resolver_"+family, func() (map[string]any, error) {
						return desktopResolve(net.DefaultResolver, family)
					})
				}
				for _, server := range []string{"172.19.8.2:53", "1.1.1.1:53"} {
					run("tun_explicit_udp_"+server, func() (map[string]any, error) {
						resolver := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
							return (&net.Dialer{Timeout: 4 * time.Second}).DialContext(ctx, "udp4", server)
						}}
						return desktopResolve(resolver, "ip4")
					})
				}
				run("tun_direct_https204", func() (map[string]any, error) {
					return nil, direct204("https://" + desktopDNSHost + "/generate_204")
				})
			}
		} else {
			result["tun_skipped_after_baseline_failure"] = true
		}
		run("tun_stop", func() (map[string]any, error) {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			e := tun.Stop(ctx)
			exists, checkErr := adapterExists(tunAdapterName(work))
			if checkErr == nil && exists {
				checkErr = fmt.Errorf("owned adapter survived stop")
			}
			return map[string]any{"adapter_absent": checkErr == nil && !exists}, errors.Join(e, checkErr)
		})
		run("after_tun_proxy_https204", func() (map[string]any, error) {
			return nil, explicit204("https://"+desktopDNSHost+"/generate_204", s.HTTPPort)
		})
		run("system_proxy_restore", func() (map[string]any, error) {
			e := lease.Disable()
			after, checkErr := backend.read()
			if checkErr == nil && !reflect.DeepEqual(after, original) {
				checkErr = fmt.Errorf("original system proxy differs")
			}
			return map[string]any{"restored": e == nil && checkErr == nil}, errors.Join(e, checkErr)
		})
		result["passed"] = roundPassed
		if !roundPassed {
			allPassed = false
			t.Errorf("diagnostic round %d failed; evidence retained without retries", round)
			break
		}
		t.Logf("diagnostic round %d passed all distinct DNS/HTTPS paths", round)
	}
	report["passed"] = allPassed
}

func desktopResolverEnvironment() map[string]any {
	mode := "windows-default"
	for _, option := range strings.Split(os.Getenv("GODEBUG"), ",") {
		if value, ok := strings.CutPrefix(option, "netdns="); ok {
			mode = value
			if len(mode) > 30 {
				mode = "custom"
			}
		}
	}
	return map[string]any{"netdns": mode, "default_prefer_go": net.DefaultResolver.PreferGo, "default_custom_dial": net.DefaultResolver.Dial != nil}
}

func desktopSafeError(err error, node model.Node) string {
	s := err.Error()
	// Neither stdout nor the safe JSON may contain node identity or credentials.
	for _, secret := range []string{node.Name, node.Server, node.UUID, node.Password, node.Auth, node.CertPin, node.SNI, node.PublicKey, node.ShortID, node.WGPrivateKey, node.WGPublicKey, node.WGPresharedKey, node.Host, node.Path, node.ServiceName} {
		if secret != "" {
			s = strings.ReplaceAll(s, secret, "[node]")
		}
	}
	if len(s) > 600 {
		s = s[:600]
	}
	return s
}

func desktopResolve(resolver *net.Resolver, family string) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 7*time.Second)
	defer cancel()
	ips, err := resolver.LookupIP(ctx, family, desktopDNSHost)
	v4, v6 := 0, 0
	for _, ip := range ips {
		if ip.To4() != nil {
			v4++
		} else {
			v6++
		}
	}
	if err == nil && len(ips) == 0 {
		err = fmt.Errorf("resolver returned no addresses")
	}
	return map[string]any{"answer_count": len(ips), "ipv4_count": v4, "ipv6_count": v6}, err
}

func desktopDoH(proxyPort int, server string) (map[string]any, error) {
	query := []byte{0, 0, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0}
	if _, err := rand.Read(query[:2]); err != nil {
		return nil, err
	}
	for _, label := range strings.Split(desktopDNSHost, ".") {
		query = append(query, byte(len(label)))
		query = append(query, label...)
	}
	query = append(query, 0, 0, 1, 0, 1) // A, IN
	proxyURL, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", proxyPort))
	tr := &http.Transport{Proxy: http.ProxyURL(proxyURL), DisableKeepAlives: true, TLSHandshakeTimeout: 5 * time.Second}
	defer tr.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+server+"/dns-query", bytes.NewReader(query))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/dns-message")
	req.Header.Set("Content-Type", "application/dns-message")
	client := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	detail := map[string]any{"http_status": resp.StatusCode}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 65537))
	if err != nil {
		return detail, err
	}
	if resp.StatusCode != http.StatusOK || len(body) > 65536 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/dns-message") {
		return detail, fmt.Errorf("DoH returned an unsuccessful or invalid wire response")
	}
	counts, err := desktopDNSWireCounts(query, body)
	for k, v := range counts {
		detail[k] = v
	}
	return detail, err
}

func desktopDNSWireCounts(query, response []byte) (map[string]any, error) {
	if len(query) < 12 || len(response) < 12 {
		return nil, fmt.Errorf("truncated DNS header")
	}
	flags := binary.BigEndian.Uint16(response[2:4])
	answers := int(binary.BigEndian.Uint16(response[6:8]))
	detail := map[string]any{"response_bytes": len(response), "rcode": flags & 15, "answer_count": answers, "ipv4_count": 0}
	if !bytes.Equal(query[:2], response[:2]) || flags&0x8000 == 0 || flags&0x7800 != 0 || flags&0x0200 != 0 || flags&15 != 0 || binary.BigEndian.Uint16(response[4:6]) != 1 {
		return detail, fmt.Errorf("DNS response header does not match a successful complete query")
	}
	offset, err := desktopDNSSkipName(response, 12)
	if err != nil || offset+4 > len(response) || binary.BigEndian.Uint16(response[offset:offset+2]) != 1 || binary.BigEndian.Uint16(response[offset+2:offset+4]) != 1 {
		return detail, fmt.Errorf("invalid DNS response question")
	}
	offset += 4
	aCount := 0
	for i := 0; i < answers; i++ {
		offset, err = desktopDNSSkipName(response, offset)
		if err != nil || offset+10 > len(response) {
			return detail, fmt.Errorf("truncated DNS answer")
		}
		kind, class := binary.BigEndian.Uint16(response[offset:]), binary.BigEndian.Uint16(response[offset+2:])
		length := int(binary.BigEndian.Uint16(response[offset+8:]))
		offset += 10
		if length > len(response)-offset {
			return detail, fmt.Errorf("truncated DNS answer data")
		}
		if kind == 1 && class == 1 && length == 4 {
			aCount++
		}
		offset += length
	}
	detail["ipv4_count"] = aCount
	if aCount == 0 {
		return detail, fmt.Errorf("DNS response contained no IPv4 answer")
	}
	return detail, nil
}

func desktopDNSSkipName(message []byte, offset int) (int, error) {
	for consumed := 0; consumed <= 255 && offset < len(message); {
		length := int(message[offset])
		offset++
		if length == 0 {
			return offset, nil
		}
		if length&0xc0 == 0xc0 {
			if offset >= len(message) || ((length&0x3f)<<8|int(message[offset])) >= len(message) {
				break
			}
			return offset + 1, nil
		}
		if length > 63 || length > len(message)-offset {
			break
		}
		offset += length
		consumed += length + 1
	}
	return 0, fmt.Errorf("invalid or truncated DNS name")
}

func TestDesktopDNSWireRejectsFalseSuccess(t *testing.T) {
	query := []byte{0x52, 0x41, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0, 1, 'a', 0, 0, 1, 0, 1}
	valid := append([]byte(nil), query...)
	valid[2], valid[3], valid[7] = 0x81, 0x80, 1
	valid = append(valid, 0xc0, 0x0c, 0, 1, 0, 1, 0, 0, 0, 60, 0, 4, 192, 0, 2, 1)
	if result, err := desktopDNSWireCounts(query, valid); err != nil || result["ipv4_count"] != 1 {
		t.Fatal("valid compressed IPv4 wire answer rejected", err)
	}
	for _, mutation := range []string{"wrong_id", "nxdomain", "truncated", "bad_pointer", "no_answer"} {
		t.Run(mutation, func(t *testing.T) {
			response := append([]byte(nil), valid...)
			switch mutation {
			case "wrong_id":
				response[0]++
			case "nxdomain":
				response[3] = 0x83
			case "truncated":
				response = response[:len(response)-1]
			case "bad_pointer":
				response[len(query)], response[len(query)+1] = 0xff, 0xff
			case "no_answer":
				response[7] = 0
			}
			if _, err := desktopDNSWireCounts(query, response); err == nil {
				t.Fatal("invalid response was accepted as usable DNS")
			}
		})
	}
}
