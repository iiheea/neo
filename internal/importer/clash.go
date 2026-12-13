package importer

import (
	"errors"
	"fmt"
	"strings"

	"rain/internal/model"
)

func parseClashRoot(root map[string]any) ([]model.Node, error) {
	if err := onlyKeys(root, "proxies"); err != nil {
		return nil, errWholeConfig
	}
	list, ok := root["proxies"].([]any)
	if !ok || len(list) == 0 {
		return nil, errors.New("Clash proxies 必须是非空节点列表")
	}
	if len(list) > 5000 {
		return nil, errors.New("单次最多导入 5000 个节点")
	}
	nodes := make([]model.Node, 0, len(list))
	for i, item := range list {
		m, err := obj(item)
		if err == nil {
			var n model.Node
			n, err = parseClashNode(m)
			if err == nil {
				nodes = append(nodes, n)
			}
		}
		if err != nil {
			return nil, fmt.Errorf("Clash 第 %d 个节点：%w", i+1, err)
		}
	}
	return nodes, nil
}

func parseClashNode(m map[string]any) (n model.Node, err error) {
	if m["type"] == "wireguard" {
		return parseClashWireGuard(m)
	}
	if err = onlyKeys(m, "name", "type", "server", "port", "uuid", "password", "username", "cipher", "alterId", "alter-id", "security", "flow", "encryption", "tls", "sni", "servername", "client-fingerprint", "fingerprint", "skip-cert-verify", "alpn", "network", "ws-opts", "grpc-opts", "reality-opts", "udp", "tfo", "mptcp", "fast-open", "packet-encoding", "smux", "plugin", "plugin-opts", "obfs", "obfs-password", "ports", "up", "down"); err != nil {
		return n, err
	}
	if err = assignText(m, map[string]*string{"name": &n.Name, "type": &n.Protocol, "server": &n.Server, "uuid": &n.UUID, "password": &n.Password, "cipher": &n.Cipher, "flow": &n.Flow, "network": &n.Network, "client-fingerprint": &n.Fingerprint}); err != nil {
		return n, err
	}
	if n.Port, err = intValue(m, "port"); err != nil {
		return n, err
	}
	n.Protocol = strings.ToLower(n.Protocol)
	if err = rejectActive(m, "tfo", "mptcp", "fast-open", "packet-encoding", "smux", "plugin", "plugin-opts", "obfs", "obfs-password", "up", "down"); err != nil {
		return n, err
	}
	if udp, exists := m["udp"]; exists {
		if b, ok := udp.(bool); !ok || !b {
			return n, errors.New("暂不支持节点独立禁用 UDP，整次导入未保存")
		}
	}
	if insecure, e := boolValue(m, "skip-cert-verify"); e != nil || insecure {
		return n, errors.New("节点要求跳过证书校验或校验参数无效，整次导入未保存")
	}
	if tls, e := boolValue(m, "tls"); e != nil {
		return n, e
	} else if tls {
		n.Security = "tls"
	}
	sni, e := textValue(m, "sni")
	if e != nil {
		return n, e
	}
	serverName, e := textValue(m, "servername")
	if e != nil || (sni != "" && serverName != "" && sni != serverName) {
		return n, errors.New("节点服务器名称参数无效或冲突")
	}
	n.SNI = first(sni, serverName)
	switch strings.ToLower(n.Protocol) {
	case "vless":
		if enc, e := textValue(m, "encryption"); e != nil || (enc != "" && enc != "none") {
			return n, errors.New("暂不支持此 VLESS 加密设置")
		}
		if err = rejectActive(m, "password", "username", "cipher", "alterId", "alter-id", "security", "ports"); err != nil {
			return n, err
		}
	case "vmess":
		for _, key := range []string{"alterId", "alter-id"} {
			if a, e := intValue(m, key); e != nil || a != 0 {
				return n, errors.New("旧版 VMess alterId 已不支持")
			}
		}
		if n.Cipher != "" && n.Cipher != "auto" {
			return n, errors.New("暂不支持此 VMess 加密设置")
		}
		if s, e := textValue(m, "security"); e != nil || (s != "" && s != "auto") {
			return n, errors.New("暂不支持此 VMess 加密设置")
		}
		n.Cipher = ""
		if err = rejectActive(m, "password", "username", "flow", "encryption", "ports"); err != nil {
			return n, err
		}
	case "trojan":
		n.Security = "tls"
		if tls, hasTLS := m["tls"]; hasTLS && tls == false {
			return n, errors.New("Trojan 必须启用 TLS")
		}
		if err = rejectActive(m, "uuid", "username", "cipher", "alterId", "alter-id", "security", "flow", "encryption", "ports"); err != nil {
			return n, err
		}
	case "ss":
		n.Protocol = "shadowsocks"
		if n.Cipher == "" {
			return n, errors.New("Shadowsocks 缺少加密方式")
		}
		if err = rejectActive(m, "uuid", "username", "alterId", "alter-id", "security", "flow", "encryption", "ports", "tls", "sni", "servername", "fingerprint", "client-fingerprint", "reality-opts"); err != nil {
			return n, err
		}
	case "hysteria2", "hy2":
		if n.Network != "" && n.Network != "hysteria" || m["tls"] == false {
			return n, errors.New("Hysteria2 传输或安全参数冲突")
		}
		n.Protocol, n.Network, n.Security, n.Auth, n.Password = "hysteria2", "hysteria", "tls", n.Password, ""
		if n.Port == 0 {
			n.Port = 443
		}
		if n.PortRange, err = textValue(m, "ports"); err != nil {
			return n, err
		}
		if n.CertPin, err = textValue(m, "fingerprint"); err != nil {
			return n, err
		}
		if err = rejectActive(m, "uuid", "username", "cipher", "alterId", "alter-id", "security", "flow", "encryption", "reality-opts", "ws-opts", "grpc-opts"); err != nil {
			return n, err
		}
	case "socks5", "socks", "http":
		if n.Protocol == "socks5" {
			n.Protocol = "socks"
		}
		if n.UUID, err = textValue(m, "username"); err != nil {
			return n, err
		}
		if n.Password != "" && n.UUID == "" {
			return n, errors.New("代理密码缺少用户名")
		}
		if err = rejectActive(m, "uuid", "cipher", "alterId", "alter-id", "security", "flow", "encryption", "ports", "reality-opts"); err != nil {
			return n, err
		}
	default:
		return n, errors.New("此 Clash 协议尚未支持，整次导入未保存")
	}
	if n.Protocol != "hysteria2" {
		if err = rejectActive(m, "fingerprint", "alpn"); err != nil {
			return n, err
		}
	} else if !h3Only(m["alpn"]) {
		return n, errors.New("暂不支持此 Hysteria2 ALPN")
	}
	if v, ok := m["reality-opts"]; ok && !emptyOrFalse(v) {
		if n.Protocol != "vless" {
			return n, errors.New("此协议不支持 Reality 参数")
		}
		r, e := obj(v)
		if e != nil {
			return n, e
		}
		if e = onlyKeys(r, "public-key", "short-id"); e != nil {
			return n, e
		}
		if e = assignText(r, map[string]*string{"public-key": &n.PublicKey, "short-id": &n.ShortID}); e != nil {
			return n, e
		}
		n.Security = "reality"
	}
	if err = clashTransport(&n, m); err != nil {
		return n, err
	}
	if n.Security == "" && (n.SNI != "" || n.Fingerprint != "") {
		return n, errors.New("TLS 参数与节点安全方式不匹配")
	}
	return n, nil
}

func h3Only(v any) bool {
	if v == nil {
		return true
	}
	values, ok := v.([]any)
	if !ok {
		return false
	}
	return len(values) == 0 || (len(values) == 1 && values[0] == "h3")
}

func clashTransport(n *model.Node, m map[string]any) error {
	if n.Network == "" {
		n.Network = "tcp"
	}
	if n.Network != "ws" && !emptyOrFalse(m["ws-opts"]) || n.Network != "grpc" && !emptyOrFalse(m["grpc-opts"]) {
		return errors.New("传输方式与传输参数不匹配")
	}
	switch n.Network {
	case "tcp", "raw", "hysteria":
		return nil
	case "ws":
		ws, err := obj(m["ws-opts"])
		if err != nil {
			return err
		}
		if err = onlyKeys(ws, "path", "headers", "max-early-data", "early-data-header-name"); err != nil {
			return err
		}
		if err = rejectActive(ws, "max-early-data", "early-data-header-name"); err != nil {
			return err
		}
		if n.Path, err = textValue(ws, "path"); err != nil {
			return err
		}
		headers, err := obj(ws["headers"])
		if err != nil {
			return err
		}
		for key, v := range headers {
			if !strings.EqualFold(key, "Host") || n.Host != "" {
				return errors.New("暂不支持此 WebSocket 请求头，整次导入未保存")
			}
			var ok bool
			if n.Host, ok = v.(string); !ok {
				return errors.New("WebSocket Host 参数类型错误")
			}
		}
		return nil
	case "grpc":
		g, err := obj(m["grpc-opts"])
		if err != nil {
			return err
		}
		if err = onlyKeys(g, "grpc-service-name"); err != nil {
			return err
		}
		n.ServiceName, err = textValue(g, "grpc-service-name")
		return err
	default:
		return errors.New("此 Clash 传输方式尚未支持，整次导入未保存")
	}
}
