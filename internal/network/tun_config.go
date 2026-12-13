package network

import (
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
)

const TUNName = "Rain-TUN"

type TUNOptions struct {
	Binary           string
	KernelPath       string
	SOCKSPort        int
	DNS              string
	InterfaceName    string
	LogLevel         string
	NodeServer       string
	NodePort         int
	NodePortRange    string
	RoutingMode      string
	BypassChina      bool
	ResolvedServers  []string
	chinaRuleSetPath string // created only inside the owned TUN session
}

// TUNConfig follows the original SingBoxConfigBuilder.BuildTunBridge:
// TUN is an ingress bridge to the existing SOCKS session. The transport
// process is excluded from its own TUN to prevent a proxy routing loop.
func TUNConfig(o TUNOptions) ([]byte, error) {
	if o.SOCKSPort < 1 || o.SOCKSPort > 65535 {
		return nil, fmt.Errorf("TUN 的 SOCKS 端口无效")
	}
	if !filepath.IsAbs(o.Binary) || !filepath.IsAbs(o.KernelPath) {
		return nil, fmt.Errorf("TUN 与节点内核必须使用完整路径")
	}
	name := o.InterfaceName
	if name == "" {
		name = TUNName
	}
	if !strings.HasPrefix(name, TUNName) || len(name) > 48 || strings.ContainsAny(name, "\\/\r\n\t\"'") {
		return nil, fmt.Errorf("TUN 网卡名称无效")
	}
	type obj = map[string]any
	mode := o.RoutingMode
	if mode == "" {
		mode = "rule"
	}
	if mode != "rule" && mode != "global" && mode != "direct" {
		return nil, fmt.Errorf("分流模式无效")
	}
	dns, err := tunDNS(o.DNS, mode == "direct")
	if err != nil {
		return nil, err
	}
	if mode == "rule" && o.BypassChina {
		// Port the original BuildDns CN exception, using the very same
		// geosite.dat as Xray. This stays in sync after kernel/rule updates
		// without shipping a second, potentially truncated CN database.
		china := obj{"rule_set": []string{"rain-cn"}}
		var e error
		if o.chinaRuleSetPath == "" {
			china, e = chinaDNSRule(filepath.Join(filepath.Dir(o.KernelPath), "geosite.dat"))
		}
		if e != nil {
			return nil, fmt.Errorf("国内 DNS 分流规则读取失败，未启用 TUN：%w", e)
		}
		china["server"] = "dns-direct"
		dnsRules := dns["rules"].([]any)
		// Keep the IPv4-only AAAA guard first; CN A requests must precede
		// the encrypted remote catch-all. No additional polling or cache.
		dns["rules"] = append([]any{dnsRules[0], china}, dnsRules[1:]...)
	}
	rules := []any{
		obj{"process_path": []string{o.Binary, o.KernelPath}, "action": "route", "outbound": "direct"},
		obj{"action": "sniff"},
		obj{"protocol": "dns", "action": "hijack-dns"},
	}
	var transportCIDRs []string
	// Windows can fail to identify the owner of a newly opened socket. Route
	// the exact transport destination directly as a second, independent guard.
	// This prevents the node's own TLS/QUIC connection entering its own SOCKS.
	if o.NodeServer != "" {
		if net.ParseIP(o.NodeServer) == nil {
			rules = append([]any{obj{"domain": []string{o.NodeServer}, "action": "route", "outbound": "direct"}}, rules...)
			dnsRules := dns["rules"].([]any)
			dns["rules"] = append([]any{obj{"domain": []string{o.NodeServer}, "server": "dns-direct"}}, dnsRules...)
		}
		addresses := append([]string{o.NodeServer}, o.ResolvedServers...)
		cidrs := []string{}
		seen := map[string]bool{}
		for _, address := range addresses {
			ip := net.ParseIP(address)
			if ip == nil {
				continue
			}
			mask := "/128"
			if ip.To4() != nil {
				mask = "/32"
			}
			cidr := ip.String() + mask
			if !seen[cidr] {
				seen[cidr] = true
				cidrs = append(cidrs, cidr)
			}
		}
		if len(cidrs) > 0 {
			transportCIDRs = cidrs
			guard := obj{"ip_cidr": cidrs, "action": "route", "outbound": "direct"}
			// Hysteria2 may hop beyond its initial port, so its fallback
			// must cover the server's hopped ports as well.
			if o.NodePortRange == "" && o.NodePort > 0 {
				guard["port"] = []int{o.NodePort}
			}
			rules = append([]any{guard}, rules...)
		}
	}

	level := o.LogLevel
	if level == "" {
		level = "warn"
	}
	if level != "warn" && level != "debug" && level != "info" && level != "error" {
		return nil, fmt.Errorf("TUN 日志级别无效")
	}
	cfg := obj{
		"log": obj{"level": level, "timestamp": true},
		"dns": dns,
		// The mixed/system TCP stack stalled in repeated Windows TLS tests.
		// gVisor with standard Ethernet MTU passed the same traffic and
		// teardown matrix, so keep the validated combination together.
		"inbounds":  []any{obj{"type": "tun", "tag": "tun-in", "interface_name": name, "address": []string{"172.19.8.1/30"}, "mtu": 1500, "auto_route": true, "strict_route": true, "stack": "gvisor"}},
		"outbounds": []any{obj{"type": "socks", "tag": "proxy", "server": "127.0.0.1", "server_port": o.SOCKSPort, "version": "5"}, obj{"type": "direct", "tag": "direct"}},
		"route":     obj{"rules": rules, "final": "proxy", "auto_detect_interface": true, "default_domain_resolver": "dns-direct"},
	}
	if mode == "rule" && o.BypassChina && o.chinaRuleSetPath != "" {
		cfg["route"].(obj)["rule_set"] = []any{obj{"type": "local", "tag": "rain-cn", "format": "binary", "path": o.chinaRuleSetPath}}
	}
	if len(transportCIDRs) > 0 {
		// Exclude only the selected transport's resolved host addresses from
		// auto_route. A userspace direct rule alone still sends Xray's outer
		// TLS/QUIC through the TUN TCP/IP stack before dialing it again.
		// Keep the process and exact-port rules as independent fallbacks.
		cfg["inbounds"].([]any)[0].(obj)["route_exclude_address"] = transportCIDRs
	}
	// The full CN list has over 100,000 conditions. Compact serialization
	// avoids allocating a second, indented copy at TUN startup.
	return json.Marshal(cfg)
}

func tunDNS(value string, directMode bool) (map[string]any, error) {
	type obj = map[string]any
	value = strings.TrimSpace(value)
	if value == "" {
		value = "223.5.5.5"
	}
	direct := obj{"tag": "dns-direct"}
	host := value
	switch {
	case strings.HasPrefix(value, "https://"), strings.HasPrefix(value, "tls://"), strings.HasPrefix(value, "tcp://"), strings.HasPrefix(value, "quic://"):
		u, err := url.Parse(value)
		if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return nil, fmt.Errorf("DNS 地址无效")
		}
		host = u.Hostname()
		kind := u.Scheme
		direct["type"] = kind
		direct["server"] = host
		if port := u.Port(); port != "" {
			v, e := strconv.Atoi(port)
			if e != nil || v < 1 || v > 65535 {
				return nil, fmt.Errorf("DNS 端口无效")
			}
			direct["server_port"] = v
		}
		if u.Scheme == "https" && u.Path != "" && u.Path != "/" {
			direct["path"] = u.Path
		}
	case strings.Contains(value, "://"):
		return nil, fmt.Errorf("DNS 仅支持 IP、主机名、HTTPS 或 TLS 地址")
	default:
		if strings.ContainsAny(value, " \t\r\n/\\") || len(value) > 253 {
			return nil, fmt.Errorf("DNS 地址无效")
		}
		if dnsHost, dnsPort, e := net.SplitHostPort(value); e == nil {
			port, e := strconv.Atoi(dnsPort)
			if e != nil || port < 1 || port > 65535 {
				return nil, fmt.Errorf("DNS 端口无效")
			}
			host = dnsHost
			direct["server_port"] = port
		} else {
			host = strings.Trim(value, "[]")
		}
		direct["type"] = "udp"
		direct["server"] = host
	}
	servers := []any{}
	if net.ParseIP(host) == nil {
		servers = append(servers, obj{"type": "udp", "tag": "dns-bootstrap", "server": "223.5.5.5"})
		direct["domain_resolver"] = "dns-bootstrap"
	}
	servers = append(servers, direct, obj{"type": "https", "tag": "dns-remote", "server": "8.8.8.8", "detour": "proxy"})
	rules := []any{
		// This bridge is IPv4-only, matching the original. Never return an
		// unusable real AAAA address and then wait on a missing IPv6 route.
		obj{"query_type": []string{"AAAA"}, "action": "predefined", "rcode": "NOERROR"},
		obj{"domain_suffix": []string{"local", "lan", "home.arpa", "home", "corp", "intranet", "internal", "localdomain", "msftconnecttest.com", "msftncsi.com"}, "server": "dns-direct"},
		obj{"query_type": []string{"HTTPS", "SVCB"}, "server": "dns-direct"},
		obj{"domain_regex": []string{"^[^.]+$"}, "server": "dns-direct"},
		// Real encrypted answers survive bridge restarts and abrupt process
		// termination without requiring an unbounded fake-IP disk database.
		obj{"query_type": []string{"A"}, "server": "dns-remote"},
	}
	if directMode {
		return obj{"servers": servers[:len(servers)-1], "rules": []any{obj{"query_type": []string{"AAAA"}, "action": "predefined", "rcode": "NOERROR"}}, "final": "dns-direct"}, nil
	}
	return obj{"servers": servers, "rules": rules, "final": "dns-remote"}, nil
}
