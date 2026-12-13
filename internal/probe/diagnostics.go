package probe

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"rain/internal/kernel"
	"rain/internal/model"
)

// Mainstream targets selected from the original diagnostic list. HTTPS headers only;
// no redirected requests, downloaded pages or weakening of TLS verification.
type DiagnosticTarget struct {
	Name, URL   string
	Requires204 bool
}

func DiagnosticTargets() []DiagnosticTarget {
	return []DiagnosticTarget{
		{"Google", "https://www.google.com/generate_204", true},
		{"YouTube", "https://www.youtube.com/", false},
		{"X / Twitter", "https://x.com/", false},
		{"GitHub", "https://github.com/", false},
		{"Microsoft", "https://www.microsoft.com/", false},
		{"Apple", "https://www.apple.com/library/test/success.html", false},
		{"维基百科", "https://www.wikipedia.org/", false},
		{"Steam", "https://store.steampowered.com/", false},
		{"百度", "https://www.baidu.com/", false},
		{"哔哩哔哩", "https://www.bilibili.com/", false},
		{"腾讯", "https://www.qq.com/", false},
		{"京东", "https://www.jd.com/", false},
	}
}

type DiagnosticResult struct {
	Index         int
	Target        DiagnosticTarget
	Code          int
	Elapsed       time.Duration
	Label, Detail string
	Passed        bool
	Err           error
	Started       bool
	Route         kernel.RouteEvidence
	Attempts      []DiagnosticAttempt
}

type DiagnosticAttempt struct {
	Code          int
	Elapsed       time.Duration
	Label, Detail string
	Err           error
}

type diagnosticRouteLookup func(context.Context, string, int) kernel.RouteEvidence

func ClassifyDiagnostic(requires204 bool, code int) (label, detail string, passed bool) {
	if requires204 {
		if code == 204 {
			return "可达", "HTTPS 204 检测成功", true
		}
		return "响应异常", "预期 HTTP 204，响应与预期不符", false
	}
	switch {
	case code >= 200 && code < 300:
		return "可达", "已收到 HTTPS 响应头", true
	case code >= 300 && code < 400:
		return "可达", "已收到 HTTPS 重定向；未跟随跳转", true
	case code == 401 || code == 403 || code == 429:
		return "站点限制", "已完成 TLS，站点限制访问；不等于网络失联", false
	default:
		return "站点异常", "已收到 HTTPS 响应，但站点返回错误状态", false
	}
}

// Diagnostics uses either the live configured ingress or one isolated exact
// node core. It never turns on system proxy/TUN or falls back to a direct dial.
func Diagnostics(ctx context.Context, node model.Node, settings model.Settings, dir string, fixed bool, live kernel.DiagnosticRouteContext, deliver func(DiagnosticResult)) error {
	budget, cancel := context.WithTimeout(ctx, 75*time.Second)
	defer cancel()
	run := func(port int) error {
		if port < 1 || port > 65535 {
			return fmt.Errorf("本地 HTTP 端口无效")
		}
		proxy := &url.URL{Scheme: "http", Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(port))}
		transport := &http.Transport{Proxy: http.ProxyURL(proxy), DialContext: (&net.Dialer{Timeout: 3 * time.Second}).DialContext, TLSHandshakeTimeout: 5 * time.Second, ResponseHeaderTimeout: 5 * time.Second, MaxResponseHeaderBytes: 32 << 10, DisableKeepAlives: true}
		defer transport.CloseIdleConnections()
		client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		lookup := live.Query
		if fixed {
			lookup = func(context.Context, string, int) kernel.RouteEvidence {
				return kernel.RouteEvidence{Path: "代理", Outbound: "proxy", Source: "独立节点配置", Detail: "独立检测内核仅配置当前节点代理出口；不继承分流或系统代理"}
			}
		}
		diagnoseTargets(budget, client, DiagnosticTargets(), lookup, deliver)
		return budget.Err()
	}
	if fixed {
		return isolatedProxy(budget, node, settings, dir, run)
	}
	// Capture the committed core ingress, not the public relay's front socket.
	// An unavailable context fails closed; never dial a stale saved port.
	return run(live.HTTPPort)
}

func diagnoseTargets(ctx context.Context, client *http.Client, targets []DiagnosticTarget, lookup diagnosticRouteLookup, deliver func(DiagnosticResult)) {
	jobs := make(chan int)
	var wg sync.WaitGroup
	for range min(3, len(targets)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for index := range jobs {
				if ctx.Err() != nil {
					return
				}
				deliver(DiagnosticResult{Index: index, Target: targets[index], Started: true})
				result := diagnoseTarget(ctx, client, targets[index], lookup)
				result.Index = index
				if ctx.Err() != nil {
					return
				}
				deliver(result)
			}
		}()
	}
send:
	for index := range targets {
		select {
		case jobs <- index:
		case <-ctx.Done():
			break send
		}
	}
	close(jobs)
	wg.Wait()
}

func diagnoseTarget(ctx context.Context, client *http.Client, target DiagnosticTarget, lookup diagnosticRouteLookup) DiagnosticResult {
	budget, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	started := time.Now()
	var result DiagnosticResult
	attempts := make([]DiagnosticAttempt, 0, 3)
	for number := 1; number <= 3; number++ {
		result = diagnoseOnce(budget, client, target, lookup)
		attempts = append(attempts, DiagnosticAttempt{Code: result.Code, Elapsed: result.Elapsed, Label: result.Label, Detail: result.Detail, Err: result.Err})
		if budget.Err() != nil || !diagnosticRetryable(result.Err) || number == 3 {
			break
		}
		timer := time.NewTimer(200 * time.Millisecond)
		select {
		case <-budget.Done():
			timer.Stop()
		case <-timer.C:
		}
		if budget.Err() != nil {
			break
		}
	}
	result.Elapsed, result.Attempts = time.Since(started), attempts
	if len(attempts) > 1 {
		if result.Passed {
			result.Detail = "复测恢复，连接有波动；" + result.Detail
		} else {
			result.Detail = fmt.Sprintf("同一网址已复测 %d 次；%s", len(attempts)-1, result.Detail)
		}
	}
	return result
}

func diagnoseOnce(ctx context.Context, client *http.Client, target DiagnosticTarget, lookup diagnosticRouteLookup) DiagnosticResult {
	result := DiagnosticResult{Target: target, Route: kernel.UnknownRoute("未取得本次路由证据")}
	attempt, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	var sourcePort atomic.Int32
	trace := &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
		if address, ok := info.Conn.LocalAddr().(*net.TCPAddr); ok {
			sourcePort.Store(int32(address.Port))
		}
	}}
	req, err := http.NewRequestWithContext(httptrace.WithClientTrace(attempt, trace), http.MethodGet, target.URL, nil)
	if err != nil {
		result.Err = err
		result.Label, result.Detail = "检测异常", "检测地址无效"
		return result
	}
	req.Header.Set("Cache-Control", "no-cache, no-store")
	req.Header.Set("User-Agent", "Rain-Network-Diagnostics")
	started := time.Now()
	response, err := client.Do(req)
	result.Elapsed = time.Since(started)
	if response != nil {
		defer response.Body.Close()
	}
	if lookup != nil && ctx.Err() == nil {
		result.Route = lookup(ctx, target.URL, int(sourcePort.Load()))
	}
	if err != nil {
		result.Err = err
		result.Label = "失败"
		result.Detail = "未取得有效的 HTTPS 响应"
		if !diagnosticRetryable(err) {
			result.Detail = "HTTPS 握手或请求失败；保留系统证书校验"
		}
		if errors.Is(err, context.DeadlineExceeded) {
			result.Detail = "请求超时，未收到完整响应头"
		}
		return result
	}
	result.Code = response.StatusCode
	result.Label, result.Detail, result.Passed = ClassifyDiagnostic(target.Requires204, response.StatusCode)
	return result
}

// Retry only transient transport failures. HTTP restrictions, malformed
// responses, certificate failures and explicit cancellation are final.
func diagnosticRetryable(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	var verify *tls.CertificateVerificationError
	var unknown x509.UnknownAuthorityError
	var invalid x509.CertificateInvalidError
	var hostname x509.HostnameError
	if errors.As(err, &verify) || errors.As(err, &unknown) || errors.As(err, &invalid) || errors.As(err, &hostname) {
		return false
	}
	var op *net.OpError
	var dns *net.DNSError
	var timeout net.Error
	return (errors.As(err, &timeout) && timeout.Timeout()) || errors.As(err, &op) || errors.As(err, &dns) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, context.DeadlineExceeded)
}
