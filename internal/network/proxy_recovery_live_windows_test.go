//go:build windows

package network

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"rain/internal/platform"
	"strconv"
	"testing"
	"time"
)

// Serial, opt-in OS regression for the disconnected/dead-endpoint defect.
// Proxy requests terminate locally; post-disconnect HTTPS uses the real WAN.
func TestLiveProxyRecoveryLifecycle(t *testing.T) {
	if os.Getenv("RAIN_PROXY_RECOVERY_LIVE") != "1" {
		t.Skip("explicit system proxy test authorization")
	}
	backend := newProxyBackend()
	original, err := backend.read()
	if err != nil {
		t.Fatal(err)
	}
	if original.Flags != 1 || original.Enabled != nil && *original.Enabled != 0 {
		t.Fatal("requires a restored direct-network baseline")
	}
	dir := t.TempDir()
	lease := NewProxyLease(dir)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Host != "rain-recovery.invalid" {
			w.WriteHeader(400)
			return
		}
		w.WriteHeader(204)
	}))
	defer server.Close()
	port := server.Listener.Addr().(*net.TCPAddr).Port
	var injected *proxyValues
	report := map[string]any{"passed": false, "local_proxy_rounds": 0}
	defer func() {
		if e := lease.Disable(); e != nil {
			t.Error(e)
		}
		actual, e := backend.read()
		if e == nil && injected != nil && restorableProxy(actual, original, *injected) {
			e = backend.write(original)
			actual, _ = backend.read()
		}
		report["final_proxy_restored"] = e == nil && sameProxy(actual, original)
		if report["final_proxy_restored"] != true {
			t.Error("proxy not restored exactly")
		}
		if t.Failed() {
			report["passed"] = false
		}
		if path := os.Getenv("RAIN_PROXY_RECOVERY_REPORT"); path != "" {
			b, _ := json.MarshalIndent(report, "", "  ")
			if e := os.WriteFile(path, b, 0600); e != nil {
				t.Error(e)
			}
		}
	}()
	normal := func() {
		t.Helper()
		for _, target := range []string{"https://www.baidu.com/", "https://www.qq.com/"} {
			code, e := recoveryWininetStatus(target, 0)
			if e != nil || code != 200 {
				t.Fatalf("normal Windows HTTPS unavailable: status %d %v", code, e)
			}
		}
	}
	normal()
	for round := 1; round <= 10; round++ {
		if err = lease.Enable(port); err != nil {
			t.Fatal(err)
		}
		status, e := recoveryWininetStatus("http://rain-recovery.invalid/check", 0)
		if e != nil || status != 204 {
			t.Fatalf("local native proxy request failed: status %d %v", status, e)
		}
		if err = lease.Disable(); err != nil {
			t.Fatal(err)
		}
		actual, e := backend.read()
		if e != nil || !sameProxy(actual, original) {
			t.Fatal("disconnect failed exact original restore")
		}
		normal()
		report["local_proxy_rounds"] = round
	}
	// Reproduce the installed build's precise registry-off/native-on state.
	listener, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	deadPort := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	stale := original
	stale.Flags = 3
	stale.NativeServer = fmt.Sprintf("http=127.0.0.1:%d;https=127.0.0.1:%d", deadPort, deadPort)
	injected = &stale
	if e = backend.write(stale); e != nil {
		t.Fatal(e)
	}
	actual, e := backend.read()
	if e != nil || actual.Flags&2 == 0 || actual.Enabled != nil && *actual.Enabled != 0 {
		t.Fatal("could not reproduce installed mismatch")
	}
	if e = NewProxyLease(dir, deadPort, 17890, 17891).RecoverOrphaned(); e != nil {
		t.Fatal(e)
	}
	actual, e = backend.read()
	if e != nil || actual.Flags != 1 || actual.Enabled != nil && *actual.Enabled != 0 {
		t.Fatal("native-only orphan survived recovery")
	}
	normal()
	report["native_only_orphan_recovered"] = true
	// Reset only the injected endpoint string before the crash case.
	if !restorableProxy(actual, original, stale) {
		t.Fatal("external owner changed proxy during diagnostic")
	}
	if e = backend.write(original); e != nil {
		t.Fatal(e)
	}
	injected = nil
	ready := filepath.Join(dir, "proxy-crash-ready")
	child := exec.Command(os.Args[0], "-test.run=^TestProxyRecoveryCrashHelper$", "-test.timeout=30s")
	child.Env = append(os.Environ(), "RAIN_PROXY_CRASH_HELPER=1", "RAIN_PROXY_CRASH_DIR="+dir, "RAIN_PROXY_CRASH_PORT="+strconv.Itoa(port), "RAIN_PROXY_CRASH_READY="+ready)
	platform.HideCommand(child)
	if e = child.Start(); e != nil {
		t.Fatal(e)
	}
	done := make(chan error, 1)
	go func() { done <- child.Wait() }()
	childJoined := false
	defer func() {
		if !childJoined {
			child.Process.Kill()
			select {
			case <-done:
			case <-time.After(8 * time.Second):
				t.Error("crash helper did not exit")
			}
		}
	}()
	deadline := time.Now().Add(8 * time.Second)
	for {
		if _, e := os.Stat(ready); e == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("crash helper not ready")
		}
		time.Sleep(30 * time.Millisecond)
	}
	if e = child.Process.Kill(); e != nil {
		t.Fatal(e)
	}
	<-done
	childJoined = true
	lease = NewProxyLease(dir, port)
	if e = lease.Recover(); e != nil {
		t.Fatal(e)
	}
	actual, e = backend.read()
	if e != nil || !sameProxy(actual, original) {
		t.Fatal("crashed proxy owner not restored")
	}
	normal()
	report["crash_recovery"] = true
	report["passed"] = true
	t.Log("10 real Windows proxy/disconnect cycles, native-only orphan and killed owner recovered; normal HTTPS passed after every restoration")
}

func TestProxyRecoveryCrashHelper(t *testing.T) {
	if os.Getenv("RAIN_PROXY_CRASH_HELPER") != "1" {
		t.Skip("child helper only")
	}
	port, err := strconv.Atoi(os.Getenv("RAIN_PROXY_CRASH_PORT"))
	if err != nil {
		t.Fatal(err)
	}
	p := NewProxyLease(os.Getenv("RAIN_PROXY_CRASH_DIR"), port)
	if err = p.Enable(port); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(os.Getenv("RAIN_PROXY_CRASH_READY"), []byte("ready"), 0600); err != nil {
		t.Fatal(err)
	}
	select {}
}
