package importer

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"rain/internal/model"
)

const MaxBytes = 4 << 20

func decode(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(s); err == nil {
			return b, nil
		}
	}
	return nil, errors.New("Base64 内容无效")
}

// Fetch uses verified TLS, no ambient system proxy, bounded input and cancellation.
func Fetch(ctx context.Context, address string) (string, error) {
	r, err := FetchSubscription(ctx, address)
	return r.Body, err
}

type FetchResult struct {
	Body   string
	Quota  model.SubscriptionQuota
	Status int
}

// FetchSubscription retains the response metadata used by the original cards.
func FetchSubscription(ctx context.Context, address string) (result FetchResult, err error) {
	return FetchSubscriptionViaProxy(ctx, address, 0)
}

// A connected session uses its explicit loopback proxy, with no direct fallback.
// Disconnected imports remain independent of ambient Windows proxy settings.
func FetchSubscriptionViaProxy(ctx context.Context, address string, proxyPort int) (result FetchResult, err error) {
	if proxyPort < 0 || proxyPort > 65535 {
		return result, errors.New("订阅代理端口无效")
	}
	u, err := url.Parse(strings.TrimSpace(address))
	if err != nil || u == nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil {
		return result, errors.New("请输入完整的 HTTP 或 HTTPS 订阅地址")
	}
	transport := &http.Transport{TLSHandshakeTimeout: 8 * time.Second, ResponseHeaderTimeout: 12 * time.Second, DialContext: (&net.Dialer{Timeout: 8 * time.Second}).DialContext}
	if proxyPort > 0 {
		transport.Proxy = http.ProxyURL(&url.URL{Scheme: "http", Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(proxyPort))})
	}
	defer transport.CloseIdleConnections()
	client := http.Client{Timeout: 20 * time.Second, Transport: transport, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("订阅重定向次数过多")
		}
		if req.URL.Scheme != "https" && req.URL.Scheme != "http" {
			return errors.New("不支持的重定向地址")
		}
		if via[0].URL.Scheme == "https" && req.URL.Scheme != "https" {
			return errors.New("拒绝将 HTTPS 订阅重定向到明文 HTTP")
		}
		return nil
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return result, err
	}
	// Preserve the original client's format-negotiation token. Providers use
	// this User-Agent to return link catalogs rather than whole sing-box apps.
	req.Header.Set("User-Agent", "v2rayN/7.24.8 RainGo/0.2")
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		return result, errors.New("订阅请求失败，请检查地址、网络或证书")
	} // Do not leak tokens from the URL.
	defer resp.Body.Close()
	result.Status = resp.StatusCode
	if resp.StatusCode != http.StatusOK {
		return result, fmt.Errorf("订阅服务器返回 HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, MaxBytes+1))
	if err != nil {
		return result, errors.New("订阅内容读取失败")
	}
	if len(b) > MaxBytes {
		return result, errors.New("订阅超过 4 MB，已停止读取")
	}
	result.Body = string(b)
	result.Quota = ParseUserInfo(resp.Header.Get("subscription-userinfo"))
	return result, nil
}

// Mirrors SubscriptionFetcher.ParseUserInfo: nonnegative Int64 values only;
// invalid fields do not erase the other valid counters or fabricate zeroes.
func ParseUserInfo(value string) model.SubscriptionQuota {
	q := model.SubscriptionQuota{}
	for _, part := range strings.Split(value, ";") {
		key, raw, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		v, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
		if err != nil || v < 0 {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "upload":
			q.Upload = &v
		case "download":
			q.Download = &v
		case "total":
			q.Total = &v
		case "expire":
			if v <= 253402300799 {
				q.Expire = &v
			}
		}
	}
	return q
}

func Parse(input, subscriptionID string) ([]model.Node, error) {
	return parseInput(input, subscriptionID, false)
}

func parseInput(input, subscriptionID string, subscription bool) ([]model.Node, error) {
	if len(input) > MaxBytes {
		return nil, errors.New("导入内容超过 4 MB")
	}
	input = strings.TrimSpace(strings.TrimPrefix(input, "\ufeff"))
	if input == "" {
		return nil, errors.New("没有找到可用的节点")
	}
	if wireGuardConfInput(input) {
		nodes, err := parseWireGuardConf(input)
		if err != nil {
			return nil, err
		}
		return normalizeNodes(nodes, subscriptionID)
	}
	// Detect structured formats before looking for ://: URLs may also occur in
	// YAML comments, a WebSocket path, or the DNS section of a JSON config.
	if structuredInput(input) {
		nodes, err := parseStructured(input, subscription)
		if err != nil {
			return nil, err
		}
		return normalizeNodes(nodes, subscriptionID)
	}
	if !strings.Contains(input, "://") {
		b, err := decode(strings.Join(strings.Fields(input), ""))
		if err != nil {
			return nil, errors.New("需要节点链接、Base64 订阅、Clash 节点列表或 Xray 出站列表")
		}
		input = strings.TrimSpace(strings.TrimPrefix(string(b), "\ufeff"))
		if wireGuardConfInput(input) {
			nodes, err := parseWireGuardConf(input)
			if err != nil {
				return nil, err
			}
			return normalizeNodes(nodes, subscriptionID)
		}
		if structuredInput(input) {
			nodes, err := parseStructured(input, subscription)
			if err != nil {
				return nil, err
			}
			return normalizeNodes(nodes, subscriptionID)
		}
	}
	var nodes []model.Node
	seen := make(map[string]bool)
	for i, line := range strings.Split(strings.ReplaceAll(input, "\r", ""), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		n, err := parseNode(line)
		if err != nil {
			return nil, fmt.Errorf("第 %d 行：%w", i+1, err)
		}
		n.SubscriptionID = subscriptionID
		if err = n.Normalize(); err != nil {
			return nil, fmt.Errorf("第 %d 行：%w", i+1, err)
		}
		if !seen[n.ID] {
			nodes = append(nodes, n)
			seen[n.ID] = true
		}
		if len(nodes) > 5000 {
			return nil, errors.New("单次最多导入 5000 个节点")
		}
	}
	if len(nodes) == 0 {
		return nil, errors.New("没有找到可用的节点链接")
	}
	return nodes, nil
}

func parseNode(s string) (model.Node, error) {
	if strings.HasPrefix(s, "wireguard://") {
		return parseWireGuardLink(s)
	}
	if strings.HasPrefix(s, "vmess://") {
		return parseVMess(strings.TrimPrefix(s, "vmess://"))
	}
	if strings.HasPrefix(s, "ss://") {
		return parseSS(s)
	}
	u, err := url.Parse(s)
	if err != nil {
		return model.Node{}, errors.New("链接格式无效")
	}
	n := model.Node{Protocol: strings.ToLower(u.Scheme), Server: u.Hostname(), Name: u.Fragment}
	n.Port, _ = strconv.Atoi(u.Port())
	if n.Protocol == "hysteria2" && n.Port == 0 {
		n.Port = 443
	}
	if u.Scheme == "https" {
		n.Protocol = "http"
		n.Security = "tls"
		if n.Port == 0 {
			n.Port = 443
		}
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return n, errors.New("链接查询参数无效，整次导入未保存")
	}
	if err := validateLinkQuery(n.Protocol, q); err != nil {
		return n, err
	}
	n.Network = q.Get("type")
	n.Security = first(q.Get("security"), n.Security)
	n.SNI = first(q.Get("sni"), q.Get("peer"))
	n.PublicKey, n.ShortID = q.Get("pbk"), q.Get("sid")
	n.Fingerprint = q.Get("fp")
	n.Host, n.Path, n.ServiceName = q.Get("host"), q.Get("path"), q.Get("serviceName")
	n.Flow = q.Get("flow")
	if err := validateLinkSemantics(n, q); err != nil {
		return n, err
	}
	if flagTrue(q.Get("allowInsecure")) || flagTrue(q.Get("insecure")) || flagTrue(q.Get("skip-cert-verify")) {
		return n, errors.New("此节点要求跳过证书校验，未导入；请修正服务器证书")
	}
	switch n.Protocol {
	case "vless":
		if u.User != nil {
			n.UUID = u.User.Username()
		}
	case "hysteria2", "hy2":
		n.Protocol = "hysteria2"
		if n.Port == 0 {
			n.Port = 443
		}
		if u.User == nil {
			return n, errors.New("Hysteria2 链接缺少认证信息")
		}
		if q.Get("obfs") != "" || q.Get("obfs-password") != "" {
			return n, errors.New("暂不支持 Hysteria2 混淆参数，未导入此节点")
		}
		for _, alpn := range q["alpn"] {
			if strings.TrimSpace(alpn) != "h3" {
				return n, errors.New("暂不支持此 Hysteria2 ALPN，未导入此节点")
			}
		}
		if q.Has("mport") && strings.TrimSpace(q.Get("mport")) == "" {
			return n, errors.New("Hysteria2 端口跳跃范围无效，未导入此节点")
		}
		if len(q["pinSHA256"]) > 1 || len(q["mport"]) > 1 {
			return n, errors.New("Hysteria2 证书指纹或端口跳跃参数重复，未导入此节点")
		}
		n.Network = "hysteria"
		n.Security = "tls"
		n.SNI = first(q.Get("sni"), q.Get("peer"))
		n.CertPin = q.Get("pinSHA256")
		n.PortRange = q.Get("mport")
		n.Fingerprint = q.Get("fp")
		n.Auth = u.User.Username()
		if password, ok := u.User.Password(); ok {
			n.Auth += ":" + password
		}
	case "trojan":
		if u.User != nil {
			n.Password = u.User.Username()
		}
		if n.Security == "" {
			n.Security = "tls"
		}
	case "socks", "socks5", "http":
		if n.Protocol == "socks5" {
			n.Protocol = "socks"
		}
		if u.User != nil {
			n.UUID = u.User.Username()
			n.Password, _ = u.User.Password()
		}
	default:
		return n, fmt.Errorf("暂不支持 %s 协议，整次导入未保存", u.Scheme)
	}
	return n, nil
}

func flagTrue(s string) bool {
	return s == "1" || strings.EqualFold(s, "true") || strings.EqualFold(s, "yes")
}

func first(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func parseVMess(s string) (model.Node, error) {
	b, err := decode(s)
	if err != nil {
		return model.Node{}, err
	}
	var v struct {
		PS, Add, Port, ID, Net, Type, Host, Path, TLS, SNI, FP string
		Aid                                                    json.RawMessage
	}
	// VMess exporters use either strings or numbers for port/alterId.
	var raw map[string]json.RawMessage
	if !json.Valid(b) || rejectJSONDuplicates(string(b)) != nil {
		return model.Node{}, errors.New("VMess JSON 无效或含重复字段")
	}
	if err = json.Unmarshal(b, &raw); err != nil {
		return model.Node{}, errors.New("VMess JSON 无效")
	}
	for key, value := range raw {
		if key == "port" || key == "aid" || key == "v" {
			continue
		}
		if key == "allowInsecure" || key == "insecure" || key == "skip-cert-verify" || key == "tls13" {
			if string(value) == "true" || string(value) == "false" {
				continue
			}
		}
		var text string
		if json.Unmarshal(value, &text) != nil {
			return model.Node{}, errors.New("VMess 参数类型错误，整次导入未保存")
		}
	}
	str := func(key string) string {
		r := raw[key]
		var s string
		if json.Unmarshal(r, &s) == nil {
			return s
		}
		return string(r)
	}
	v.PS, v.Add, v.Port, v.ID = str("ps"), str("add"), str("port"), str("id")
	v.Net, v.Type, v.Host, v.Path = str("net"), str("type"), str("host"), str("path")
	v.TLS, v.SNI, v.FP = str("tls"), str("sni"), str("fp")
	if a := str("aid"); a != "" && a != "0" {
		return model.Node{}, errors.New("旧版 VMess alterId 已不支持")
	}
	if v.Type != "" && v.Type != "none" {
		return model.Node{}, errors.New("暂不支持 VMess 伪装类型")
	}
	for _, key := range []string{"allowInsecure", "insecure", "skip-cert-verify"} {
		if flagTrue(str(key)) {
			return model.Node{}, errors.New("此节点要求跳过证书校验，未导入；请修正服务器证书")
		}
	}
	if cipher := str("scy"); cipher != "" && cipher != "auto" {
		return model.Node{}, errors.New("暂不支持此 VMess 加密设置，整次导入未保存")
	}
	if str("alpn") != "" || (str("tls13") != "" && str("tls13") != "0" && str("tls13") != "false") {
		return model.Node{}, errors.New("VMess 含尚未支持的连接参数，整次导入未保存")
	}
	for _, key := range []string{"alpn", "tls13", "allowInsecure", "insecure", "skip-cert-verify", "scy", "v", "ps", "add", "port", "id", "aid", "net", "type", "host", "path", "tls", "sni", "fp"} {
		delete(raw, key)
	}
	if len(raw) != 0 {
		return model.Node{}, errors.New("VMess 含尚未支持的连接参数，整次导入未保存")
	}
	p, _ := strconv.Atoi(v.Port)
	n := model.Node{Protocol: "vmess", Name: v.PS, Server: v.Add, Port: p, UUID: v.ID, Network: v.Net, Host: v.Host, Path: v.Path, Security: v.TLS, SNI: v.SNI, Fingerprint: v.FP}
	if n.Network == "grpc" {
		n.ServiceName = v.Path
		n.Path = ""
	}
	if err := validateLinkSemantics(n, nil); err != nil {
		return model.Node{}, err
	}
	return n, nil
}

func parseSS(s string) (model.Node, error) {
	u, err := url.Parse(s)
	if err != nil {
		return model.Node{}, errors.New("Shadowsocks 链接无效")
	}
	n := model.Node{Protocol: "shadowsocks", Name: u.Fragment}
	for key, values := range u.Query() {
		if key != "plugin" || len(values) != 1 {
			return n, errors.New("Shadowsocks 含尚未支持的连接参数，整次导入未保存")
		}
	}
	if u.Query().Get("plugin") != "" {
		return n, errors.New("暂不支持 Shadowsocks 插件")
	}
	var credentials, address string
	if u.User != nil {
		address = u.Host
		if p, ok := u.User.Password(); ok {
			credentials = u.User.Username() + ":" + p
		} else {
			b, err := decode(u.User.Username())
			if err != nil {
				return n, err
			}
			credentials = string(b)
		}
	} else {
		encoded := strings.TrimPrefix(s, "ss://")
		encoded = strings.SplitN(encoded, "#", 2)[0]
		b, err := decode(encoded)
		if err != nil {
			return n, err
		}
		idx := strings.LastIndexByte(string(b), '@')
		if idx < 0 {
			return n, errors.New("Shadowsocks 地址无效")
		}
		credentials, address = string(b[:idx]), string(b[idx+1:])
	}
	var ok bool
	n.Cipher, n.Password, ok = strings.Cut(credentials, ":")
	if !ok || n.Cipher == "" {
		return n, errors.New("Shadowsocks 密钥无效")
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return n, errors.New("Shadowsocks 端口无效")
	}
	n.Server, n.Port = host, 0
	n.Port, _ = strconv.Atoi(port)
	return n, nil
}
