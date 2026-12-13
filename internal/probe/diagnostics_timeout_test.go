package probe

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// Exercise net/http's actual TLS timeout error, rather than a substitute
// net.OpError. The first TCP peer stalls TLS; the next is a trusted local TLS
// server. No system proxy, public network or certificate bypass is involved.
func TestDiagnosticTLSHandshakeTimeoutRetriesAndRecovers(t *testing.T) {
	stalled, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer stalled.Close()
	stop := make(chan struct{})
	defer close(stop)
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, e := stalled.Accept()
		if e != nil {
			return
		}
		defer conn.Close()
		<-stop
	}()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	defer server.Close()
	transport := server.Client().Transport.(*http.Transport).Clone()
	defer transport.CloseIdleConnections()
	transport.TLSHandshakeTimeout = 60 * time.Millisecond
	var calls atomic.Int32
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if calls.Add(1) == 1 {
			address = stalled.Addr().String()
		}
		return (&net.Dialer{}).DialContext(ctx, network, address)
	}
	client := &http.Client{Transport: transport}
	result := diagnoseTarget(context.Background(), client, DiagnosticTarget{URL: server.URL, Requires204: true}, nil)
	if len(result.Attempts) == 0 {
		t.Fatal("missing attempt evidence")
	}
	first := result.Attempts[0].Err
	var timeout net.Error
	if !errors.As(first, &timeout) || !timeout.Timeout() {
		t.Fatalf("did not reproduce TLS timeout: %T %v", first, first)
	}
	for e := first; e != nil; e = errors.Unwrap(e) {
		t.Logf("error chain: %T", e)
	}
	if !result.Passed || len(result.Attempts) != 2 || calls.Load() != 2 {
		t.Fatalf("TLS timeout incorrectly final: calls=%d attempts=%d passed=%v retryable=%v error=%v", calls.Load(), len(result.Attempts), result.Passed, diagnosticRetryable(first), result.Err)
	}
}
