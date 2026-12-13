package probe

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestConnectivityNeedsOneResponseAndJoinsCancelledPeer(t *testing.T) {
	var calls, workers atomic.Int32
	slowStarted := make(chan struct{})
	client := &http.Client{Transport: exitRoundTripper(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		workers.Add(1)
		defer workers.Add(-1)
		if r.URL.Host == "slow.invalid" {
			close(slowStarted)
			<-r.Context().Done()
			return nil, r.Context().Err()
		}
		<-slowStarted
		return &http.Response{StatusCode: 204, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
	})}
	started := time.Now()
	if err := connectivityThroughProxy(context.Background(), client, []string{"https://slow.invalid", "https://good.invalid"}); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 || workers.Load() != 0 || time.Since(started) > time.Second {
		t.Fatal("health warmed up, resampled or leaked a cancelled worker")
	}
}

func TestConnectivityRejectsPortalAndPreservesCancellation(t *testing.T) {
	client := &http.Client{Transport: exitRoundTripper(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("portal")), Header: http.Header{}}, nil
	})}
	if err := connectivityThroughProxy(context.Background(), client, []string{"https://portal.invalid"}); err == nil {
		t.Fatal("portal accepted as connectivity")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	client.Transport = exitRoundTripper(func(r *http.Request) (*http.Response, error) { return nil, r.Context().Err() })
	if err := connectivityThroughProxy(ctx, client, []string{"https://cancel.invalid"}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := connectivityThroughProxy(context.Background(), client, nil); err == nil {
		t.Fatal("empty targets accepted")
	}
}
