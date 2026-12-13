//go:build windows

package network

import (
	"context"
	"encoding/json"
	"fmt"
	"golang.org/x/sys/windows"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"
)

// Diagnostic only: never changes proxy, routes, DNS or certificate policy.
func TestDesktopRecoveryReadOnly(t *testing.T) {
	if os.Getenv("RAIN_RECOVERY_READONLY") != "1" {
		t.Skip("opt-in real direct requests")
	}
	v, err := newProxyBackend().read()
	if err != nil {
		t.Fatal(err)
	}
	report := map[string]any{"read_only": true, "checked_at": time.Now().Format(time.RFC3339), "native_flags": v.Flags, "native_proxy_enabled": v.Flags&2 != 0, "native_pac_enabled": v.Flags&4 != 0, "native_autodetect": v.Flags&8 != 0, "native_server_loopback": strings.Contains(v.NativeServer, "127.0.0.1"), "native_pac_present": v.NativePAC != ""}
	report["registry_proxy_enabled"] = v.Enabled != nil && *v.Enabled != 0
	type result struct {
		Target    string `json:"target"`
		Path      string `json:"path"`
		Status    int    `json:"status"`
		ElapsedMS int64  `json:"elapsed_ms"`
		Error     string `json:"error,omitempty"`
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	results := []result{}
	for _, target := range []string{"https://www.baidu.com/", "https://www.qq.com/"} {
		for _, path := range []string{"go-direct", "wininet-default", "wininet-direct"} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				start := time.Now()
				var status int
				var requestErr error
				if path == "go-direct" {
					ctx, cancel := context.WithTimeout(context.Background(), 9*time.Second)
					defer cancel()
					tr := &http.Transport{Proxy: nil, TLSHandshakeTimeout: 5 * time.Second}
					defer tr.CloseIdleConnections()
					req, _ := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
					resp, e := (&http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
					requestErr = e
					if resp != nil {
						status = resp.StatusCode
						resp.Body.Close()
					}
				} else {
					access := uintptr(0)
					if path == "wininet-direct" {
						access = 1
					}
					status, requestErr = recoveryWininetStatus(target, access)
				}
				item := result{Target: target, Path: path, Status: status, ElapsedMS: time.Since(start).Milliseconds()}
				if requestErr != nil {
					item.Error = requestErr.Error()
				}
				mu.Lock()
				results = append(results, item)
				mu.Unlock()
			}()
		}
	}
	wg.Wait()
	report["requests"] = results
	after, err := newProxyBackend().read()
	report["proxy_unchanged"] = err == nil && sameProxy(v, after)
	b, _ := json.MarshalIndent(report, "", "  ")
	t.Log(string(b))
	if p := os.Getenv("RAIN_RECOVERY_REPORT"); p != "" {
		if err := os.WriteFile(p, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if report["proxy_unchanged"] != true {
		t.Fatal("proxy changed externally during read-only diagnostic")
	}
}

func recoveryWininetStatus(target string, access uintptr) (int, error) {
	u, _ := windows.UTF16PtrFromString(target)
	agent, _ := windows.UTF16PtrFromString("Rain-recovery-readonly")
	closeHandle := wininet.NewProc("InternetCloseHandle")
	h, _, e := wininet.NewProc("InternetOpenW").Call(uintptr(unsafe.Pointer(agent)), access, 0, 0, 0)
	if h == 0 {
		return 0, fmt.Errorf("WinINet open: %v", e)
	}
	defer closeHandle.Call(h)
	timeout := uint32(6000)
	for _, option := range []uintptr{2, 5, 6} {
		internetSet.Call(h, option, uintptr(unsafe.Pointer(&timeout)), 4)
	}
	r, _, e := wininet.NewProc("InternetOpenUrlW").Call(h, uintptr(unsafe.Pointer(u)), 0, 0, 0x80000000|0x04000000, 0)
	if r == 0 {
		return 0, fmt.Errorf("WinINet HTTPS: %v", e)
	}
	defer closeHandle.Call(r)
	var code uint32
	length := uint32(4)
	ok, _, e := wininet.NewProc("HttpQueryInfoW").Call(r, 19|0x20000000, uintptr(unsafe.Pointer(&code)), uintptr(unsafe.Pointer(&length)), 0)
	if ok == 0 {
		return 0, fmt.Errorf("WinINet status: %v", e)
	}
	return int(code), nil
}

func TestRepairConfirmedRainOrphan(t *testing.T) {
	if os.Getenv("RAIN_REPAIR_CONFIRMED_ORPHAN") != "1" {
		t.Skip("explicit recovery authorization")
	}
	dir := os.Getenv("RAIN_REPAIR_DATA_DIR")
	backup := os.Getenv("RAIN_REPAIR_BACKUP")
	if dir == "" || backup == "" {
		t.Fatal("recovery paths required")
	}
	p := NewProxyLease(dir, 17890, 17891)
	before, err := p.backend.read()
	if err != nil {
		t.Fatal(err)
	}
	for _, port := range []int{17890, 17891, 21808, 21809} {
		for _, host := range []string{"127.0.0.1", "::1"} {
			conn, e := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), 150*time.Millisecond)
			if conn != nil {
				conn.Close()
			}
			t.Logf("port %d host %s check: %v", port, host, e)
		}
	}
	b, _ := json.MarshalIndent(before, "", "  ")
	if err = os.WriteFile(backup, b, 0600); err != nil {
		t.Fatal(err)
	}
	if err = p.RecoverOrphaned(); err != nil {
		t.Fatal(err)
	}
	after, err := p.backend.read()
	if err != nil {
		t.Fatal(err)
	}
	if after.Flags&2 != 0 || after.Enabled != nil && *after.Enabled != 0 {
		t.Fatal("proxy still active; no foreign settings were forced off")
	}
	for _, target := range []string{"https://www.baidu.com/", "https://www.qq.com/"} {
		code, err := recoveryWininetStatus(target, 0)
		if err != nil || code != 200 {
			t.Fatalf("default Windows HTTPS not recovered: %s HTTP %d %v", target, code, err)
		}
	}
	t.Logf("registry and native proxy disabled; both normal Windows HTTPS requests returned 200; changed=%t", !sameProxy(before, after))
}
