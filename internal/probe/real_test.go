package probe

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"rain/internal/model"
)

func TestActualXrayProbeRejectsTCPOnlyAndStopsCleanly(t *testing.T) {
	exe := os.Getenv("RAIN_XRAY_TEST")
	if exe == "" {
		t.Skip("set RAIN_XRAY_TEST to the independent Xray executable")
	}
	var forwarded atomic.Int32
	var reject atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, reader, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(3 * time.Second))
		io.WriteString(conn, "HTTP/1.1 200 Connection established\r\n\r\n")
		if _, err := http.ReadRequest(reader.Reader); err != nil {
			return
		}
		forwarded.Add(1)
		if reject.Load() {
			io.WriteString(conn, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
			return
		}
		io.WriteString(conn, "HTTP/1.1 204 No Content\r\nConnection: close\r\n\r\n")
	}))
	defer upstream.Close()
	u, _ := url.Parse(upstream.URL)
	port, _ := strconv.Atoi(u.Port())
	node := model.Node{Protocol: "http", Server: "127.0.0.1", Port: port, Name: "local verification"}
	settings := model.Default().Settings
	settings.KernelPath = exe
	dir := t.TempDir()
	targets := []string{"http://rain-probe-test.invalid/generate_204"}
	delay, err := realNode(context.Background(), node, settings, dir, targets)
	// One valid request warms the connection; a second supplies the measured
	// result. Both must traverse the actual core (not only its TCP listener).
	if err != nil || delay <= 0 || forwarded.Load() != 2 {
		t.Fatalf("request did not pass through the real core: delay %v error %v hits %d", delay, err, forwarded.Load())
	}
	// The same port still accepts a TCP handshake while the actual proxy request
	// now fails. Real testing must report failure rather than a green delay.
	reject.Store(true)
	conn, err := net.DialTimeout("tcp", u.Host, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
	if _, err := realNode(context.Background(), node, settings, dir, targets); err == nil {
		t.Fatal("TCP-only reachable proxy was treated as usable")
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 0 {
		t.Fatalf("temporary probe sessions survived completion: %v %v", files, err)
	}
}

func TestActualXrayProbeCancellationStopsInFlightRequest(t *testing.T) {
	exe := os.Getenv("RAIN_XRAY_TEST")
	if exe == "" {
		t.Skip("set RAIN_XRAY_TEST to the independent Xray executable")
	}
	entered, release := make(chan struct{}, 1), make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(5 * time.Second))
		io.WriteString(conn, "HTTP/1.1 200 Connection established\r\n\r\n")
		if _, err := http.ReadRequest(bufio.NewReader(conn)); err != nil {
			return
		}
		select {
		case entered <- struct{}{}:
		default:
		}
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer upstream.Close()
	defer close(release)
	u, _ := url.Parse(upstream.URL)
	port, _ := strconv.Atoi(u.Port())
	settings := model.Default().Settings
	settings.KernelPath = exe
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	dir := t.TempDir()
	go func() {
		_, err := realNode(ctx, model.Node{Protocol: "http", Server: "127.0.0.1", Port: port}, settings, dir, []string{"http://rain-probe-test.invalid/generate_204"})
		done <- err
	}()
	select {
	case <-entered:
	case <-time.After(8 * time.Second):
		t.Fatal("test request never reached the isolated proxy")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancellation was not preserved: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancel did not stop request and owned core")
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 0 {
		t.Fatal("cancelled probe left session files")
	}
}

func TestRealProbeCancelledBatchDoesNotStartKernel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	dir := t.TempDir()
	Real(ctx, []model.Node{{ID: "a"}, {ID: "b"}, {ID: "c"}}, model.Default().Settings, dir, func(Result) { t.Error("result delivered after cancellation") })
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 0 {
		t.Fatal("cancelled batch created a kernel session")
	}
}

func TestDelayThroughProxyMeasuresSuccessfulRequestAndRejectsPortal(t *testing.T) {
	var requests atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Host == "first.invalid" {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		time.Sleep(60 * time.Millisecond)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer proxy.Close()
	proxyURL, err := url.Parse(proxy.URL)
	if err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{Proxy: http.ProxyURL(proxyURL), DisableKeepAlives: true}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	elapsed, err := delayThroughProxy(context.Background(), client, []string{"http://first.invalid/generate_204", "http://second.invalid/generate_204"})
	if err != nil || elapsed < 50*time.Millisecond || elapsed > time.Second || requests.Load() != 6 {
		t.Fatalf("expected a warmed successful 204 request after exhausting the failed primary, got elapsed=%v error=%v requests=%d", elapsed, err, requests.Load())
	}

	portal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	defer portal.Close()
	portalURL, err := url.Parse(portal.URL)
	if err != nil {
		t.Fatal(err)
	}
	portalTransport := &http.Transport{Proxy: http.ProxyURL(portalURL), DisableKeepAlives: true}
	defer portalTransport.CloseIdleConnections()
	portalClient := &http.Client{Transport: portalTransport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	elapsed, err = delayThroughProxy(context.Background(), portalClient, []string{"http://portal.invalid/generate_204"})
	if err == nil || elapsed != 0 {
		t.Fatalf("portal response must fail without publishing latency, got elapsed=%v error=%v", elapsed, err)
	}
}

func TestDelayThroughProxyExcludesWarmupAndReusesConnection(t *testing.T) {
	var requests, connections atomic.Int32
	proxy := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if requests.Add(1) == 1 {
			time.Sleep(250 * time.Millisecond) // Simulate cold DNS/connect/TLS setup.
		} else {
			time.Sleep(20 * time.Millisecond) // Warm request on the reused connection.
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	proxy.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			connections.Add(1)
		}
	}
	proxy.Start()
	defer proxy.Close()
	proxyURL, err := url.Parse(proxy.URL)
	if err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{Proxy: http.ProxyURL(proxyURL)}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport}

	elapsed, err := delayThroughProxy(context.Background(), client, []string{"http://warm.invalid/generate_204"})
	if err != nil {
		t.Fatal(err)
	}
	if got := requests.Load(); got != 2 {
		t.Fatalf("expected one warmup and one measured request, got %d requests", got)
	}
	if got := connections.Load(); got != 1 {
		t.Fatalf("expected the measured request to reuse the warmup connection, got %d connections", got)
	}
	if elapsed < 15*time.Millisecond || elapsed >= 180*time.Millisecond {
		t.Fatalf("reported latency included cold setup or omitted the measured response: %v", elapsed)
	}
}
