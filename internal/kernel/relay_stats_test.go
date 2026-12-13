package kernel

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func TestStalledStatsCannotBlockSlotActivation(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		once.Do(func() { close(entered) })
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer srv.Close()
	defer close(release)
	first := New(t.TempDir(), func() {})
	s := relayCounters{slots: map[*Manager]*slotCounter{first: {client: &statsClient{http: srv.Client(), transport: srv.Client().Transport.(*http.Transport), endpoint: srv.URL}}}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); s.Query(ctx) }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("stats request did not start")
	}
	next := New(t.TempDir(), func() {})
	next.statsPort = 12345
	published := make(chan struct{})
	go func() { s.add(next); close(published) }()
	select {
	case <-published:
	case <-time.After(200 * time.Millisecond):
		cancel()
		<-done
		<-published
		t.Fatal("slot publication waited for network I/O")
	}
	cancel()
	<-done
	s.remove(first)
	s.remove(next)
}
