//go:build windows

package network

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"rain/internal/kernel"
	"rain/internal/model"
	"rain/internal/platform"
	"rain/internal/probe"
	"rain/internal/store"
)

// Explicit opt-in only. This test changes the machine's proxy/TUN temporarily.
// The parent task serializes it with other network changes. Each acquired
// setting has a cleanup defer before any real request is issued.
func TestLiveIngressRoundTrips(t *testing.T) {
	if os.Getenv("RAIN_INGRESS_LIVE") != "1" {
		t.Skip("requires explicit RAIN_INGRESS_LIVE=1 authorization")
	}
	data := os.Getenv("RAIN_DATA_DIR")
	work := os.Getenv("RAIN_LIVE_WORK_DIR")
	reportPath := os.Getenv("RAIN_LIVE_REPORT")
	xray := os.Getenv("RAIN_XRAY_TEST")
	singbox := os.Getenv("RAIN_SINGBOX_TEST")
	if data == "" || work == "" || reportPath == "" || xray == "" || singbox == "" {
		t.Fatal("live test paths are required")
	}
	if !Elevated() {
		t.Fatal("live TUN test requires administrator privileges")
	}
	if info, err := os.Stat(work); err != nil || !info.IsDir() {
		t.Fatal("prepare an encrypted isolated work directory first")
	}
	stateBytes, err := os.ReadFile(filepath.Join(data, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	stateHash := sha256.Sum256(stateBytes)
	state, err := store.Load(data)
	if err != nil {
		t.Fatal(err)
	}
	backend := newProxyBackend()
	original, err := backend.read()
	if err != nil {
		t.Fatal(err)
	}
	originalJSON, _ := json.Marshal(original)
	proxyHash := sha256.Sum256(originalJSON)
	lease := NewProxyLease(work)
	var logMu sync.Mutex
	logs := []string{}
	tun := NewTUN(work, func(line string) {
		logMu.Lock()
		defer logMu.Unlock()
		if len(logs) >= 600 {
			copy(logs, logs[1:])
			logs = logs[:599]
		}
		logs = append(logs, line)
	})
	defer func() {
		logMu.Lock()
		defer logMu.Unlock()
		os.WriteFile(filepath.Join(work, "live-tun-debug.log"), []byte(strings.Join(logs, "\n")), 0600)
	}()
	report := map[string]any{"proxy_baseline_sha256": hex.EncodeToString(proxyHash[:]), "state_sha256": hex.EncodeToString(stateHash[:]), "nodes": len(state.Nodes), "subscriptions": len(state.Subscriptions), "passed": false}
	checkRecoveredHTTPS := func() ([]map[string]any, error) {
		results := []map[string]any{}
		for _, target := range []string{"https://www.baidu.com/", "https://www.qq.com/"} {
			started := time.Now()
			code, e := recoveryWininetStatus(target, 0)
			row := map[string]any{"target": target, "status": code, "elapsed_ms": time.Since(started).Milliseconds(), "passed": e == nil && code == 200}
			if e != nil {
				row["error"] = e.Error()
			}
			results = append(results, row)
			if e != nil || code != 200 {
				return results, fmt.Errorf("normal Windows HTTPS failed after restoration: status %d %v", code, e)
			}
		}
		return results, nil
	}
	defer func() {
		b, _ := json.MarshalIndent(report, "", "  ")
		if e := os.WriteFile(reportPath, b, 0600); e != nil {
			t.Error(e)
		}
	}()
	var core *kernel.Manager
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if e := tun.Stop(cleanup); e != nil {
			report["passed"] = false
			t.Error(e)
		}
		if e := lease.Disable(); e != nil {
			report["passed"] = false
			t.Error(e)
		}
		if core != nil {
			core.Close()
		}
		after, e := backend.read()
		restored := e == nil && reflect.DeepEqual(after, original)
		report["final_proxy_restored"] = restored
		if !restored {
			report["passed"] = false
			t.Errorf("system proxy was not restored: %v", e)
		}
		latest, e := os.ReadFile(filepath.Join(data, "state.json"))
		unchanged := e == nil && sha256.Sum256(latest) == stateHash
		report["formal_state_unchanged"] = unchanged
		if !unchanged {
			report["passed"] = false
			t.Error("formal account file changed")
		}
		exists, e := adapterExists(tunAdapterName(work))
		report["final_adapter_absent"] = e == nil && !exists
		if e != nil || exists {
			report["passed"] = false
			t.Error("TUN adapter survived final cleanup", e)
		}
		if t.Failed() {
			report["passed"] = false
		}
	}()
	baselineDirect, baselineErr := checkRecoveredHTTPS()
	report["normal_network_baseline"] = baselineDirect
	if baselineErr != nil {
		t.Fatal(baselineErr)
	}
	s := model.Default().Settings
	s.KernelPath = xray
	s.SOCKSPort, s.HTTPPort = liveFreePorts(t)
	core = kernel.New(work, func() {})
	core.EnableTelemetry(nil)
	nodes := []model.Node{}
	if n, ok := state.Selected(); ok {
		nodes = append(nodes, n)
	}
	for _, n := range state.Nodes {
		if len(nodes) >= 6 {
			break
		}
		if len(nodes) > 0 && n.ID == nodes[0].ID {
			continue
		}
		if state.NodeEnabled(n) {
			nodes = append(nodes, n)
		}
	}
	connected := false
	var selectedServer string
	var selectedPort int
	attempts := []map[string]any{}
	for _, n := range nodes {
		started := time.Now()
		err = core.Start(n, s)
		if err == nil {
			err = liveAwaitCore(core, kernel.Running, 7*time.Second)
		}
		if err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			err = probe.CheckConnectivity(ctx, s.HTTPPort)
			cancel()
		}
		attempts = append(attempts, map[string]any{"protocol": n.Protocol, "elapsed_ms": time.Since(started).Milliseconds(), "passed": err == nil})
		if err == nil {
			report["protocol"] = n.Protocol
			selectedServer = n.Server
			selectedPort = n.Port
			connected = true
			break
		}
		core.Stop()
		if e := liveAwaitCore(core, kernel.Idle, 8*time.Second); e != nil {
			t.Fatal(e)
		}
	}
	report["node_attempts"] = attempts
	if !connected {
		t.Fatal("no selected candidate passed actual HTTPS proxy connectivity")
	}
	rounds := []map[string]any{}
	for round := 0; round < 10; round++ {
		result := map[string]any{"round": round + 1}
		rounds = append(rounds, result)
		report["rounds"] = rounds
		started := time.Now()
		if err = lease.Enable(s.HTTPPort); err != nil {
			t.Fatal(err)
		}
		result["proxy_enable_ms"] = time.Since(started).Milliseconds()
		status, e := lease.State(s.HTTPPort)
		if e != nil || !status.Effective {
			t.Fatal("native system proxy is ineffective", e)
		}
		if err = wininet204("https://cp.cloudflare.com/generate_204"); err != nil {
			result["system_proxy_https_error"] = err.Error()
			control := explicit204("https://cp.cloudflare.com/generate_204", s.HTTPPort)
			result["same_target_explicit_proxy_ok"] = control == nil
			if control != nil {
				result["explicit_proxy_error"] = control.Error()
			}
			second := explicit204("https://www.gstatic.com/generate_204", s.HTTPPort)
			result["second_target_explicit_proxy_ok"] = second == nil
			if second != nil {
				result["second_proxy_error"] = second.Error()
			}
			other := wininet204("https://www.gstatic.com/generate_204")
			result["second_target_system_proxy_ok"] = other == nil
			if other != nil {
				result["second_system_proxy_error"] = other.Error()
			}
			t.Fatal(err)
		}
		result["system_proxy_https"] = true
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		started = time.Now()
		err = tun.Start(ctx, TUNOptions{Binary: singbox, KernelPath: xray, SOCKSPort: s.SOCKSPort, DNS: "223.5.5.5", LogLevel: "debug", NodeServer: selectedServer, NodePort: selectedPort})
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		result["tun_enable_ms"] = time.Since(started).Milliseconds()
		if !tun.Running() {
			t.Fatal("TUN did not remain running")
		}
		trace := map[string]any{}
		err = tracedDirect204("https://cp.cloudflare.com/generate_204", trace)
		result["tun_https_trace"] = trace
		if err != nil {
			result["tun_https_error"] = err.Error()
			controlErr := explicit204("https://cp.cloudflare.com/generate_204", s.HTTPPort)
			result["same_target_explicit_proxy_ok"] = controlErr == nil
			if controlErr != nil {
				result["explicit_proxy_error"] = controlErr.Error()
			}
			t.Fatal("TUN HTTPS failed", err, "same-target explicit proxy:", controlErr)
		}
		result["tun_https"] = true
		if err = liveDNS(); err != nil {
			t.Fatal("TUN UDP/DNS failed", err)
		}
		result["tun_udp_dns"] = true
		ctx, cancel = context.WithTimeout(context.Background(), 15*time.Second)
		started = time.Now()
		err = tun.Stop(ctx)
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		result["tun_stop_ms"] = time.Since(started).Milliseconds()
		if exists, e := adapterExists(tunAdapterName(work)); e != nil || exists {
			t.Fatal("owned TUN adapter survived stop", e)
		}
		status, e = lease.State(s.HTTPPort)
		if e != nil || !status.Effective {
			t.Fatal("stopping TUN changed system proxy", e)
		}
		started = time.Now()
		if err = lease.Disable(); err != nil {
			t.Fatal(err)
		}
		result["proxy_restore_ms"] = time.Since(started).Milliseconds()
		after, e := backend.read()
		if e != nil || !reflect.DeepEqual(after, original) {
			t.Fatal("original proxy was not restored", e)
		}
		result["restored"] = true
		normal, e := checkRecoveredHTTPS()
		result["normal_network_after_disconnect"] = normal
		if e != nil {
			t.Fatal(e)
		}
		t.Logf("round %d proxy+TUN HTTPS/UDP passed and original settings restored", round+1)
	}
	// Cancelled starts must not create an adapter or change the proxy.
	cancelled, cancelStart := context.WithCancel(context.Background())
	cancelStart()
	opts := TUNOptions{Binary: singbox, KernelPath: xray, SOCKSPort: s.SOCKSPort, DNS: "223.5.5.5", NodeServer: selectedServer, NodePort: selectedPort}
	if err := tun.Start(cancelled, opts); err == nil {
		t.Fatal("cancelled TUN start succeeded")
	}
	if exists, e := adapterExists(tunAdapterName(work)); e != nil || exists {
		t.Fatal("cancelled start left an adapter", e)
	}
	report["cancelled_start_clean"] = true
	// Terminating just the bridge must be observable and cleanable.
	ctx, cancelBridge := context.WithTimeout(context.Background(), 15*time.Second)
	err = tun.Start(ctx, opts)
	cancelBridge()
	if err != nil {
		t.Fatal(err)
	}
	tun.mu.Lock()
	child := tun.session.cmd.Process
	tun.mu.Unlock()
	if err = child.Kill(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-tun.Done():
	case <-time.After(8 * time.Second):
		t.Fatal("killed bridge not observed")
	}
	if tun.Running() || tun.LastError() == nil {
		t.Fatal("bridge crash state is wrong")
	}
	ctx, cancelBridge = context.WithTimeout(context.Background(), 15*time.Second)
	err = tun.Stop(ctx)
	cancelBridge()
	if err != nil {
		t.Fatal(err)
	}
	report["bridge_crash_clean"] = true
	crashDirect, crashErr := checkRecoveredHTTPS()
	report["normal_network_after_bridge_crash"] = crashDirect
	if crashErr != nil {
		t.Fatal(crashErr)
	}
	// A separate owner is killed abruptly, without its normal defer cleanup.
	// Its Job Object must kill the bridge; the next launch recovers its journal.
	readyPath := filepath.Join(work, "live-crash-ready")
	os.Remove(readyPath)
	helper := exec.Command(os.Args[0], "-test.run=^TestIngressCrashHelper$", "-test.timeout=40s")
	helper.Env = append(os.Environ(), "RAIN_INGRESS_CRASH_HELPER=1", "RAIN_HELPER_HTTP="+strconv.Itoa(s.HTTPPort), "RAIN_HELPER_SOCKS="+strconv.Itoa(s.SOCKSPort), "RAIN_HELPER_SERVER="+selectedServer, "RAIN_HELPER_PORT="+strconv.Itoa(selectedPort))
	platform.HideCommand(helper)
	if err = helper.Start(); err != nil {
		t.Fatal(err)
	}
	helperDone := make(chan error, 1)
	go func() { helperDone <- helper.Wait() }()
	defer func() {
		helper.Process.Kill()
		select {
		case <-helperDone:
		default:
		}
	}()
	end := time.Now().Add(15 * time.Second)
	for {
		if _, e := os.Stat(readyPath); e == nil {
			break
		}
		select {
		case e := <-helperDone:
			t.Fatal("crash helper exited before ready", e)
		default:
		}
		if time.Now().After(end) {
			t.Fatal("crash helper readiness timeout")
		}
		time.Sleep(40 * time.Millisecond)
	}
	if err = helper.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-helperDone:
	case <-time.After(8 * time.Second):
		t.Fatal("helper did not exit")
	}
	// Allow Windows to finish closing handles owned by the crashed process.
	time.Sleep(150 * time.Millisecond)
	if err = NewProxyLease(work).Recover(); err != nil {
		t.Fatal(err)
	}
	ctx, cancelBridge = context.WithTimeout(context.Background(), 15*time.Second)
	err = CleanupTUN(ctx, work)
	cancelBridge()
	if err != nil {
		t.Fatal(err)
	}
	os.Remove(readyPath)
	after, e := backend.read()
	if e != nil || !sameProxy(after, original) {
		t.Fatal("owner crash failed to restore system proxy", e)
	}
	if exists, e := adapterExists(tunAdapterName(work)); e != nil || exists {
		t.Fatal("owner crash left an adapter", e)
	}
	report["owner_crash_recovered"] = true

	core.Stop()
	if err = liveAwaitCore(core, kernel.Idle, 8*time.Second); err != nil {
		t.Fatal(err)
	}
	report["passed"] = true
}

func liveFreePorts(t *testing.T) (int, int) {
	t.Helper()
	a, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer a.Close()
	b, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer b.Close()
	return a.Addr().(*net.TCPAddr).Port, b.Addr().(*net.TCPAddr).Port
}
func liveAwaitCore(core *kernel.Manager, wanted kernel.Phase, budget time.Duration) error {
	end := time.Now().Add(budget)
	for time.Now().Before(end) {
		status, _, _ := core.SnapshotSince(0, nil)
		if status.Phase == wanted {
			return nil
		}
		if wanted == kernel.Running && status.Phase == kernel.Idle {
			return fmt.Errorf("node core exited before readiness")
		}
		time.Sleep(50 * time.Millisecond)
	}
	return fmt.Errorf("core phase change timed out")
}

func direct204(target string) error {
	return tracedDirect204(target, nil)
}

func tracedDirect204(target string, evidence map[string]any) error {
	tr := &http.Transport{Proxy: nil, DisableKeepAlives: true, TLSHandshakeTimeout: 5 * time.Second}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	request, err := http.NewRequest(http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	if evidence != nil {
		var mu sync.Mutex
		captured := map[string]any{}
		defer func() {
			mu.Lock()
			defer mu.Unlock()
			for key, value := range captured {
				evidence[key] = value
			}
		}()
		start := time.Now()
		mark := func(key string, value any) { mu.Lock(); defer mu.Unlock(); captured[key] = value }
		trace := &httptrace.ClientTrace{
			DNSDone: func(info httptrace.DNSDoneInfo) {
				mark("dns_ms", time.Since(start).Milliseconds())
				mark("dns_addresses", len(info.Addrs))
				if info.Err != nil {
					mark("dns_error", info.Err.Error())
				}
			},
			ConnectDone: func(network, address string, err error) {
				mark("tcp_ms", time.Since(start).Milliseconds())
				mark("tcp_address", address)
				if err != nil {
					mark("tcp_error", err.Error())
				}
			},
			TLSHandshakeStart:    func() { mark("tls_started_ms", time.Since(start).Milliseconds()) },
			GotFirstResponseByte: func() { mark("response_ms", time.Since(start).Milliseconds()) },
		}
		request = request.WithContext(httptrace.WithClientTrace(request.Context(), trace))
	}
	resp, err := client.Do(request)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != 204 {
		return fmt.Errorf("direct ingress returned HTTP %d", resp.StatusCode)
	}
	return nil
}

func explicit204(target string, port int) error {
	u, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", port))
	tr := &http.Transport{Proxy: http.ProxyURL(u), DisableKeepAlives: true, TLSHandshakeTimeout: 5 * time.Second}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, Timeout: 10 * time.Second}
	resp, err := client.Get(target)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 204 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}

func liveDNS() error {
	c, err := net.DialTimeout("udp4", "1.1.1.1:53", 5*time.Second)
	if err != nil {
		return err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	query := []byte{0x52, 0x41, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0, 3, 'w', 'w', 'w', 10, 'c', 'l', 'o', 'u', 'd', 'f', 'l', 'a', 'r', 'e', 3, 'c', 'o', 'm', 0, 0, 1, 0, 1}
	if _, err = c.Write(query); err != nil {
		return err
	}
	buf := make([]byte, 4096)
	n, err := c.Read(buf)
	if err != nil {
		return err
	}
	if n < 12 || binary.BigEndian.Uint16(buf) != 0x5241 || buf[2]&0x80 == 0 || buf[3]&0xf != 0 || binary.BigEndian.Uint16(buf[6:]) == 0 {
		return fmt.Errorf("DNS response was not a matching successful answer")
	}
	return nil
}

func wininet204(target string) error {
	u, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	agent, _ := windows.UTF16PtrFromString("Rain-live-ingress-check")
	open := wininet.NewProc("InternetOpenW")
	openURL := wininet.NewProc("InternetOpenUrlW")
	closeHandle := wininet.NewProc("InternetCloseHandle")
	query := wininet.NewProc("HttpQueryInfoW")
	h, _, e := open.Call(uintptr(unsafe.Pointer(agent)), 0, 0, 0, 0)
	if h == 0 {
		return fmt.Errorf("WinINet open failed: %v", e)
	}
	defer closeHandle.Call(h)
	timeout := uint32(8000)
	for _, option := range []uintptr{2, 5, 6} {
		internetSet.Call(h, option, uintptr(unsafe.Pointer(&timeout)), 4)
	}
	r, _, e := openURL.Call(h, uintptr(unsafe.Pointer(u)), 0, 0, 0x80000000|0x04000000, 0)
	if r == 0 {
		return fmt.Errorf("system proxy HTTPS failed: %v", e)
	}
	defer closeHandle.Call(r)
	var code uint32
	length := uint32(4)
	ok, _, e := query.Call(r, 19|0x20000000, uintptr(unsafe.Pointer(&code)), uintptr(unsafe.Pointer(&length)), 0)
	if ok == 0 {
		return fmt.Errorf("system proxy response query failed: %v", e)
	}
	if code != 204 {
		return fmt.Errorf("system proxy returned HTTP %d", code)
	}
	return nil
}

// This recovery-only entry is also available to the supervisor if a live test
// process is terminated. It never issues HTTP requests or starts an adapter.
func TestRecoverLiveIngressOnly(t *testing.T) {
	if os.Getenv("RAIN_INGRESS_RECOVER") != "1" {
		t.Skip("recovery-only explicit opt-in")
	}
	dir := os.Getenv("RAIN_LIVE_WORK_DIR")
	if dir == "" {
		t.Fatal("work dir missing")
	}
	if err := NewProxyLease(dir).Recover(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := CleanupTUN(ctx, dir); err != nil {
		t.Fatal(err)
	}
}

func TestIngressCrashHelper(t *testing.T) {
	if os.Getenv("RAIN_INGRESS_CRASH_HELPER") != "1" {
		t.Skip("subprocess only")
	}
	work := os.Getenv("RAIN_LIVE_WORK_DIR")
	httpPort, _ := strconv.Atoi(os.Getenv("RAIN_HELPER_HTTP"))
	socksPort, _ := strconv.Atoi(os.Getenv("RAIN_HELPER_SOCKS"))
	nodePort, _ := strconv.Atoi(os.Getenv("RAIN_HELPER_PORT"))
	lease := NewProxyLease(work)
	defer lease.Disable()
	if err := lease.Enable(httpPort); err != nil {
		t.Fatal(err)
	}
	tun := NewTUN(work, nil)
	defer tun.Stop(context.Background())
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := tun.Start(ctx, TUNOptions{Binary: os.Getenv("RAIN_SINGBOX_TEST"), KernelPath: os.Getenv("RAIN_XRAY_TEST"), SOCKSPort: socksPort, DNS: "223.5.5.5", NodeServer: os.Getenv("RAIN_HELPER_SERVER"), NodePort: nodePort}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "live-crash-ready"), []byte("ready"), 0600); err != nil {
		t.Fatal(err)
	}
	<-time.After(30 * time.Second)
	t.Fatal("supervisor did not kill crash helper")
}
