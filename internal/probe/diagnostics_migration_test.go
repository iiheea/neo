package probe

import (
	"context"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"rain/internal/kernel"
	"rain/internal/model"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type diagnosticTransport func(*http.Request) (*http.Response, error)

func (fn diagnosticTransport) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

type unreadDiagnosticBody struct{ read, closed atomic.Int32 }

func (b *unreadDiagnosticBody) Read([]byte) (int, error) {
	b.read.Add(1)
	return 0, errors.New("body must not be read")
}
func (b *unreadDiagnosticBody) Close() error { b.closed.Add(1); return nil }

func TestDiagnosticLimitedRetrySameURLHeadersOnlyAndRouteLifetime(t *testing.T) {
	body := &unreadDiagnosticBody{}
	var count atomic.Int32
	client := &http.Client{Transport: diagnosticTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != "https://example.invalid/check" || r.Header.Get("Cache-Control") != "no-cache, no-store" {
			t.Error("request changed target or cache policy")
		}
		if count.Add(1) < 3 {
			return nil, io.ErrUnexpectedEOF
		}
		return &http.Response{StatusCode: 204, Body: body, Header: make(http.Header), Request: r}, nil
	})}
	lookup := func(ctx context.Context, target string, source int) kernel.RouteEvidence {
		if body.closed.Load() != 0 {
			t.Error("closed response before rule query")
		}
		return kernel.RouteEvidence{Path: "代理", Outbound: "proxy", Source: "fixture"}
	}
	result := diagnoseTarget(context.Background(), client, DiagnosticTarget{Name: "fixture", URL: "https://example.invalid/check", Requires204: true}, lookup)
	if !result.Passed || result.Route.Path != "代理" || len(result.Attempts) != 3 || body.read.Load() != 0 || body.closed.Load() != 1 || result.Elapsed < 400*time.Millisecond {
		t.Fatal("retry or headers-only contract failed", result)
	}
}

func TestDiagnosticRestrictionsCertificatesAndMalformedResponsesNotRetried(t *testing.T) {
	for _, test := range []struct {
		name string
		code int
		err  error
	}{
		{name: "restricted", code: 403}, {name: "portal", code: 200}, {name: "server", code: 503},
		{name: "certificate", err: x509.UnknownAuthorityError{}}, {name: "invalid", err: errors.New("malformed HTTP response")},
	} {
		t.Run(test.name, func(t *testing.T) {
			calls := 0
			client := &http.Client{Transport: diagnosticTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				if test.err != nil {
					return nil, test.err
				}
				return &http.Response{StatusCode: test.code, Body: io.NopCloser(&emptyReader{})}, nil
			})}
			result := diagnoseTarget(context.Background(), client, DiagnosticTarget{URL: "https://example.invalid/", Requires204: true}, nil)
			if calls != 1 || result.Passed {
				t.Fatal("retried or accepted permanent failure", calls, result)
			}
		})
	}
}

type emptyReader struct{}

func (*emptyReader) Read([]byte) (int, error) { return 0, io.EOF }

func TestDiagnosticTLSVerificationRemainsEnabled(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	defer server.Close()
	result := diagnoseTarget(context.Background(), http.DefaultClient, DiagnosticTarget{URL: server.URL, Requires204: true}, nil)
	if result.Passed || result.Err == nil || len(result.Attempts) != 1 {
		t.Fatal("untrusted TLS accepted or retried", result)
	}
}

func TestDiagnosticStartsBeforeFinalAndNeverExceedsThreeAttempts(t *testing.T) {
	var calls atomic.Int32
	client := &http.Client{Transport: diagnosticTransport(func(r *http.Request) (*http.Response, error) { calls.Add(1); return nil, io.EOF })}
	var mu sync.Mutex
	events := map[int][]bool{}
	targets := []DiagnosticTarget{{URL: "https://example.invalid/1"}, {URL: "https://example.invalid/2"}, {URL: "https://example.invalid/3"}}
	diagnoseTargets(context.Background(), client, targets, nil, func(r DiagnosticResult) {
		mu.Lock()
		defer mu.Unlock()
		events[r.Index] = append(events[r.Index], r.Started)
		if !r.Started && len(r.Attempts) != 3 {
			t.Error("wrong attempt bound")
		}
	})
	if calls.Load() != 9 {
		t.Fatal("retry bound", calls.Load())
	}
	for i := range targets {
		if len(events[i]) != 2 || !events[i][0] || events[i][1] {
			t.Fatal("missing or duplicate state transition", events)
		}
	}
}

func TestDiagnosticCancellationInterruptsRetryDelayAndRouteObserver(t *testing.T) {
	for _, route := range []bool{false, true} {
		ctx, cancel := context.WithCancel(context.Background())
		entered := make(chan struct{})
		done := make(chan struct{})
		client := &http.Client{Transport: diagnosticTransport(func(r *http.Request) (*http.Response, error) {
			if !route {
				close(entered)
			}
			return nil, io.EOF
		})}
		var lookup diagnosticRouteLookup
		if route {
			lookup = func(ctx context.Context, _ string, _ int) kernel.RouteEvidence {
				close(entered)
				<-ctx.Done()
				return kernel.UnknownRoute("cancelled")
			}
		}
		go func() {
			defer close(done)
			diagnoseTarget(ctx, client, DiagnosticTarget{URL: "https://example.invalid/"}, lookup)
		}()
		<-entered
		cancel()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("cancel did not join retry or route observer")
		}
	}
}

func TestDiagnosticMissingLiveContextNeverFallsBackToSavedOrDirect(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests.Add(1) }))
	defer server.Close()
	settings := model.Default().Settings
	settings.HTTPPort = server.Listener.Addr().(*net.TCPAddr).Port
	err := Diagnostics(context.Background(), model.Node{}, settings, t.TempDir(), false, kernel.DiagnosticRouteContext{}, func(DiagnosticResult) { t.Error("unexpected event") })
	if err == nil || requests.Load() != 0 {
		t.Fatal("fell back to saved or direct ingress")
	}
}
