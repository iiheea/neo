//go:build windows

package client

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strconv"
	"sync"
	"testing"
	"time"
)

// Failure-only diagnostics do not change the original assertion or its result.
// All targets are public health URLs; account/node identities are not logged.
func controllerProxyFailureTrace(t *testing.T, report map[string]any, port int) {
	t.Helper()
	var results []map[string]any
	for _, host := range []string{"www.google.com", "cp.cloudflare.com", "www.baidu.com"} {
		func() {
			started := time.Now()
			var mu sync.Mutex
			events := []map[string]any{}
			mark := func(stage string, err error) {
				mu.Lock()
				defer mu.Unlock()
				item := map[string]any{"stage": stage, "ms": time.Since(started).Milliseconds()}
				if err != nil {
					item["error"] = err.Error()
				}
				events = append(events, item)
			}
			proxyURL := &url.URL{Scheme: "http", Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(port))}
			tr := &http.Transport{Proxy: http.ProxyURL(proxyURL), DialContext: (&net.Dialer{Timeout: 2 * time.Second}).DialContext, TLSHandshakeTimeout: 3 * time.Second, ResponseHeaderTimeout: 3 * time.Second, DisableKeepAlives: true}
			defer tr.CloseIdleConnections()
			trace := &httptrace.ClientTrace{
				ConnectStart:         func(_, _ string) { mark("local_proxy_tcp_start", nil) },
				ConnectDone:          func(_, _ string, e error) { mark("local_proxy_tcp_done", e) },
				TLSHandshakeStart:    func() { mark("target_tls_start", nil) },
				TLSHandshakeDone:     func(_ tls.ConnectionState, e error) { mark("target_tls_done", e) },
				GotFirstResponseByte: func() { mark("response_first_byte", nil) },
			}
			ctx, cancel := context.WithTimeout(httptrace.WithClientTrace(context.Background(), trace), 8*time.Second)
			defer cancel()
			path := "/generate_204"
			if host == "www.baidu.com" {
				path = "/"
			}
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+host+path, nil)
			response, err := (&http.Client{Transport: tr}).Do(req)
			item := map[string]any{"host": host, "elapsed_ms": time.Since(started).Milliseconds()}
			if err != nil {
				item["error"] = err.Error()
			} else {
				item["http"] = response.StatusCode
				io.Copy(io.Discard, io.LimitReader(response.Body, 1024))
				response.Body.Close()
			}
			mu.Lock()
			item["events"] = events
			mu.Unlock()
			results = append(results, item)
		}()
	}
	report["failed_baseline_proxy_trace"] = results
}
