package network

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

type readinessTransport func(*http.Request) (*http.Response, error)

func (f readinessTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestTUNHTTPSReadinessRequiresReal204AndCertificate(t *testing.T) {
	for _, code := range []int{200, 204, 302, 500} {
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(code) }))
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		err := waitTUNHTTPSReadiness(ctx, nil, server.Client(), []string{server.URL}, nil)
		cancel()
		if (err == nil) != (code == 204) {
			t.Fatal("wrong readiness status", code, err)
		}
		ctx, cancel = context.WithTimeout(context.Background(), time.Second)
		if err = waitTUNHTTPSReadiness(ctx, nil, http.DefaultClient, []string{server.URL}, nil); err == nil {
			t.Fatal("untrusted TLS accepted")
		}
		cancel()
		server.Close()
	}
}

func TestTUNHTTPSReadinessCancelsAndJoinsSibling(t *testing.T) {
	entered := make(chan struct{})
	var joined atomic.Bool
	client := &http.Client{Transport: readinessTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "slow.invalid" {
			close(entered)
			<-r.Context().Done()
			joined.Store(true)
			return nil, r.Context().Err()
		}
		<-entered
		return &http.Response{StatusCode: 204, Body: http.NoBody, Header: http.Header{}}, nil
	})}
	if err := waitTUNHTTPSReadiness(context.Background(), nil, client, []string{"https://slow.invalid", "https://ready.invalid"}, nil); err != nil || !joined.Load() {
		t.Fatal("did not join sibling", err)
	}
}

func TestTUNHTTPSReadinessCancellationAndBridgeDeath(t *testing.T) {
	for _, reason := range []string{"cancel", "exit"} {
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		entered := make(chan struct{})
		var joined atomic.Bool
		client := &http.Client{Transport: readinessTransport(func(r *http.Request) (*http.Response, error) {
			close(entered)
			<-r.Context().Done()
			joined.Store(true)
			return nil, r.Context().Err()
		})}
		result := make(chan error, 1)
		go func() { result <- waitTUNHTTPSReadiness(ctx, done, client, []string{"https://blocked.invalid"}, nil) }()
		<-entered
		want := error(context.Canceled)
		if reason == "cancel" {
			cancel()
		} else {
			close(done)
			want = errTUNExitedDuringReadiness
		}
		select {
		case err := <-result:
			if !errors.Is(err, want) || !joined.Load() {
				t.Fatal("lost cancellation or worker", err)
			}
		case <-time.After(time.Second):
			t.Fatal("cleanup blocked")
		}
		cancel()
	}
}
