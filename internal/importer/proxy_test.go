package importer

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestSubscriptionExplicitProxyAndNoDirectFallback(t *testing.T) {
	var directHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { directHits.Add(1); fmt.Fprint(w, "direct") }))
	defer target.Close()
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !r.URL.IsAbs() || r.URL.String() != target.URL+"/" {
			t.Error("request did not use explicit proxy")
		}
		w.Header().Set("subscription-userinfo", "download=123; total=456")
		fmt.Fprint(w, "proxied subscription")
	}))
	port := proxy.Listener.Addr().(*net.TCPAddr).Port
	r, err := FetchSubscriptionViaProxy(context.Background(), target.URL, port)
	if err != nil || r.Body != "proxied subscription" || r.Quota.Total == nil || *r.Quota.Total != 456 {
		t.Fatalf("proxy metadata lost: %+v %v", r, err)
	}
	proxy.Close()
	if _, err := FetchSubscriptionViaProxy(context.Background(), target.URL, port); err == nil {
		t.Fatal("failed proxy accepted")
	}
	if directHits.Load() != 0 {
		t.Fatal("connected subscription silently fell back to direct")
	}
	r, err = FetchSubscription(context.Background(), target.URL)
	if err != nil || r.Body != "direct" || directHits.Load() != 1 {
		t.Fatal("disconnected import changed", err)
	}
}
