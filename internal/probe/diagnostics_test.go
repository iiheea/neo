package probe

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"
)

func TestDiagnosticMainstreamTargetsIncludeTwitterAndTwelveUniqueSites(t *testing.T) {
	targets := DiagnosticTargets()
	if len(targets) != 12 {
		t.Fatalf("want twelve mainstream services, got %d", len(targets))
	}
	seen := map[string]bool{}
	for _, target := range targets {
		u, err := url.Parse(target.URL)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || seen[u.Hostname()] {
			t.Fatalf("duplicate or invalid service: %+v", target)
		}
		seen[u.Hostname()] = true
	}
	for _, host := range []string{"x.com", "www.google.com", "www.youtube.com", "github.com", "store.steampowered.com", "www.baidu.com", "www.bilibili.com"} {
		if !seen[host] {
			t.Fatalf("mainstream service disappeared: %s", host)
		}
	}
}

func TestDiagnosticClassificationsDoNotTurnPortalOrSiteRestrictionGreen(t *testing.T) {
	for _, test := range []struct {
		required bool
		status   int
		label    string
		passed   bool
	}{
		{true, 204, "可达", true}, {true, 200, "响应异常", false},
		{false, 200, "可达", true}, {false, 302, "可达", true},
		{false, 401, "站点限制", false}, {false, 403, "站点限制", false},
		{false, 429, "站点限制", false}, {false, 500, "站点异常", false},
	} {
		label, _, ok := ClassifyDiagnostic(test.required, test.status)
		if label != test.label || ok != test.passed {
			t.Fatalf("%+v classified %s %v", test, label, ok)
		}
	}
}

func TestDiagnosticRequestsBoundConcurrencyAndDoNotFollowRedirects(t *testing.T) {
	var active, peak, followed atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/followed", 302)
			return
		}
		if r.URL.Path == "/followed" {
			followed.Add(1)
			return
		}
		n := active.Add(1)
		defer active.Add(-1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
		w.WriteHeader(204)
	}))
	defer server.Close()
	client := server.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	targets := make([]DiagnosticTarget, 12)
	for i := range targets {
		targets[i] = DiagnosticTarget{Name: "local", URL: server.URL, Requires204: true}
	}
	var seen atomic.Int32
	diagnoseTargets(context.Background(), client, targets, nil, func(r DiagnosticResult) {
		if r.Started {
			return
		}
		if !r.Passed {
			t.Error(r)
		}
		seen.Add(1)
	})
	if seen.Load() != 12 || peak.Load() > 3 || peak.Load() < 2 {
		t.Fatalf("results=%d peak=%d", seen.Load(), peak.Load())
	}
	result := diagnoseTarget(context.Background(), client, DiagnosticTarget{Name: "redirect", URL: server.URL + "/redirect"}, nil)
	if !result.Passed || result.Code != 302 || followed.Load() != 0 {
		t.Fatal("redirect followed or result misrepresented", result)
	}
}

func TestDiagnosticCancellationStopsAllWorkersAndDelivery(t *testing.T) {
	var active atomic.Int32
	started := make(chan struct{}, 3)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		active.Add(1)
		defer active.Add(-1)
		started <- struct{}{}
		<-r.Context().Done()
	}))
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	targets := make([]DiagnosticTarget, 20)
	for i := range targets {
		targets[i] = DiagnosticTarget{Name: "local", URL: server.URL, Requires204: true}
	}
	done := make(chan struct{})
	var delivered atomic.Int32
	go func() {
		defer close(done)
		diagnoseTargets(ctx, server.Client(), targets, nil, func(r DiagnosticResult) {
			if !r.Started {
				delivered.Add(1)
			}
		})
	}()
	for range 3 {
		select {
		case <-started:
		case <-time.After(time.Second):
			cancel()
			t.Fatal("worker did not start")
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("cancel did not wait for HTTP workers")
	}
	if delivered.Load() != 0 {
		t.Fatal("cancelled results were delivered")
	}
	deadline := time.Now().Add(time.Second)
	for active.Load() != 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if active.Load() != 0 {
		t.Fatal("request remained active after cancel")
	}
}
