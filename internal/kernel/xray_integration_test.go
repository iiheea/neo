package kernel

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"rain/internal/model"
	"rain/internal/platform"
)

// This optional integration check uses the actual Xray binary against a local
// SOCKS server and HTTP destination. It needs no production subscription or VPN.
func TestActualXrayHTTPThroughSOCKS(t *testing.T) {
	exe := os.Getenv("RAIN_XRAY_TEST")
	if exe == "" {
		t.Skip("set RAIN_XRAY_TEST to an Xray executable")
	}
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("rain-go-real-core-path-ok")) }))
	defer destination.Close()
	upstream, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer upstream.Close()
	var forwarded atomic.Int32
	go func() {
		for {
			c, err := upstream.Accept()
			if err != nil {
				return
			}
			go serveTestSOCKS(c, &forwarded)
		}
	}()
	p1, p2 := freePorts(t)
	s := model.Default().Settings
	s.KernelPath, s.SOCKSPort, s.HTTPPort = exe, p1, p2
	n := model.Node{ID: "local-integration", Protocol: "socks", Server: "127.0.0.1", Port: upstream.Addr().(*net.TCPAddr).Port}
	m := New(t.TempDir(), func() {})
	m.EnableTelemetry(nil)
	defer m.Close()
	if err := m.Start(n, s); err != nil {
		t.Fatal(err)
	}
	await(t, m, Running)
	memoryReader := &platform.MemoryReader{}
	memory := memoryReader.Read()
	if !memory.Host.Known || memory.KernelProcesses != 1 || !memory.Kernel.Known || memory.Kernel.Bytes == 0 {
		t.Fatalf("actual owned Xray memory missing: %+v", memory)
	}
	memoryGeneration := memory.Generation
	t.Logf("actual Xray resident private bytes=%d; UI host=%d", memory.Kernel.Bytes, memory.Host.Bytes)
	awaitTelemetry(t, m, func(v Telemetry) bool { return v.Traffic.Known })
	proxyURL, _ := url.Parse("http://127.0.0.1:" + itoa(p2))
	transport := &http.Transport{Proxy: http.ProxyURL(proxyURL)}
	defer transport.CloseIdleConnections()
	client := http.Client{Transport: transport, Timeout: 3 * time.Second}
	resp, err := client.Get(destination.URL + "/integration")
	if err != nil {
		_, logs := m.Snapshot()
		t.Fatalf("real core forwarding failed: %v; logs=%+v", err, logs)
	}
	b, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || string(b) != "rain-go-real-core-path-ok" || forwarded.Load() == 0 {
		t.Fatalf("request did not pass through real core: %q %v", b, err)
	}
	transport.CloseIdleConnections()
	v := awaitTelemetry(t, m, func(v Telemetry) bool {
		return v.Traffic.Download > 0 && len(v.Days) > 0
	})
	if v.Days[0].Download == 0 {
		t.Fatalf("actual bytes not counted %+v", v)
	}
	t.Logf("real Xray counters up=%d down=%d, recorded day down=%d", v.Traffic.Upload, v.Traffic.Download, v.Days[0].Download)
	m.Stop()
	await(t, m, Idle)
	memory = memoryReader.Read()
	if memory.KernelProcesses != 0 || memory.Kernel.Bytes != 0 || memory.Generation == memoryGeneration {
		t.Fatalf("stopped Xray retained in memory total: %+v", memory)
	}
	if m.Telemetry().Traffic.Known {
		t.Fatal("stopped session remained live")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if c, err := (&net.Dialer{}).DialContext(ctx, "tcp4", "127.0.0.1:"+itoa(p2)); err == nil {
		c.Close()
		t.Fatal("listener survived Stop")
	}
	before := m.Telemetry()
	stoppedMemoryGeneration := memory.Generation
	if err := m.Start(n, s); err != nil {
		t.Fatal(err)
	}
	await(t, m, Running)
	memory = memoryReader.Read()
	if memory.Generation == stoppedMemoryGeneration || memory.KernelProcesses != 1 || !memory.Kernel.Known || memory.Kernel.Bytes == 0 {
		t.Fatalf("restarted Xray memory not rebound: %+v", memory)
	}
	initial := awaitTelemetry(t, m, func(v Telemetry) bool { return v.Traffic.Known })
	if initial.Traffic.Upload != 0 || initial.Traffic.Download != 0 || initial.Traffic.Version <= before.Traffic.Version {
		t.Fatalf("reused old session %+v", initial.Traffic)
	}
	resp, err = client.Get(destination.URL + "/tail")
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	transport.CloseIdleConnections()
	// Stop immediately, before the next 1s tick: the final read must save it.
	m.Stop()
	await(t, m, Idle)
	after := m.Telemetry()
	if len(after.Days) == 0 || after.Days[0].Download <= before.Days[0].Download {
		t.Fatal("lost final short-request bytes")
	}
	ledger := loadUsage(m.dir, nil)
	if ledger.readError != nil || ledger.days[0].Download != after.Days[0].Download {
		t.Fatal("shutdown ledger did not persist")
	}
}

func awaitTelemetry(t *testing.T, m *Manager, ready func(Telemetry) bool) Telemetry {
	t.Helper()
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		v := m.Telemetry()
		if ready(v) {
			return v
		}
		time.Sleep(20 * time.Millisecond)
	}
	_, logs := m.Snapshot()
	t.Fatalf("telemetry did not arrive: %+v logs=%+v", m.Telemetry(), logs)
	return Telemetry{}
}

func serveTestSOCKS(c net.Conn, forwarded *atomic.Int32) {
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	header := make([]byte, 2)
	if _, err := io.ReadFull(c, header); err != nil || header[0] != 5 {
		return
	}
	methods := make([]byte, int(header[1]))
	if _, err := io.ReadFull(c, methods); err != nil {
		return
	}
	c.Write([]byte{5, 0})
	req := make([]byte, 4)
	if _, err := io.ReadFull(c, req); err != nil {
		return
	}
	if req[1] == 3 {
		serveTestUDPEcho(c)
		return
	}
	if req[1] != 1 {
		return
	}
	var host string
	switch req[3] {
	case 1:
		b := make([]byte, 4)
		if _, err := io.ReadFull(c, b); err != nil {
			return
		}
		host = net.IP(b).String()
	case 4:
		b := make([]byte, 16)
		if _, err := io.ReadFull(c, b); err != nil {
			return
		}
		host = net.IP(b).String()
	case 3:
		l := make([]byte, 1)
		if _, err := io.ReadFull(c, l); err != nil {
			return
		}
		b := make([]byte, l[0])
		if _, err := io.ReadFull(c, b); err != nil {
			return
		}
		host = string(b)
	default:
		return
	}
	p := make([]byte, 2)
	if _, err := io.ReadFull(c, p); err != nil {
		return
	}
	// A test server must never be usable as an open proxy.
	if host != "127.0.0.1" && host != "::1" {
		return
	}
	dest, err := net.DialTimeout("tcp", net.JoinHostPort(host, itoa(int(binary.BigEndian.Uint16(p)))), time.Second)
	if err != nil {
		return
	}
	defer dest.Close()
	c.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 0})
	forwarded.Add(1)
	finish := make(chan struct{})
	go func() { io.Copy(dest, c); close(finish) }()
	io.Copy(c, dest)
	c.Close()
	dest.Close()
	<-finish
}

// Xray itself owns the public TCP/UDP listeners. The upstream test peer only
// echoes UDP payloads for a loopback destination; it cannot proxy the internet.
func TestActualXrayPublicSOCKSAndUDP(t *testing.T) {
	exe := os.Getenv("RAIN_XRAY_TEST")
	if exe == "" {
		t.Skip("set RAIN_XRAY_TEST")
	}
	peer, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	var forwarded atomic.Int32
	go func() {
		for {
			c, e := peer.Accept()
			if e != nil {
				return
			}
			go serveTestSOCKS(c, &forwarded)
		}
	}()
	p1, p2 := freePorts(t)
	settings := model.Default().Settings
	settings.KernelPath, settings.SOCKSPort, settings.HTTPPort = exe, p1, p2
	node := model.Node{ID: "local-udp", Protocol: "socks", Server: "127.0.0.1", Port: peer.Addr().(*net.TCPAddr).Port}
	m := New(t.TempDir(), func() {})
	m.EnableTelemetry(nil)
	defer m.Close()
	if err = m.Start(node, settings); err != nil {
		t.Fatal(err)
	}
	await(t, m, Running)
	// The generated session keeps the configured ingress ports, no Go middle hop.
	dirs, _ := filepath.Glob(filepath.Join(m.dir, "session-*", "config.json"))
	if len(dirs) != 1 {
		t.Fatalf("session config missing: %v", dirs)
	}
	var config struct {
		Inbounds []struct {
			Port     int
			Protocol string
		}
	}
	raw, _ := os.ReadFile(dirs[0])
	if json.Unmarshal(raw, &config) != nil {
		t.Fatal("invalid config")
	}
	if len(config.Inbounds) != 3 || config.Inbounds[0].Port != p1 || config.Inbounds[1].Port != p2 {
		t.Fatal("public ingress no longer direct", config)
	}
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("socks-direct-ok")) }))
	defer destination.Close()
	proxy, _ := url.Parse("socks5://127.0.0.1:" + itoa(p1))
	tr := &http.Transport{Proxy: http.ProxyURL(proxy)}
	defer tr.CloseIdleConnections()
	cl := http.Client{Transport: tr, Timeout: 3 * time.Second}
	res, err := cl.Get(destination.URL)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(res.Body)
	res.Body.Close()
	tr.CloseIdleConnections()
	if err != nil || string(data) != "socks-direct-ok" {
		t.Fatal("SOCKS roundtrip", err, string(data))
	}
	control, err := net.DialTimeout("tcp4", "127.0.0.1:"+itoa(p1), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer control.Close()
	control.SetDeadline(time.Now().Add(3 * time.Second))
	control.Write([]byte{5, 1, 0})
	var greeting [2]byte
	if _, err = io.ReadFull(control, greeting[:]); err != nil || greeting != [2]byte{5, 0} {
		t.Fatal("greeting", err)
	}
	control.Write([]byte{5, 3, 0, 1, 0, 0, 0, 0, 0, 0})
	var reply [10]byte
	if _, err = io.ReadFull(control, reply[:]); err != nil || reply[1] != 0 {
		t.Fatal("UDP associate", err, reply)
	}
	udpPort := int(binary.BigEndian.Uint16(reply[8:]))
	socket, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: udpPort})
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	packet := append([]byte{0, 0, 0, 1, 127, 0, 0, 1, 0, 53}, []byte("real-xray-udp-roundtrip")...)
	socket.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err = socket.Write(packet); err != nil {
		t.Fatal(err)
	}
	buffer := make([]byte, 1024)
	n, err := socket.Read(buffer)
	if err != nil || !bytes.Equal(buffer[:n], packet) {
		t.Fatalf("UDP roundtrip %v %x", err, buffer[:n])
	}
	control.Close()
	socket.Close()
	m.Stop()
	await(t, m, Idle)
	for _, network := range []string{"tcp4", "udp4"} {
		if network == "tcp4" {
			l, e := net.Listen(network, "127.0.0.1:"+itoa(p1))
			if e != nil {
				t.Fatal("TCP listener survived", e)
			}
			l.Close()
		} else {
			l, e := net.ListenPacket(network, "127.0.0.1:"+itoa(p1))
			if e != nil {
				t.Fatal("UDP listener survived", e)
			}
			l.Close()
		}
	}
}

func serveTestUDPEcho(c net.Conn) {
	// The client's UDP association address is unspecified IPv4 in this test.
	var ignored [6]byte
	if _, err := io.ReadFull(c, ignored[:]); err != nil {
		return
	}
	udp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return
	}
	defer udp.Close()
	endpoint := udp.LocalAddr().(*net.UDPAddr)
	reply := []byte{5, 0, 0, 1, 127, 0, 0, 1, byte(endpoint.Port >> 8), byte(endpoint.Port)}
	if _, err = c.Write(reply); err != nil {
		return
	}
	done := make(chan struct{})
	go func() { defer close(done); io.Copy(io.Discard, c); udp.Close() }()
	buffer := make([]byte, 2048)
	for {
		udp.SetReadDeadline(time.Now().Add(3 * time.Second))
		n, from, e := udp.ReadFromUDP(buffer)
		if e != nil {
			break
		}
		if n > 10 && bytes.Equal(buffer[:10], []byte{0, 0, 0, 1, 127, 0, 0, 1, 0, 53}) {
			udp.WriteToUDP(buffer[:n], from)
		}
	}
	c.Close()
	<-done
}
