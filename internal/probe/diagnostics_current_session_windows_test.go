//go:build windows

package probe

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"
)

// Opt-in read-only comparison against an already running user-authorized
// session. It does not create a core, switch nodes, or change ingress settings.
func TestLiveCurrentSessionDiagnosticComparison(t *testing.T) {
	if os.Getenv("RAIN_DIAGNOSTIC_COMPARE_LIVE") != "1" {
		t.Skip("explicit current-session authorization required")
	}
	var modes []struct {
		Name string
		Port int
	}
	if err := json.Unmarshal([]byte(os.Getenv("RAIN_DIAGNOSTIC_COMPARE_PORTS")), &modes); err != nil || len(modes) == 0 {
		t.Fatal("explicit observed ingress ports required")
	}
	targets := []DiagnosticTarget{}
	for _, target := range DiagnosticTargets() {
		if target.Name == "Google" || target.Name == "GitHub" {
			targets = append(targets, target)
		}
	}
	reports := []map[string]any{}
	for _, mode := range modes {
		tr := &http.Transport{DialContext: (&net.Dialer{Timeout: 3 * time.Second}).DialContext, TLSHandshakeTimeout: 5 * time.Second, ResponseHeaderTimeout: 5 * time.Second, MaxResponseHeaderBytes: 32 << 10, DisableKeepAlives: true}
		if mode.Port > 0 {
			tr.Proxy = http.ProxyURL(&url.URL{Scheme: "http", Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(mode.Port))})
		}
		client := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		var mu sync.Mutex
		items := []map[string]any{}
		diagnoseTargets(ctx, client, targets, nil, func(result DiagnosticResult) {
			if result.Started {
				return
			}
			item := map[string]any{"name": result.Target.Name, "url": result.Target.URL, "code": result.Code, "label": result.Label, "passed": result.Passed, "elapsed_ms": result.Elapsed.Milliseconds(), "attempts": len(result.Attempts), "detail": result.Detail}
			if result.Err != nil {
				item["error"] = result.Err.Error()
				item["retryable"] = diagnosticRetryable(result.Err)
				types := []string{}
				for err := result.Err; err != nil; err = errors.Unwrap(err) {
					types = append(types, fmt.Sprintf("%T", err))
				}
				item["error_chain"] = types
				var timeout net.Error
				if errors.As(result.Err, &timeout) {
					item["net_error_timeout"] = timeout.Timeout()
				}
			}
			mu.Lock()
			items = append(items, item)
			mu.Unlock()
		})
		if ctx.Err() != nil {
			t.Error("comparison budget", mode.Name, ctx.Err())
		}
		cancel()
		tr.CloseIdleConnections()
		if len(items) != len(targets) {
			t.Error("incomplete comparison", mode.Name, len(items))
		}
		reports = append(reports, map[string]any{"route": mode.Name, "port": mode.Port, "items": items})
	}
	b, err := json.MarshalIndent(reports, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(os.Getenv("RAIN_DIAGNOSTIC_COMPARE_REPORT"), b, 0600); err != nil {
		t.Fatal(err)
	}
}
