package probe

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type Exit struct {
	IP, Country, Source            string
	RegionSource, RegionNote       string
	CheckedAt                      time.Time
	RegionVerified, RegionConflict bool
}

var exitRegionEndpoint = "https://api.country.is/"

var exitTargets = []string{"https://cp.cloudflare.com/cdn-cgi/trace", "https://api64.ipify.org?format=json"}

// CheckExit uses only this session's loopback proxy. It never falls back to
// environment/system proxies or a direct request, even when the proxy fails.
// TLS uses Go's normal certificate and hostname verification.
func CheckExit(ctx context.Context, httpPort int) (Exit, error) {
	if httpPort < 1 || httpPort > 65535 {
		return Exit{}, errors.New("本地 HTTP 端口无效")
	}
	proxy := &url.URL{Scheme: "http", Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(httpPort))}
	transport := &http.Transport{
		Proxy: http.ProxyURL(proxy), DialContext: (&net.Dialer{Timeout: 2 * time.Second}).DialContext,
		TLSHandshakeTimeout: 3 * time.Second, ResponseHeaderTimeout: 3 * time.Second,
		MaxResponseHeaderBytes: 8192, DisableKeepAlives: true,
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	result, err := checkExit(ctx, client, exitTargets)
	if err != nil {
		return result, err
	}
	return verifyExitRegion(ctx, client, result, exitRegionEndpoint), nil
}

func checkExit(ctx context.Context, client *http.Client, targets []string) (Exit, error) {
	budget, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var last error
	for _, target := range targets {
		if err := budget.Err(); err != nil {
			return Exit{}, err
		}
		attempt, stop := context.WithTimeout(budget, 4*time.Second)
		result, err := queryExit(attempt, client, target)
		stop()
		if err == nil {
			return result, nil
		}
		last = err
	}
	if last == nil {
		last = errors.New("没有可用的出口查询服务")
	}
	return Exit{}, last
}

func queryExit(ctx context.Context, client *http.Client, target string) (Exit, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return Exit{}, err
	}
	req.Header.Set("Cache-Control", "no-cache, no-store")
	req.Header.Set("User-Agent", "RainGo/0.2")
	response, err := client.Do(req)
	if err != nil {
		return Exit{}, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return Exit{}, fmt.Errorf("出口服务返回 HTTP %d", response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, 8193))
	if err != nil {
		return Exit{}, err
	}
	if len(data) > 8192 {
		return Exit{}, errors.New("出口服务响应过大")
	}
	result, err := parseExit(string(data))
	if err == nil {
		result.Source = target
	}
	return result, err
}

func parseExit(body string) (Exit, error) {
	var ip, country string
	if strings.HasPrefix(strings.TrimSpace(body), "{") {
		var data struct {
			IP      string `json:"ip"`
			Country string `json:"country"`
		}
		if err := json.Unmarshal([]byte(body), &data); err != nil {
			return Exit{}, errors.New("出口服务响应无效")
		}
		ip, country = data.IP, strings.ToUpper(data.Country)
	} else {
		for _, line := range strings.Split(body, "\n") {
			key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
			if !ok {
				continue
			}
			switch key {
			case "ip":
				ip = strings.TrimSpace(value)
			case "loc":
				country = strings.ToUpper(strings.TrimSpace(value))
			}
		}
	}
	address, err := netip.ParseAddr(strings.TrimSpace(ip))
	if err != nil || !publicExit(address) {
		return Exit{}, errors.New("出口服务未返回有效公网 IP")
	}
	if len(country) != 2 || country == "XX" || country[0] < 'A' || country[0] > 'Z' || country[1] < 'A' || country[1] > 'Z' {
		country = ""
	}
	return Exit{IP: address.String(), Country: country}, nil
}

var nonPublicExit = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001:db8::/32"),
}

func publicExit(address netip.Addr) bool {
	if !address.IsGlobalUnicast() || address.IsPrivate() || address.Is4In6() || address.Zone() != "" {
		return false
	}
	for _, prefix := range nonPublicExit {
		if prefix.Contains(address) {
			return false
		}
	}
	return true
}

// Ask the second source about the observed address explicitly. Different
// per-destination egresses must never silently supply another address's region.
func verifyExitRegion(ctx context.Context, client *http.Client, observed Exit, endpoint string) Exit {
	observed.CheckedAt = time.Now()
	observed.RegionNote = "单一来源，地区未交叉确认"
	budget, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	result, err := queryExit(budget, client, endpoint+url.PathEscape(observed.IP))
	if err != nil || result.Country == "" {
		return observed
	}
	observed.RegionSource = result.Source
	if result.IP != observed.IP || (observed.Country != "" && observed.Country != result.Country) {
		observed.Country = ""
		observed.RegionConflict = true
		observed.RegionNote = "地区来源冲突，未确认"
		return observed
	}
	observed.RegionVerified = observed.Country != ""
	observed.Country = result.Country
	observed.RegionNote = "已按实际 IP 查询地区"
	if observed.RegionVerified {
		observed.RegionNote = "同一出口 IP 的两处地区资料一致"
	}
	return observed
}
