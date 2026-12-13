package kernel

// Read-only TestRoute wire contract and classification follow the original
// Neo.Core/Core/XrayRouteClient.cs and KernelRouteContext.cs. No connection
// subscription, access log, route mutation or generated RPC runtime is added.
import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type RouteEvidence struct{ Path, Outbound, Source, Detail string }

func UnknownRoute(detail string) RouteEvidence {
	return RouteEvidence{Path: "未确认", Outbound: "—", Source: "未取得内核证据", Detail: detail}
}

type DiagnosticRouteContext struct {
	HTTPPort, APIPort           int
	InboundTag, DefaultOutbound string
	SniffTLS                    bool
	OutboundTypes               map[string]string
}

func diagnosticRouteFromConfig(data []byte) *DiagnosticRouteContext {
	var cfg struct {
		Inbounds []struct {
			Tag, Protocol string
			Port          int
			Sniffing      struct{ Enabled bool }
		}
		Outbounds []struct{ Tag, Protocol string }
	}
	if json.Unmarshal(data, &cfg) != nil {
		return nil
	}
	r := &DiagnosticRouteContext{OutboundTypes: map[string]string{}}
	for _, in := range cfg.Inbounds {
		if in.Protocol == "http" {
			r.HTTPPort, r.InboundTag, r.SniffTLS = in.Port, in.Tag, in.Sniffing.Enabled
		}
		if in.Tag == "api-in" && in.Protocol == "dokodemo-door" {
			r.APIPort = in.Port
		}
	}
	for i, out := range cfg.Outbounds {
		if i == 0 {
			r.DefaultOutbound = out.Tag
		}
		r.OutboundTypes[out.Tag] = out.Protocol
	}
	if r.HTTPPort < 1 || r.HTTPPort > 65535 {
		return nil
	}
	return r
}

// Capture only a committed active slot. Retiring/prepared slots and the public
// relay listener are not substituted for the core actually being diagnosed.
func (m *Manager) DiagnosticRoute() (DiagnosticRouteContext, bool) {
	m.mu.Lock()
	running, relay, current := m.status.Phase == Running, m.relay, m.diagnosticRoute
	m.mu.Unlock()
	if !running {
		return DiagnosticRouteContext{}, false
	}
	if relay != nil {
		relay.mu.Lock()
		active, closing := relay.active, relay.closing
		relay.mu.Unlock()
		if closing || active == nil {
			return DiagnosticRouteContext{}, false
		}
		return active.core.DiagnosticRoute()
	}
	if current == nil {
		return DiagnosticRouteContext{}, false
	}
	copy := *current
	copy.OutboundTypes = make(map[string]string, len(current.OutboundTypes))
	for tag, kind := range current.OutboundTypes {
		copy.OutboundTypes[tag] = kind
	}
	return copy, true
}

func (r DiagnosticRouteContext) describe(tag, detail string) RouteEvidence {
	path := "未确认"
	switch r.OutboundTypes[tag] {
	case "freedom", "direct":
		path = "直连"
	case "blackhole", "block":
		path = "拦截"
	case "vless", "vmess", "trojan", "shadowsocks", "socks", "http", "hysteria", "hysteria2", "wireguard":
		path = "代理"
	}
	return RouteEvidence{Path: path, Outbound: tag, Source: "内核规则判定", Detail: detail}
}

func (r DiagnosticRouteContext) Query(ctx context.Context, target string, sourcePort int) RouteEvidence {
	if r.APIPort < 1 || r.APIPort > 65535 {
		return UnknownRoute("当前内核没有可用的只读路由 API")
	}
	u, err := url.Parse(target)
	if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return UnknownRoute("目标地址无效")
	}
	port := 443
	if u.Scheme == "http" {
		port = 80
	}
	if u.Port() != "" {
		port, err = strconv.Atoi(u.Port())
		if err != nil {
			return UnknownRoute("目标端口无效")
		}
	}
	payload, err := encodeDiagnosticRoute(r.InboundTag, u.Hostname(), port, sourcePort, r.SniffTLS)
	if err != nil {
		return UnknownRoute("无法编码本次路由查询")
	}
	frame := make([]byte, 5, len(payload)+5)
	binary.BigEndian.PutUint32(frame[1:5], uint32(len(payload)))
	frame = append(frame, payload...)
	queryCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	client := newStatsClient(r.APIPort)
	defer client.Close()
	endpoint := "http://127.0.0.1:" + strconv.Itoa(r.APIPort) + "/xray.app.router.command.RoutingService/TestRoute"
	req, err := http.NewRequestWithContext(queryCtx, http.MethodPost, endpoint, bytes.NewReader(frame))
	if err != nil {
		return UnknownRoute("无法构造路由请求")
	}
	req.Header.Set("Content-Type", "application/grpc")
	req.Header.Set("TE", "trailers")
	req.Header.Set("Grpc-Timeout", "2S")
	response, err := client.http.Do(req)
	if err != nil {
		return UnknownRoute("路由 API 暂不可用；未猜测出口")
	}
	defer response.Body.Close()
	if response.StatusCode != 200 || response.ProtoMajor != 2 || !strings.HasPrefix(strings.ToLower(response.Header.Get("Content-Type")), "application/grpc") {
		return UnknownRoute("路由 API 响应无效")
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, (64<<10)+1))
	if err != nil || len(body) > 64<<10 {
		return UnknownRoute("路由 API 响应不完整或超限")
	}
	status, valid := diagnosticGRPCValue(response, "Grpc-Status")
	message, messageValid := diagnosticGRPCValue(response, "Grpc-Message")
	message, err = url.PathUnescape(message)
	if !valid || !messageValid || err != nil {
		return UnknownRoute("路由 API 状态冲突或无效")
	}
	noClue := "not enough information for making a decision"
	if status == "2" && len(body) == 0 && (message == noClue || strings.HasSuffix(message, ": "+noClue)) {
		if r.DefaultOutbound != "" {
			return r.describe(r.DefaultOutbound, "当前内核明确返回规则无匹配，使用运行配置默认出口")
		}
	}
	if status != "0" {
		return UnknownRoute("路由 API 未返回可靠出口证据")
	}
	if len(body) < 5 || body[0] != 0 || int64(binary.BigEndian.Uint32(body[1:5])) != int64(len(body)-5) {
		return UnknownRoute("路由 API 帧不完整")
	}
	tag, err := decodeDiagnosticOutbound(body[5:])
	if err != nil || tag == "" {
		return UnknownRoute("路由 API 没有返回可靠的出口标签")
	}
	return r.describe(tag, fmt.Sprintf("当前运行内核 TestRoute：TCP / %d / 入站 %s；规则判定不等同连接观测", port, r.InboundTag))
}

func diagnosticGRPCValue(response *http.Response, name string) (string, bool) {
	header, trailer := response.Header.Values(name), response.Trailer.Values(name)
	if len(header) > 1 || len(trailer) > 1 {
		return "", false
	}
	if len(header) == 1 && len(trailer) == 1 && header[0] != trailer[0] {
		return "", false
	}
	if len(trailer) == 1 {
		return trailer[0], true
	}
	if len(header) == 1 {
		return header[0], true
	}
	return "", true
}

func encodeDiagnosticRoute(inbound, host string, port, sourcePort int, tls bool) ([]byte, error) {
	if port < 1 || port > 65535 || sourcePort < 0 || sourcePort > 65535 {
		return nil, errors.New("路由查询端口无效")
	}
	var inner []byte
	number := func(key, value uint64) {
		inner = binary.AppendUvarint(inner, key)
		inner = binary.AppendUvarint(inner, value)
	}
	text := func(key uint64, value string) { number(key, uint64(len(value))); inner = append(inner, value...) }
	text(10, inbound)
	number(16, 2)
	number(26, 4)
	inner = append(inner, 127, 0, 0, 1)
	number(40, uint64(sourcePort))
	number(48, uint64(port))
	text(58, host)
	if tls {
		text(66, "tls")
	}
	outer := binary.AppendUvarint([]byte{10}, uint64(len(inner)))
	return append(outer, inner...), nil // PublishResult remains false.
}

func decodeDiagnosticOutbound(data []byte) (string, error) {
	if len(data) > 64<<10 {
		return "", errors.New("路由响应超限")
	}
	outbound := ""
	seen := false
	for len(data) > 0 {
		wire := data[0] & 7
		key, _, content, rest, err := field(data)
		if err != nil {
			return "", err
		}
		data = rest
		if key == 12 {
			if wire != 2 || seen || !utf8.Valid(content) {
				return "", errors.New("路由出口字段无效")
			}
			outbound, seen = string(content), true
		}
	}
	return outbound, nil
}
