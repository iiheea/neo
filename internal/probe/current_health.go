package probe

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"
)

// CheckConnectivity tests the live session, without launching a second core
// and without querying IP/geolocation providers. Direct fallback is forbidden.
func CheckConnectivity(ctx context.Context, httpPort int) error {
	if httpPort < 1 || httpPort > 65535 {
		return fmt.Errorf("本地 HTTP 端口无效")
	}
	p := &url.URL{Scheme: "http", Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(httpPort))}
	transport := &http.Transport{Proxy: http.ProxyURL(p), DialContext: (&net.Dialer{Timeout: 2 * time.Second}).DialContext,
		TLSHandshakeTimeout: 3 * time.Second, ResponseHeaderTimeout: 3 * time.Second, MaxResponseHeaderBytes: 8192, DisableKeepAlives: true}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return connectivityThroughProxy(ctx, client, delayTargets)
}

// Health is one verified HTTPS response. Latency measurement's warmup and
// repeated samples belong only to the explicit speed-test operation.
func connectivityThroughProxy(ctx context.Context, client *http.Client, targets []string) error {
	budget, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	results := make(chan error, len(targets))
	var jobs sync.WaitGroup
	for _, target := range targets {
		jobs.Add(1)
		go func(target string) {
			defer jobs.Done()
			req, err := http.NewRequestWithContext(budget, http.MethodGet, target, nil)
			if err == nil {
				req.Header.Set("Cache-Control", "no-cache, no-store")
				var response *http.Response
				response, err = client.Do(req)
				if err == nil {
					_, readErr := io.Copy(io.Discard, io.LimitReader(response.Body, 1024))
					response.Body.Close()
					if response.StatusCode != http.StatusNoContent {
						err = fmt.Errorf("连通性目标返回 HTTP %d", response.StatusCode)
					} else {
						err = readErr
					}
				}
			}
			results <- err
		}(target)
	}
	defer jobs.Wait()
	var failures []error
	for range targets {
		select {
		case err := <-results:
			if err == nil {
				cancel()
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return nil
			}
			failures = append(failures, err)
		case <-budget.Done():
			cancel()
			return budget.Err()
		}
	}
	if len(failures) == 0 {
		return errors.New("没有可用的连通性目标")
	}
	return errors.Join(failures...)
}
