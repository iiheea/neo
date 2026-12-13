package kernel

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	"rain/internal/model"
)

// Config returns a standalone Xray config. All listeners are loopback only.
func Config(n model.Node, s model.Settings) ([]byte, error) {
	if err := n.Normalize(); err != nil {
		return nil, err
	}
	if err := s.Validate(); err != nil {
		return nil, err
	}
	type obj = map[string]any
	var settings obj
	switch n.Protocol {
	case "vless":
		settings = obj{"vnext": []any{obj{"address": n.Server, "port": n.Port, "users": []any{obj{"id": n.UUID, "encryption": "none", "flow": n.Flow}}}}}
	case "vmess":
		settings = obj{"vnext": []any{obj{"address": n.Server, "port": n.Port, "users": []any{obj{"id": n.UUID, "security": "auto"}}}}}
	case "trojan":
		settings = obj{"servers": []any{obj{"address": n.Server, "port": n.Port, "password": n.Password}}}
	case "shadowsocks":
		settings = obj{"servers": []any{obj{"address": n.Server, "port": n.Port, "password": n.Password, "method": n.Cipher}}}
	case "hysteria2":
		settings = obj{"version": 2, "address": n.Server, "port": n.Port}
	case "socks", "http":
		server := obj{"address": n.Server, "port": n.Port}
		if n.UUID != "" {
			server["users"] = []any{obj{"user": n.UUID, "pass": n.Password}}
		}
		settings = obj{"servers": []any{server}}
	case "wireguard":
		peer := obj{"publicKey": n.WGPublicKey, "endpoint": n.Address(), "allowedIPs": strings.Split(n.WGAllowedIPs, ","), "keepAlive": n.WGKeepalive}
		if n.WGPresharedKey != "" {
			peer["preSharedKey"] = n.WGPresharedKey
		}
		settings = obj{"secretKey": n.WGPrivateKey, "address": strings.Split(n.WGAddress, ","), "peers": []any{peer}, "mtu": n.WGMTU, "noKernelTun": true}
		if n.WGReserved != "" {
			b, _ := base64.StdEncoding.DecodeString(n.WGReserved)
			values := make([]int, len(b))
			for i, v := range b {
				values[i] = int(v)
			}
			settings["reserved"] = values
		}
		if n.WGDNS != "" {
			settings["remoteDNS"] = strings.Split(n.WGDNS, ",")
		}
	default:
		return nil, fmt.Errorf("尚未接入 %s 协议", n.Protocol)
	}
	stream := obj{"network": n.Network, "security": n.Security}
	if n.Protocol == "hysteria2" {
		stream = obj{"method": "hysteria", "security": n.Security}
	}
	switch n.Security {
	case "tls":
		tls := obj{"serverName": n.SNI, "allowInsecure": false}
		if n.Protocol == "hysteria2" {
			tls["alpn"] = []string{"h3"}
		}
		if n.Fingerprint != "" {
			tls["fingerprint"] = n.Fingerprint
		}
		if n.CertPin != "" {
			tls["pinnedPeerCertSha256"] = n.CertPin
		}
		stream["tlsSettings"] = tls
	case "reality":
		fp := n.Fingerprint
		if fp == "" {
			fp = "chrome"
		}
		stream["realitySettings"] = obj{"serverName": n.SNI, "publicKey": n.PublicKey, "shortId": n.ShortID, "fingerprint": fp}
	}
	switch n.Network {
	case "ws":
		ws := obj{"path": n.Path}
		if n.Host != "" {
			ws["headers"] = obj{"Host": n.Host}
		}
		stream["wsSettings"] = ws
	case "grpc":
		stream["grpcSettings"] = obj{"serviceName": n.ServiceName}
	case "hysteria":
		stream["hysteriaSettings"] = obj{"version": 2, "auth": n.Auth}
		if n.PortRange != "" {
			stream["finalmask"] = obj{"udp": []any{obj{
				"type": "udphop",
				"settings": obj{
					"mode":        "intervallocal",
					"interval":    "30",
					"remotePorts": n.PortRange,
				},
			}}}
		}
	}
	protocol := n.Protocol
	if protocol == "hysteria2" {
		protocol = "hysteria"
	}
	cfg := obj{
		"log": obj{"loglevel": "warning"},
		"inbounds": []any{
			obj{"tag": "socks-in", "listen": "127.0.0.1", "port": s.SOCKSPort, "protocol": "socks", "settings": obj{"auth": "noauth", "udp": true}},
			obj{"tag": "http-in", "listen": "127.0.0.1", "port": s.HTTPPort, "protocol": "http", "settings": obj{}},
		},
		"outbounds": []any{obj{"tag": "proxy", "protocol": protocol, "settings": settings, "streamSettings": stream}},
	}
	if n.Protocol == "wireguard" {
		delete(cfg["outbounds"].([]any)[0].(obj), "streamSettings")
	}
	return json.MarshalIndent(cfg, "", "  ")
}

func withStats(b []byte, port int) ([]byte, error) {
	var cfg map[string]any
	if err := json.Unmarshal(b, &cfg); err != nil {
		return nil, err
	}
	type obj = map[string]any
	cfg["api"] = obj{"tag": "api", "services": []string{"StatsService", "RoutingService"}}
	cfg["stats"] = obj{}
	cfg["policy"] = obj{"system": obj{"statsOutboundUplink": true, "statsOutboundDownlink": true}}
	cfg["inbounds"] = append(cfg["inbounds"].([]any), obj{"tag": "api-in", "listen": "127.0.0.1", "port": port, "protocol": "dokodemo-door", "settings": obj{"address": "127.0.0.1"}})
	routing, _ := cfg["routing"].(map[string]any)
	if routing == nil {
		routing = obj{}
		cfg["routing"] = routing
	}
	rules, _ := routing["rules"].([]any)
	// The private API rule must precede a direct/global catch-all. Keep the
	// real user's routing rules instead of replacing them when stats starts.
	routing["rules"] = append([]any{obj{"type": "field", "inboundTag": []string{"api-in"}, "outboundTag": "api"}}, rules...)
	// Do not collect browsing events; only warnings/errors enter the bounded log.
	cfg["log"].(map[string]any)["access"] = "none"
	return json.MarshalIndent(cfg, "", "  ")
}
