package network

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// DNS success alone does not establish that the TUN TCP/TLS path works.
// These one-shot requests share startup's existing deadline, ignore system
// proxy settings and retain normal certificate validation. No retry loop.
func waitTUNTrafficReadiness(ctx context.Context, done <-chan struct{}, log func(string)) error {
	transport := &http.Transport{Proxy: nil, DisableKeepAlives: true, TLSHandshakeTimeout: 3 * time.Second, MaxResponseHeaderBytes: 8192}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return waitTUNHTTPSReadiness(ctx, done, client, []string{"https://cp.cloudflare.com/generate_204", "https://www.gstatic.com/generate_204"}, log)
}

func waitTUNHTTPSReadiness(ctx context.Context, done <-chan struct{}, client *http.Client, targets []string, log func(string)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(targets) == 0 {
		return errors.New("TUN HTTPS 检查目标为空")
	}
	workerCtx, cancel := context.WithCancel(ctx)
	var jobs sync.WaitGroup
	results := make(chan error, len(targets))
	for _, target := range targets {
		jobs.Add(1)
		go func(target string) {
			defer jobs.Done()
			request, e := http.NewRequestWithContext(workerCtx, http.MethodGet, target, nil)
			if e == nil {
				var response *http.Response
				response, e = client.Do(request)
				if response != nil {
					response.Body.Close()
					if e == nil && response.StatusCode != http.StatusNoContent {
						e = fmt.Errorf("HTTP %d", response.StatusCode)
					}
				}
			}
			results <- e
		}(target)
	}
	defer func() { cancel(); jobs.Wait() }()
	started := time.Now()
	var failures []error
	for range targets {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-done:
			return errTUNExitedDuringReadiness
		case err := <-results:
			if err == nil {
				if e := ctx.Err(); e != nil {
					return e
				}
				select {
				case <-done:
					return errTUNExitedDuringReadiness
				default:
				}
				if log != nil {
					log(fmt.Sprintf("[TUN] 实际 HTTPS 通路就绪，%dms", time.Since(started).Milliseconds()))
				}
				return nil
			}
			failures = append(failures, err)
		}
	}
	return fmt.Errorf("TUN HTTPS 通路未就绪：%w", errors.Join(failures...))
}
