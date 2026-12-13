package kernel

import (
	"encoding/json"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"rain/internal/model"
)

// A real child process exercises startup, readiness, cancellation and Job Object
// ownership. It is a test helper, never a bundled or substitute proxy core.
func TestMain(m *testing.M) {
	if os.Getenv("RAIN_FAKE_CORE") == "1" && len(os.Args) > 1 && os.Args[1] == "run" {
		if len(os.Args) != 4 {
			os.Exit(2)
		}
		b, err := os.ReadFile(os.Args[3])
		if err != nil {
			os.Exit(3)
		}
		var cfg struct {
			Inbounds []struct {
				Listen   string
				Port     int
				Protocol string
			}
		}
		if json.Unmarshal(b, &cfg) != nil {
			os.Exit(4)
		}
		if os.Getenv("RAIN_FAKE_CORE_LONG_LOG") == "1" {
			os.Stdout.WriteString(strings.Repeat("雨", 100000) + "\nafter-long-line-kernel-error\n")
		}
		for _, in := range cfg.Inbounds {
			addr := net.JoinHostPort(in.Listen, itoa(in.Port))
			l, err := net.Listen("tcp4", addr)
			if err != nil {
				os.Exit(5)
			}
			go func() {
				for {
					c, err := l.Accept()
					if err != nil {
						return
					}
					go func() {
						defer c.Close()
						c.SetDeadline(time.Now().Add(time.Second))
						b := make([]byte, 3)
						if _, err := io.ReadFull(c, b); err == nil && b[0] == 5 {
							c.Write([]byte{5, 0})
						}
					}()
				}
			}()
		}
		select {}
	}
	os.Exit(m.Run())
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }
func freePorts(t *testing.T) (int, int) {
	t.Helper()
	a, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	return a.Addr().(*net.TCPAddr).Port, b.Addr().(*net.TCPAddr).Port
}
func await(t *testing.T, m *Manager, phase Phase) Status {
	t.Helper()
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		s, _ := m.Snapshot()
		if s.Phase == phase {
			return s
		}
		time.Sleep(10 * time.Millisecond)
	}
	s, _ := m.Snapshot()
	t.Fatalf("phase %d did not arrive: %+v", phase, s)
	return s
}

func TestConfigIsStrictAndLoopbackOnly(t *testing.T) {
	n := model.Node{Protocol: "vless", Server: "example.com", Port: 443, UUID: "00000000-0000-4000-8000-000000000001", Security: "tls", Network: "ws", Host: "host.example", Path: "/socket", SNI: "example.com"}
	b, err := Config(n, model.Default().Settings)
	if err != nil {
		t.Fatal(err)
	}
	var c map[string]any
	if json.Unmarshal(b, &c) != nil {
		t.Fatal("invalid JSON")
	}
	for _, in := range c["inbounds"].([]any) {
		if in.(map[string]any)["listen"] != "127.0.0.1" {
			t.Fatal("non-loopback listener")
		}
	}
	stream := c["outbounds"].([]any)[0].(map[string]any)["streamSettings"].(map[string]any)
	if stream["tlsSettings"].(map[string]any)["allowInsecure"] != false {
		t.Fatal("TLS verification disabled")
	}
	if stream["wsSettings"].(map[string]any)["path"] != "/socket" {
		t.Fatal("transport lost")
	}
}

func TestHysteria2ConfigKeepsAuthPinAndPortHopping(t *testing.T) {
	pin := strings.Repeat("a", 64)
	n := model.Node{
		Protocol: "hysteria2", Server: "example.com", Port: 443,
		Auth: "test-auth", Security: "tls", SNI: "example.com",
		CertPin: pin, PortRange: "20000-20100",
	}
	b, err := Config(n, model.Default().Settings)
	if err != nil {
		t.Fatal("valid Hysteria2 config rejected")
	}
	var c map[string]any
	if json.Unmarshal(b, &c) != nil {
		t.Fatal("invalid JSON")
	}
	out := c["outbounds"].([]any)[0].(map[string]any)
	if out["protocol"] != "hysteria" {
		t.Fatal("Hysteria2 was not mapped to Xray Hysteria")
	}
	settings := out["settings"].(map[string]any)
	if settings["version"] != float64(2) || settings["address"] != "example.com" || settings["port"] != float64(443) {
		t.Fatal("Hysteria2 destination or version was not preserved")
	}
	stream := out["streamSettings"].(map[string]any)
	if stream["method"] != "hysteria" {
		t.Fatal("Hysteria transport method was not set")
	}
	tls := stream["tlsSettings"].(map[string]any)
	if tls["serverName"] != "example.com" || tls["allowInsecure"] != false || tls["pinnedPeerCertSha256"] != pin {
		t.Fatal("TLS verification, server name or certificate pin was not preserved")
	}
	if alpn, ok := tls["alpn"].([]any); !ok || len(alpn) != 1 || alpn[0] != "h3" {
		t.Fatal("Hysteria ALPN was not set to h3")
	}
	hysteria := stream["hysteriaSettings"].(map[string]any)
	if hysteria["version"] != float64(2) || hysteria["auth"] != "test-auth" {
		t.Fatal("Hysteria2 authentication was not preserved")
	}
	finalmask := stream["finalmask"].(map[string]any)
	udpMasks := finalmask["udp"].([]any)
	if len(udpMasks) != 1 {
		t.Fatal("Hysteria2 UDP hopping mask is missing")
	}
	hop := udpMasks[0].(map[string]any)
	hopSettings := hop["settings"].(map[string]any)
	if hop["type"] != "udphop" || hopSettings["mode"] != "intervallocal" || hopSettings["remotePorts"] != "20000-20100" || hopSettings["interval"] != "30" {
		t.Fatal("Hysteria2 UDP port hopping was not configured")
	}
	if _, legacy := finalmask["quicParams"]; legacy {
		t.Fatal("deprecated UDP hopping configuration was emitted")
	}
}

func TestActualXrayAcceptsHysteria2Config(t *testing.T) {
	exe := os.Getenv("RAIN_XRAY_TEST")
	if exe == "" {
		t.Skip("set RAIN_XRAY_TEST to the bundled Xray executable")
	}
	n := model.Node{
		Protocol: "hysteria2", Server: "example.com", Port: 443,
		Auth: "test-auth", Security: "tls", SNI: "example.com",
		CertPin: strings.Repeat("a", 64), PortRange: "20000-20100",
	}
	b, err := Config(n, model.Default().Settings)
	if err != nil {
		t.Fatal("valid Hysteria2 config rejected")
	}
	path := filepath.Join(t.TempDir(), "hysteria2-config.json")
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal("test config could not be written")
	}
	cmd := exec.Command(exe, "run", "-test", "-config", path)
	if output, err := cmd.CombinedOutput(); err != nil {
		// The fixture contains fake credentials; report only whether Xray accepted it.
		t.Fatalf("bundled Xray rejected Hysteria2 config (output bytes=%d)", len(output))
	}
}

func TestManagerStartStopAndImmediateCancellation(t *testing.T) {
	t.Setenv("RAIN_FAKE_CORE", "1")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p1, p2 := freePorts(t)
	s := model.Default().Settings
	s.KernelPath, s.SOCKSPort, s.HTTPPort = exe, p1, p2
	n := model.Node{ID: "test", Protocol: "socks", Server: "example.com", Port: 1080}
	dir := t.TempDir()
	m := New(dir, func() {})
	defer m.Close()
	if err := m.Start(n, s); err != nil {
		t.Fatal(err)
	}
	await(t, m, Running)
	if err := m.Start(n, s); err == nil {
		t.Fatal("double start accepted")
	}
	m.Stop()
	await(t, m, Idle)
	for range 4 {
		if err := m.Start(n, s); err != nil {
			t.Fatal(err)
		}
		m.Stop()
		await(t, m, Idle)
	}
	left, _ := filepath.Glob(filepath.Join(dir, "session-*"))
	if len(left) != 0 {
		t.Fatal("session config leaked")
	}
	for _, p := range []int{p1, p2} {
		l, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", itoa(p)))
		if err != nil {
			t.Fatalf("owned process still holds port %d", p)
		}
		l.Close()
	}
}

func TestStartupFailureAndLogBound(t *testing.T) {
	m := New(t.TempDir(), func() {})
	defer m.Close()
	if err := m.Start(model.Node{}, model.Default().Settings); err != nil {
		t.Fatal(err)
	}
	s := await(t, m, Idle)
	if !strings.Contains(s.Error, "Xray") {
		t.Fatalf("missing useful error: %+v", s)
	}
	for range 300 {
		m.Log("line")
	}
	_, logs := m.Snapshot()
	if len(logs) != 120 {
		t.Fatalf("unbounded logs: %d", len(logs))
	}
}
