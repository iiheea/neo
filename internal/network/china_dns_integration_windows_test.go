//go:build windows

package network

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"rain/internal/platform"
)

func chinaDNSQuestion(host string, kind uint16) []byte {
	b := []byte{0x52, 0x44, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0}
	for _, label := range strings.Split(host, ".") {
		b = append(b, byte(len(label)))
		b = append(b, label...)
	}
	b = append(b, 0)
	b = binary.BigEndian.AppendUint16(b, kind)
	return append(b, 0, 1)
}

func chinaDNSExchange(address, host string, kind uint16, timeout time.Duration) ([]byte, error) {
	c, err := net.DialTimeout("udp4", address, timeout)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(timeout))
	if _, err = c.Write(chinaDNSQuestion(host, kind)); err != nil {
		return nil, err
	}
	b := make([]byte, 4096)
	n, err := c.Read(b)
	if err != nil {
		return nil, err
	}
	return b[:n], nil
}

func startChinaDNSStub(t *testing.T, last byte) (int, *atomic.Int32) {
	t.Helper()
	conn, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	counter := new(atomic.Int32)
	go func() {
		buf := make([]byte, 4096)
		for {
			n, addr, e := conn.ReadFrom(buf)
			if e != nil {
				return
			}
			if n < 17 {
				continue
			}
			counter.Add(1)
			answer := append([]byte(nil), buf[:n]...)
			answer[2], answer[3], answer[7] = 0x81, 0x80, 1
			answer = append(answer, 0xc0, 0x0c, 0, 1, 0, 1, 0, 0, 0, 10, 0, 4, 203, 0, 113, last)
			conn.WriteTo(answer, addr)
		}
	}()
	return conn.LocalAddr().(*net.UDPAddr).Port, counter
}

// Only the ingress listener is adapted: no TUN interface, route, DNS client or
// formal account changes. The actual installed sing-box evaluates the complete
// candidate DNS rules; deterministic local resolvers identify the chosen path.
func startChinaDNSOnly(t *testing.T, cfg map[string]any, binaryPath string) string {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	cfg["inbounds"] = []any{map[string]any{"type": "direct", "tag": "isolated-dns", "listen": "127.0.0.1", "listen_port": port}}
	route := cfg["route"].(map[string]any)
	route["rules"] = []any{map[string]any{"action": "sniff"}, map[string]any{"protocol": "dns", "action": "hijack-dns"}}
	b, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "dns-only.json")
	if err = os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	cmd := exec.CommandContext(ctx, binaryPath, "run", "-c", path)
	cmd.Dir = filepath.Dir(binaryPath)
	platform.HideCommand(cmd)
	var output bytes.Buffer
	cmd.Stdout = &output
	cmd.Stderr = &output
	if err = cmd.Start(); err != nil {
		cancel()
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	t.Cleanup(func() {
		cancel()
		<-done
		if t.Failed() {
			t.Log(output.String())
		}
	})
	address := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	for deadline := time.Now().Add(4 * time.Second); time.Now().Before(deadline); {
		c, e := net.DialTimeout("tcp4", address, 50*time.Millisecond)
		if e == nil {
			c.Close()
			return address
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	err = <-done
	done <- err
	t.Fatalf("isolated DNS listener did not start: %v %s", err, output.String())
	return ""
}

func TestActualChinaDNSSelectsDirectAndRemoteWithNoSystemChanges(t *testing.T) {
	testActualChinaDNSMatrix(t, false)
}

func TestActualCompiledChinaDNSSelectsSameResolvers(t *testing.T) {
	testActualChinaDNSMatrix(t, true)
}

func testActualChinaDNSMatrix(t *testing.T, compiled bool) {
	binaryPath := os.Getenv("RAIN_SINGBOX_TEST")
	if binaryPath == "" {
		t.Skip("set RAIN_SINGBOX_TEST for actual local-only DNS routing regression")
	}
	directPort, directCount := startChinaDNSStub(t, 81)
	remotePort, remoteCount := startChinaDNSStub(t, 82)
	for _, tc := range []struct {
		mode   string
		bypass bool
		cnLast byte
	}{{"rule", true, 81}, {"rule", false, 82}, {"global", true, 82}, {"direct", true, 81}} {
		t.Run(fmt.Sprintf("%s-%v", tc.mode, tc.bypass), func(t *testing.T) {
			o := TUNOptions{Binary: binaryPath, KernelPath: filepath.Join(filepath.Dir(binaryPath), "xray.exe"), SOCKSPort: 17890, DNS: net.JoinHostPort("127.0.0.1", strconv.Itoa(directPort)), RoutingMode: tc.mode, BypassChina: tc.bypass}
			var b []byte
			var err error
			if compiled {
				tun := NewTUN(t.TempDir(), func(s string) { t.Error("unexpected compilation fallback: " + s) })
				b, err = tun.prepareConfig(context.Background(), t.TempDir(), o)
			} else {
				b, err = TUNConfig(o)
			}
			if err != nil {
				t.Fatal(err)
			}
			var cfg map[string]any
			json.Unmarshal(b, &cfg)
			for _, raw := range cfg["dns"].(map[string]any)["servers"].([]any) {
				s := raw.(map[string]any)
				if s["tag"] == "dns-remote" {
					delete(s, "detour")
					s["type"], s["server"], s["server_port"] = "udp", "127.0.0.1", remotePort
				}
			}
			address := startChinaDNSOnly(t, cfg, binaryPath)
			for _, host := range []string{"www.baidu.com", "www.qq.com", "www.bilibili.com", "www.jd.com", "www.taobao.com", "www.zhihu.com", "www.douyin.com", "www.weibo.com", "www.163.com", "www.mi.com", "www.google.com", "www.youtube.com", "x.com", "www.wikipedia.org"} {
				want := tc.cnLast
				if host == "www.google.com" || host == "www.youtube.com" || host == "x.com" || host == "www.wikipedia.org" {
					want = 82
					if tc.mode == "direct" {
						want = 81
					}
				}
				answer, e := chinaDNSExchange(address, host, 1, 2*time.Second)
				if e != nil {
					t.Fatal(host, e)
				}
				if _, e = desktopDNSWireCounts(chinaDNSQuestion(host, 1), answer); e != nil {
					t.Fatal(host, e)
				}
				if answer[len(answer)-1] != want {
					t.Fatalf("%s: got resolver .%d want .%d", host, answer[len(answer)-1], want)
				}
			}
			beforeD, beforeR := directCount.Load(), remoteCount.Load()
			answer, e := chinaDNSExchange(address, "www.baidu.com", 28, time.Second)
			if e != nil {
				t.Fatal(e)
			}
			if len(answer) < 12 || answer[3]&15 != 0 || binary.BigEndian.Uint16(answer[6:8]) != 0 {
				t.Fatal("AAAA was not empty NOERROR")
			}
			if directCount.Load() != beforeD || remoteCount.Load() != beforeR {
				t.Fatal("AAAA guard sent an upstream request")
			}
		})
	}
}

func BenchmarkChinaDNSConfigCompleteAsset(b *testing.B) {
	binaryPath := os.Getenv("RAIN_SINGBOX_TEST")
	if binaryPath == "" {
		b.Skip("set RAIN_SINGBOX_TEST for full-asset startup allocation measurement")
	}
	o := TUNOptions{Binary: binaryPath, KernelPath: filepath.Join(filepath.Dir(binaryPath), "xray.exe"), SOCKSPort: 17890, BypassChina: true}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cfg, err := TUNConfig(o)
		if err != nil {
			b.Fatal(err)
		}
		b.ReportMetric(float64(len(cfg)), "config-bytes")
	}
}
