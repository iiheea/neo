package probe

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"sync"
	"time"

	"rain/internal/kernel"
	"rain/internal/model"
)

var delayTargets = []string{"https://cp.cloudflare.com/generate_204", "https://www.google.com/generate_204"}

// CheckNodeConnectivity validates a proposed switch without touching the
// running ingress, saved selection, routing mode, system proxy or TUN.
func CheckNodeConnectivity(ctx context.Context, n model.Node, s model.Settings, dir string) error {
	_, err := realNode(ctx, n, s, dir, delayTargets)
	return err
}

// Real checks an actual HTTPS request through each node's isolated Xray ingress.
// Two bounded workers avoid launching one core per node at once. A TCP listener
// accepting a handshake is never considered proof that the proxy works.
func Real(ctx context.Context, nodes []model.Node, settings model.Settings, dir string, deliver func(Result)) {
	jobs := make(chan model.Node)
	var wg sync.WaitGroup
	for range min(2, len(nodes)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := range jobs {
				if ctx.Err() != nil {
					return
				}
				delay, err := realNode(ctx, n, settings, dir, delayTargets)
				if ctx.Err() != nil {
					return
				}
				deliver(Result{ID: n.ID, Delay: delay, Err: err})
			}
		}()
	}
send:
	for _, n := range nodes {
		select {
		case jobs <- n:
		case <-ctx.Done():
			break send
		}
	}
	close(jobs)
	wg.Wait()
}

func realNode(ctx context.Context, node model.Node, settings model.Settings, dir string, targets []string) (time.Duration, error) {
	var elapsed time.Duration
	err := isolatedProxy(ctx, node, settings, dir, func(port int) error {
		proxy := &url.URL{Scheme: "http", Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(port))}
		transport := &http.Transport{
			Proxy: http.ProxyURL(proxy), DialContext: (&net.Dialer{Timeout: time.Second}).DialContext,
			TLSHandshakeTimeout: 4 * time.Second, ResponseHeaderTimeout: 4 * time.Second,
			MaxResponseHeaderBytes: 8192, MaxIdleConnsPerHost: 2, MaxConnsPerHost: 2,
		}
		defer transport.CloseIdleConnections()
		client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		var requestErr error
		elapsed, requestErr = delayThroughProxy(ctx, client, targets)
		return requestErr
	})
	return elapsed, err
}

// isolatedProxy never inherits system/TUN/routing preferences. Both latency and
// exit verification must prove this exact node, including in direct mode.
func isolatedProxy(ctx context.Context, node model.Node, settings model.Settings, dir string, request func(int) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	ports, err := temporaryPorts()
	if err != nil {
		return err
	}
	settings.SOCKSPort, settings.HTTPPort = ports[0], ports[1]
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	work, err := os.MkdirTemp(dir, "probe-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work) // Only the exact temporary directory created above.
	wake := make(chan struct{}, 1)
	core := kernel.New(work, func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	})
	defer core.Close()
	if err := core.Start(node, settings); err != nil {
		return err
	}
	startup := time.NewTimer(7 * time.Second)
	defer startup.Stop()
	for {
		status, _ := core.Snapshot()
		if status.Phase == kernel.Running {
			break
		}
		if status.Phase == kernel.Idle {
			if status.Error != "" {
				return errors.New(status.Error)
			}
			return errors.New("检测内核已退出")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-startup.C:
			return errors.New("检测内核启动超时")
		case <-wake:
		}
	}
	return request(settings.HTTPPort)
}

func delayThroughProxy(ctx context.Context, client *http.Client, targets []string) (time.Duration, error) {
	if len(targets) == 0 {
		return 0, errors.New("没有可用的连通性目标")
	}
	const budgetDuration = 9 * time.Second
	budget, stop := context.WithTimeout(ctx, budgetDuration)
	defer stop()
	type result struct {
		delay time.Duration
		err   error
	}
	results := make(chan result, len(targets))
	primaryFailed := make(chan struct{})
	var failedOnce sync.Once
	var workers sync.WaitGroup
	for index, target := range targets {
		workers.Add(1)
		go func(index int, target string) {
			defer workers.Done()
			if index > 0 {
				delay := budgetDuration * time.Duration(index) / time.Duration(len(targets))
				timer := time.NewTimer(delay)
				defer timer.Stop()
				select {
				case <-primaryFailed:
				case <-timer.C:
				case <-budget.Done():
					results <- result{err: budget.Err()}
					return
				}
			}
			elapsed, err := measureWarmedTarget(budget, client, target)
			if index == 0 && err != nil {
				failedOnce.Do(func() { close(primaryFailed) })
			}
			results <- result{delay: elapsed, err: err}
		}(index, target)
	}

	var last error
	for range targets {
		select {
		case result := <-results:
			if result.err == nil && result.delay > 0 {
				stop()
				workers.Wait()
				return max(time.Millisecond, result.delay), nil
			}
			last = result.err
		case <-budget.Done():
			if ctx.Err() != nil {
				last = ctx.Err()
			} else {
				last = budget.Err()
			}
			stop()
			workers.Wait()
			return 0, last
		}
	}
	stop()
	workers.Wait()
	if last == nil {
		last = errors.New("没有可用的连通性目标")
	}
	return 0, last
}

// Match Neo's established real-delay contract: the first valid request warms
// DNS, the proxy connection and TLS; only subsequent HTTPS 204 requests are
// measured. Slow nodes receive up to three samples and publish their fastest
// valid sample. Each target stays within the same bounded request budget.
func measureWarmedTarget(ctx context.Context, client *http.Client, target string) (time.Duration, error) {
	const (
		requestLimit = 4 * time.Second
		maxSamples   = 3
		stopAt       = time.Second
	)
	var best time.Duration
	var last error
	for attempt := 0; attempt <= maxSamples; attempt++ { // one warmup plus measured samples
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		requestCtx, cancel := context.WithTimeout(ctx, requestLimit)
		req, err := http.NewRequestWithContext(requestCtx, http.MethodGet, target, nil)
		if err != nil {
			cancel()
			return 0, err
		}
		req.Header.Set("Cache-Control", "no-cache, no-store")
		started := time.Now()
		response, requestErr := client.Do(req)
		elapsed := time.Since(started)
		if requestErr == nil {
			// A captive portal or login page with HTTP 200 is not a valid probe.
			if response.StatusCode != http.StatusNoContent {
				requestErr = fmt.Errorf("连通性目标返回 HTTP %d", response.StatusCode)
			}
			_, readErr := io.Copy(io.Discard, io.LimitReader(response.Body, 1024))
			_ = response.Body.Close()
			if requestErr == nil {
				requestErr = readErr
			}
		}
		cancel()
		if requestErr != nil {
			last = requestErr
			continue
		}
		if attempt == 0 { // warmup; never include this connection setup time
			continue
		}
		if best == 0 || elapsed < best {
			best = elapsed
		}
		if best <= stopAt {
			return max(time.Millisecond, best), nil
		}
	}
	if best > 0 {
		return max(time.Millisecond, best), nil
	}
	if last == nil {
		last = errors.New("连通性目标未返回有效的 HTTPS 204 响应")
	}
	return 0, last
}

func temporaryPorts() ([2]int, error) {
	var ports [2]int
	// Keep the first socket bound while choosing the second, preventing the OS
	// from handing us the same ephemeral port twice.
	first, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return ports, err
	}
	defer first.Close()
	second, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return ports, err
	}
	defer second.Close()
	ports[0], ports[1] = first.Addr().(*net.TCPAddr).Port, second.Addr().(*net.TCPAddr).Port
	return ports, nil
}
