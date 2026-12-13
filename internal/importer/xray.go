package importer

import (
	"errors"
	"fmt"
	"strings"

	"rain/internal/model"
)

func parseXrayList(list []any) ([]model.Node, error) {
	if len(list) == 0 || len(list) > 5000 {
		return nil, errors.New("Xray 出站列表应包含 1 至 5000 个节点")
	}
	nodes := make([]model.Node, 0, len(list))
	for i, item := range list {
		m, err := obj(item)
		if err == nil {
			var n model.Node
			n, err = parseXrayNode(m)
			if err == nil {
				nodes = append(nodes, n)
			}
		}
		if err != nil {
			return nil, fmt.Errorf("Xray 第 %d 个出站：%w", i+1, err)
		}
	}
	return nodes, nil
}

func parseXrayNode(m map[string]any) (n model.Node, err error) {
	if m["protocol"] == "wireguard" {
		return parseXrayWireGuard(m)
	}
	if err = onlyKeys(m, "tag", "protocol", "settings", "streamSettings", "mux", "proxySettings", "sendThrough"); err != nil {
		return n, err
	}
	if err = rejectActive(m, "proxySettings", "sendThrough"); err != nil {
		return n, err
	}
	if mux, e := obj(m["mux"]); e != nil {
		return n, e
	} else if e = onlyKeys(mux, "enabled"); e != nil {
		return n, e
	} else if enabled, e := boolValue(mux, "enabled"); e != nil || enabled {
		return n, errors.New("暂不支持出站多路复用，整次导入未保存")
	}
	if err = assignText(m, map[string]*string{"tag": &n.Name, "protocol": &n.Protocol}); err != nil {
		return n, err
	}
	s, err := obj(m["settings"])
	if err != nil {
		return n, err
	}
	switch n.Protocol {
	case "vless", "vmess":
		if err = onlyKeys(s, "vnext"); err != nil {
			return n, err
		}
		server, e := oneObject(s["vnext"])
		if e != nil {
			return n, e
		}
		if err = onlyKeys(server, "address", "port", "users"); err != nil {
			return n, err
		}
		if err = serverAddress(&n, server); err != nil {
			return n, err
		}
		user, e := oneObject(server["users"])
		if e != nil {
			return n, e
		}
		if err = onlyKeys(user, "id", "encryption", "flow", "security", "alterId", "level", "email"); err != nil {
			return n, err
		}
		if err = assignText(user, map[string]*string{"id": &n.UUID, "flow": &n.Flow}); err != nil {
			return n, err
		}
		if err = rejectActive(user, "level", "alterId"); err != nil {
			return n, err
		}
		enc, e := textValue(user, "encryption")
		if e != nil {
			return n, e
		}
		cipher, e := textValue(user, "security")
		if e != nil {
			return n, e
		}
		if n.Protocol == "vless" && ((enc != "" && enc != "none") || cipher != "") || n.Protocol == "vmess" && (enc != "" || n.Flow != "" || (cipher != "" && cipher != "auto")) {
			return n, errors.New("暂不支持此出站加密或 flow 参数")
		}
	case "trojan", "shadowsocks", "socks", "http":
		if err = onlyKeys(s, "servers"); err != nil {
			return n, err
		}
		server, e := oneObject(s["servers"])
		if e != nil {
			return n, e
		}
		if err = onlyKeys(server, "address", "port", "password", "method", "users", "level", "email", "ota", "uot"); err != nil {
			return n, err
		}
		if err = serverAddress(&n, server); err != nil {
			return n, err
		}
		if err = rejectActive(server, "level", "ota", "uot"); err != nil {
			return n, err
		}
		if err = assignText(server, map[string]*string{"password": &n.Password, "method": &n.Cipher}); err != nil {
			return n, err
		}
		if n.Protocol == "socks" || n.Protocol == "http" {
			if n.Password != "" || n.Cipher != "" {
				return n, errors.New("代理认证字段位置不正确")
			}
			if users, ok := server["users"]; ok && !emptyOrFalse(users) {
				u, e := oneObject(users)
				if e != nil {
					return n, e
				}
				if err = onlyKeys(u, "user", "pass"); err != nil {
					return n, err
				}
				if err = assignText(u, map[string]*string{"user": &n.UUID, "pass": &n.Password}); err != nil {
					return n, err
				}
				if n.UUID == "" {
					return n, errors.New("代理认证缺少用户名")
				}
			}
		} else if !emptyOrFalse(server["users"]) || n.Protocol == "trojan" && n.Cipher != "" {
			return n, errors.New("出站含与协议不匹配的认证参数")
		}
		if n.Protocol == "shadowsocks" && n.Cipher == "" {
			return n, errors.New("Shadowsocks 缺少加密方式")
		}
	case "hysteria":
		if err = onlyKeys(s, "version", "address", "port"); err != nil {
			return n, err
		}
		if version, e := intValue(s, "version"); e != nil || version != 2 {
			return n, errors.New("仅支持 Hysteria2 出站")
		}
		n.Protocol = "hysteria2"
		if err = serverAddress(&n, s); err != nil {
			return n, err
		}
	default:
		return n, errors.New("此 Xray 出站协议尚未支持，整次导入未保存")
	}
	stream, err := obj(m["streamSettings"])
	if err != nil {
		return n, err
	}
	if err = xrayStream(&n, stream); err != nil {
		return n, err
	}
	return n, nil
}

func serverAddress(n *model.Node, m map[string]any) error {
	var err error
	if n.Server, err = textValue(m, "address"); err != nil {
		return err
	}
	n.Port, err = intValue(m, "port")
	return err
}

func xrayStream(n *model.Node, m map[string]any) error {
	if err := onlyKeys(m, "network", "method", "security", "tlsSettings", "realitySettings", "wsSettings", "grpcSettings", "tcpSettings", "rawSettings", "hysteriaSettings"); err != nil {
		return err
	}
	if err := assignText(m, map[string]*string{"network": &n.Network, "security": &n.Security}); err != nil {
		return err
	}
	if n.Network == "" {
		n.Network = "tcp"
	}
	if n.Security == "" {
		n.Security = "none"
	}
	if n.Protocol == "hysteria2" {
		method, err := textValue(m, "method")
		if err != nil || method != "hysteria" || (n.Network != "tcp" && n.Network != "hysteria") {
			return errors.New("Hysteria2 缺少或包含冲突的 hysteria 传输设置")
		}
		n.Network = "hysteria"
	} else if !emptyOrFalse(m["method"]) {
		return errors.New("此协议不支持 method 传输设置")
	}
	for key, active := range map[string]bool{
		"tlsSettings": n.Security == "tls", "realitySettings": n.Security == "reality",
		"wsSettings": n.Network == "ws", "grpcSettings": n.Network == "grpc",
		"tcpSettings": n.Network == "tcp" || n.Network == "raw", "rawSettings": n.Network == "tcp" || n.Network == "raw",
		"hysteriaSettings": n.Network == "hysteria",
	} {
		if !active && !emptyOrFalse(m[key]) {
			return errors.New("传输或安全参数与出站方式不匹配")
		}
	}
	switch n.Security {
	case "tls":
		tls, err := obj(m["tlsSettings"])
		if err != nil {
			return err
		}
		if err = onlyKeys(tls, "serverName", "allowInsecure", "fingerprint", "alpn", "pinnedPeerCertSha256", "disableSystemRoot"); err != nil {
			return err
		}
		if insecure, e := boolValue(tls, "allowInsecure"); e != nil || insecure {
			return errors.New("节点要求跳过证书校验或校验参数无效，整次导入未保存")
		}
		if disabled, e := boolValue(tls, "disableSystemRoot"); e != nil || disabled {
			return errors.New("暂不支持自定义 TLS 根证书设置")
		}
		if err = assignText(tls, map[string]*string{"serverName": &n.SNI, "fingerprint": &n.Fingerprint, "pinnedPeerCertSha256": &n.CertPin}); err != nil {
			return err
		}
		if n.Protocol == "hysteria2" {
			if !h3Only(tls["alpn"]) {
				return errors.New("暂不支持此 Hysteria2 ALPN")
			}
		} else if !emptyOrFalse(tls["alpn"]) || n.CertPin != "" {
			return errors.New("暂不支持此 TLS ALPN 或证书固定设置")
		}
	case "reality":
		if n.Protocol != "vless" {
			return errors.New("此协议尚未支持 Reality")
		}
		r, err := obj(m["realitySettings"])
		if err != nil {
			return err
		}
		if err = onlyKeys(r, "serverName", "publicKey", "password", "shortId", "fingerprint", "show"); err != nil {
			return err
		}
		if err = assignText(r, map[string]*string{"serverName": &n.SNI, "publicKey": &n.PublicKey, "shortId": &n.ShortID, "fingerprint": &n.Fingerprint}); err != nil {
			return err
		}
		password, err := textValue(r, "password")
		if err != nil || n.PublicKey != "" && password != "" && n.PublicKey != password {
			return errors.New("Reality 公钥参数无效或冲突")
		}
		n.PublicKey = first(n.PublicKey, password)
		if show, e := boolValue(r, "show"); e != nil || show {
			return errors.New("暂不支持 Reality 调试显示设置")
		}
	case "none":
	default:
		return errors.New("此 Xray 安全方式尚未支持")
	}
	switch n.Network {
	case "tcp", "raw":
		for _, name := range []string{"tcpSettings", "rawSettings"} {
			r, err := obj(m[name])
			if err != nil {
				return err
			}
			if err = onlyKeys(r, "header"); err != nil {
				return err
			}
			header, err := obj(r["header"])
			if err != nil {
				return err
			}
			if err = onlyKeys(header, "type"); err != nil {
				return err
			}
			if t, err := textValue(header, "type"); err != nil || (t != "" && t != "none") {
				return errors.New("暂不支持此 TCP 伪装设置")
			}
		}
	case "ws":
		ws, err := obj(m["wsSettings"])
		if err != nil {
			return err
		}
		if err = onlyKeys(ws, "path", "headers", "host"); err != nil {
			return err
		}
		if err = assignText(ws, map[string]*string{"path": &n.Path, "host": &n.Host}); err != nil {
			return err
		}
		headers, err := obj(ws["headers"])
		if err != nil {
			return err
		}
		for key, v := range headers {
			h, ok := v.(string)
			if !strings.EqualFold(key, "host") || !ok || (n.Host != "" && n.Host != h) {
				return errors.New("暂不支持此 WebSocket 请求头或 Host 参数冲突")
			}
			n.Host = h
		}
	case "grpc":
		g, err := obj(m["grpcSettings"])
		if err != nil {
			return err
		}
		if err = onlyKeys(g, "serviceName", "multiMode"); err != nil {
			return err
		}
		if multi, e := boolValue(g, "multiMode"); e != nil || multi {
			return errors.New("暂不支持 gRPC multiMode")
		}
		n.ServiceName, err = textValue(g, "serviceName")
		return err
	case "hysteria":
		h, err := obj(m["hysteriaSettings"])
		if err != nil {
			return err
		}
		if err = onlyKeys(h, "version", "auth"); err != nil {
			return err
		}
		if version, e := intValue(h, "version"); e != nil || version != 2 {
			return errors.New("仅支持 Hysteria2 传输")
		}
		n.Auth, err = textValue(h, "auth")
		return err
	default:
		return errors.New("此 Xray 传输方式尚未支持，整次导入未保存")
	}
	return nil
}
