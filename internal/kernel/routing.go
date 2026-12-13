package kernel

import (
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"rain/internal/model"
)

// Options applies to the normal user session. Delay probes deliberately use
// Config/Start without these options, so a direct rule can never make a broken
// node appear reachable.
type Options struct {
	Mode          string
	DNS           string
	BypassChina   bool
	BypassPrivate bool
	BlockAds      bool
}

func OptionsFromSettings(s model.Settings) Options {
	mode := s.RoutingMode
	if mode == "" {
		mode = "rule"
	}
	return Options{Mode: mode, DNS: s.DNS, BypassChina: s.BypassChina, BypassPrivate: true}
}

func ConfigWithOptions(n model.Node, s model.Settings, o Options) ([]byte, error) {
	b, err := Config(n, s)
	if err != nil {
		return nil, err
	}
	var cfg map[string]any
	if err = json.Unmarshal(b, &cfg); err != nil {
		return nil, err
	}
	type obj = map[string]any
	mode := o.Mode
	if mode == "" {
		mode = "rule"
	}
	if mode != "rule" && mode != "global" && mode != "direct" {
		return nil, fmt.Errorf("分流模式无效")
	}
	dns, err := normalizeDNS(o.DNS)
	if err != nil {
		return nil, err
	}
	var dnsValue any = dns
	if host, port, e := net.SplitHostPort(dns); e == nil {
		number, _ := strconv.Atoi(port)
		dnsValue = obj{"address": host, "port": number}
	}
	cfg["dns"] = obj{"servers": []any{dnsValue}}
	cfg["outbounds"] = append(cfg["outbounds"].([]any), obj{"tag": "direct", "protocol": "freedom"}, obj{"tag": "block", "protocol": "blackhole"})
	rules := []any{}
	if mode == "direct" {
		rules = append(rules, obj{"type": "field", "network": "tcp,udp", "outboundTag": "direct"})
	} else if mode == "rule" {
		if o.BlockAds {
			rules = append(rules, obj{"type": "field", "domain": []string{"geosite:category-ads-all"}, "outboundTag": "block"})
		}
		if o.BypassPrivate {
			// Explicit private ranges avoid loading a large geoip database when
			// the user has not enabled China routing.
			rules = append(rules, obj{"type": "field", "ip": []string{"127.0.0.0/8", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "169.254.0.0/16", "::1/128", "fc00::/7", "fe80::/10"}, "outboundTag": "direct"})
			rules = append(rules, obj{"type": "field", "domain": []string{"full:localhost", "domain:local", "domain:lan", "domain:home.arpa"}, "outboundTag": "direct"})
		}
		// Match the original source's NCSI/Steam connectivity exceptions.
		rules = append(rules, obj{"type": "field", "domain": []string{"domain:msftconnecttest.com", "domain:msftncsi.com", "domain:steamserver.net", "domain:steamcontent.com"}, "outboundTag": "direct"})
		if o.BypassChina {
			rules = append(rules, obj{"type": "field", "domain": []string{"geosite:cn"}, "outboundTag": "direct"}, obj{"type": "field", "ip": []string{"geoip:cn"}, "outboundTag": "direct"})
		}
		for _, raw := range cfg["inbounds"].([]any) {
			raw.(map[string]any)["sniffing"] = obj{"enabled": true, "destOverride": []string{"http", "tls", "quic"}, "routeOnly": true}
		}
	}
	// AsIs comes from the original XrayConfigBuilder: never resolve foreign
	// domains via local DNS only to match a China-IP rule. Preserve the domain
	// for remote resolution and prevent poisoned DNS from changing its target.
	cfg["routing"] = obj{"domainStrategy": "AsIs", "rules": rules}
	return json.MarshalIndent(cfg, "", "  ")
}

func normalizeDNS(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "223.5.5.5", nil
	}
	if strings.ContainsAny(value, " \t\r\n\\") {
		return "", fmt.Errorf("DNS 地址无效")
	}
	if strings.Contains(value, "://") {
		u, err := url.Parse(value)
		if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
			return "", fmt.Errorf("DNS 地址无效")
		}
		switch u.Scheme {
		case "https", "https+local", "tcp", "tcp+local", "quic", "tls":
		default:
			return "", fmt.Errorf("DNS 协议无效")
		}
		if u.Port() != "" {
			p, e := strconv.Atoi(u.Port())
			if e != nil || p < 1 || p > 65535 {
				return "", fmt.Errorf("DNS 端口无效")
			}
		}
		return value, nil
	}
	if net.ParseIP(strings.Trim(value, "[]")) != nil {
		return strings.Trim(value, "[]"), nil
	}
	if _, port, err := net.SplitHostPort(value); err == nil {
		p, e := strconv.Atoi(port)
		if e != nil || p < 1 || p > 65535 {
			return "", fmt.Errorf("DNS 端口无效")
		}
		return value, nil
	}
	if len(value) > 253 || strings.ContainsAny(value, "/:[]") {
		return "", fmt.Errorf("DNS 地址无效")
	}
	for _, part := range strings.Split(value, ".") {
		if len(part) == 0 || len(part) > 63 || strings.HasPrefix(part, "-") || strings.HasSuffix(part, "-") {
			return "", fmt.Errorf("DNS 地址无效")
		}
		for _, c := range part {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
				return "", fmt.Errorf("DNS 地址无效")
			}
		}
	}
	return value, nil
}
