package probe

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestExitParsingDoesNotInventIPOrCountry(t *testing.T) {
	for _, body := range []string{"ip=127.0.0.1\nloc=JP", "ip=10.0.0.1", "ip=100.64.1.1", "ip=192.0.2.1", "ip=2001:db8::1", "ip=::ffff:8.8.8.8", "ip=fe80::1%eth0", "ip=0.2.3.4", "{}", "<html>login</html>", `{"ip":false}`} {
		if result, err := parseExit(body); err == nil {
			t.Fatalf("accepted unconfirmed exit %q: %+v", body, result)
		}
	}
	for _, body := range []string{"ip=8.8.8.8\nloc=JP", `{"ip":"2606:4700:4700::1111"}`, "ip=8.8.8.8\nloc=XX", "ip=8.8.8.8\nloc=Japan"} {
		result, err := parseExit(body)
		if err != nil || result.IP == "" {
			t.Fatalf("valid observed exit rejected: %+v, %v", result, err)
		}
		if !strings.Contains(body, "loc=JP") && result.Country != "" {
			t.Fatal("country invented from incomplete provider response")
		}
	}
}

func TestExitRequestAlwaysUsesExplicitProxyAndDoesNotFallBack(t *testing.T) {
	var direct, proxied atomic.Int32
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		direct.Add(1)
		io.WriteString(w, `{"ip":"1.1.1.1"}`)
	}))
	defer destination.Close()
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxied.Add(1)
		if strings.Contains(r.URL.Path, "/region/") {
			io.WriteString(w, `{"ip":"8.8.8.8","country":"US"}`)
			return
		}
		if strings.TrimSuffix(r.URL.String(), "/") != destination.URL {
			t.Errorf("unexpected proxy request %s", r.URL)
		}
		io.WriteString(w, "ip=8.8.8.8\nloc=US")
	}))
	defer proxy.Close()
	u, _ := url.Parse(proxy.URL)
	port, _ := strconv.Atoi(u.Port())
	old := exitTargets
	oldRegion := exitRegionEndpoint
	exitRegionEndpoint = destination.URL + "/region/"
	exitTargets = []string{destination.URL}
	t.Cleanup(func() { exitTargets = old; exitRegionEndpoint = oldRegion })
	result, err := CheckExit(context.Background(), port)
	if err != nil || result.IP != "8.8.8.8" || !result.RegionVerified || proxied.Load() != 2 || direct.Load() != 0 {
		t.Fatalf("exit did not use the exact session proxy: %+v, %v, proxy %d direct %d", result, err, proxied.Load(), direct.Load())
	}
	proxy.Close()
	if _, err := CheckExit(context.Background(), port); err == nil || direct.Load() != 0 {
		t.Fatal("failed proxy fell back to direct access")
	}
}

type exitRoundTripper func(*http.Request) (*http.Response, error)

func (f exitRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestExitFallbackCancellationAndResponseLimit(t *testing.T) {
	var calls atomic.Int32
	client := &http.Client{Transport: exitRoundTripper(func(r *http.Request) (*http.Response, error) {
		code, body := 200, `{"ip":"1.1.1.1"}`
		if calls.Add(1) == 1 {
			code, body = 503, "outage"
		}
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}, nil
	})}
	result, err := checkExit(context.Background(), client, []string{"https://first.invalid", "https://second.invalid"})
	if err != nil || result.Source != "https://second.invalid" || result.Country != "" || calls.Load() != 2 {
		t.Fatalf("fallback failed or reused the previous country: %+v %v", result, err)
	}
	client.Transport = exitRoundTripper(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("ip=8.8.8.8\n" + strings.Repeat("x", 8193)))}, nil
	})
	if _, err := queryExit(context.Background(), client, "https://large.invalid"); err == nil {
		t.Fatal("oversized response accepted")
	}
	client.Transport = exitRoundTripper(func(r *http.Request) (*http.Response, error) {
		<-r.Context().Done()
		return nil, r.Context().Err()
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := checkExit(ctx, client, []string{"https://waiting.invalid"}); done <- err }()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancel was lost: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancel did not interrupt verification")
	}
}

func TestExitKeepsTLSVerificationAndRejectsRedirect(t *testing.T) {
	tlsServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `{"ip":"8.8.8.8"}`) }))
	defer tlsServer.Close()
	client := &http.Client{Transport: &http.Transport{Proxy: nil}}
	defer client.CloseIdleConnections()
	if _, err := queryExit(context.Background(), client, tlsServer.URL); err == nil {
		t.Fatal("untrusted TLS certificate accepted")
	}
	var followed atomic.Bool
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			http.Redirect(w, r, "/login", http.StatusFound)
			return
		}
		followed.Store(true)
		io.WriteString(w, `{"ip":"8.8.8.8"}`)
	}))
	defer redirect.Close()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if _, err := queryExit(context.Background(), client, redirect.URL); err == nil || followed.Load() {
		t.Fatal("redirect was treated as valid exit data")
	}
}
