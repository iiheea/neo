package importer

import (
	"encoding/base64"
	"errors"
	"net"
	"net/url"
	"strconv"
	"strings"

	"rain/internal/model"
)

func wireGuardConfInput(input string) bool {
	for _, line := range strings.Split(input, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		return strings.EqualFold(line, "[Interface]")
	}
	return false
}

func wireGuardNode(endpoint string) (model.Node, error) {
	host, port, err := net.SplitHostPort(endpoint)
	if err != nil {
		return model.Node{}, errors.New("WireGuard Endpoint 须包含主机和端口")
	}
	p, err := strconv.Atoi(port)
	if err != nil {
		return model.Node{}, errors.New("WireGuard 端口无效")
	}
	return model.Node{Protocol: "wireguard", Name: "WireGuard", Server: host, Port: p, Network: "udp", Security: "none"}, nil
}

func reservedValue(s string) (string, error) {
	if s == "" {
		return "", nil
	}
	if strings.Contains(s, ",") {
		parts := strings.Split(s, ",")
		if len(parts) != 3 {
			return "", errors.New("WireGuard reserved 需要 3 个字节")
		}
		b := make([]byte, 3)
		for i, p := range parts {
			v, e := strconv.Atoi(strings.TrimSpace(p))
			if e != nil || v < 0 || v > 255 {
				return "", errors.New("WireGuard reserved 字节无效")
			}
			b[i] = byte(v)
		}
		return base64.StdEncoding.EncodeToString(b), nil
	}
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil || len(b) != 3 {
		return "", errors.New("WireGuard reserved 无效")
	}
	return base64.StdEncoding.EncodeToString(b), nil
}

func parseWireGuardLink(s string) (model.Node, error) {
	u, err := url.Parse(s)
	if err != nil || u.User == nil || u.Path != "" {
		return model.Node{}, errors.New("WireGuard 链接无效")
	}
	n, err := wireGuardNode(u.Host)
	if err != nil {
		return n, err
	}
	if _, password := u.User.Password(); password {
		return n, errors.New("WireGuard 链接凭据无效")
	}
	n.WGPrivateKey = u.User.Username()
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return n, errors.New("WireGuard 链接查询参数无效")
	}
	allowed := map[string]bool{}
	for _, key := range strings.Fields("publickey address mtu keepalive dns reserved presharedkey allowedips") {
		allowed[key] = true
	}
	for key, v := range q {
		if !allowed[key] || len(v) != 1 {
			return n, errors.New("WireGuard 链接含未知或重复字段")
		}
	}
	n.WGPublicKey, n.WGAddress, n.WGDNS, n.WGPresharedKey, n.WGAllowedIPs = q.Get("publickey"), q.Get("address"), q.Get("dns"), q.Get("presharedkey"), q.Get("allowedips")
	n.WGReserved, err = reservedValue(q.Get("reserved"))
	if err != nil {
		return n, err
	}
	for key, dest := range map[string]*int{"mtu": &n.WGMTU, "keepalive": &n.WGKeepalive} {
		if v := q.Get(key); v != "" {
			if *dest, err = strconv.Atoi(v); err != nil {
				return n, errors.New("WireGuard 整数参数无效")
			}
		}
	}
	if u.Fragment != "" {
		n.Name = u.Fragment
	}
	return n, nil
}

func parseWireGuardConf(input string) ([]model.Node, error) {
	iface := map[string]string{}
	var peers []map[string]string
	var current map[string]string
	for _, line := range strings.Split(strings.ReplaceAll(input, "\r", ""), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		switch strings.ToLower(line) {
		case "[interface]":
			if current != nil {
				return nil, errors.New("WireGuard Interface 重复或顺序无效")
			}
			current = iface
			continue
		case "[peer]":
			if current == nil {
				return nil, errors.New("WireGuard 缺少 Interface")
			}
			current = map[string]string{}
			peers = append(peers, current)
			continue
		}
		key, v, ok := strings.Cut(line, "=")
		key = strings.ToLower(strings.TrimSpace(key))
		if !ok || current == nil {
			return nil, errors.New("WireGuard 配置格式无效")
		}
		if _, ok = current[key]; ok {
			return nil, errors.New("WireGuard 配置含重复字段")
		}
		if at := strings.IndexAny(v, "#;"); at >= 0 {
			v = v[:at]
		}
		current[key] = strings.TrimSpace(v)
	}
	for key := range iface {
		switch key {
		case "privatekey", "address", "dns", "mtu":
		default:
			return nil, errors.New("WireGuard Interface 含无法无损导入的字段")
		}
	}
	if len(peers) == 0 || len(peers) > 5000 {
		return nil, errors.New("WireGuard Peer 数量无效")
	}
	var nodes []model.Node
	for _, peer := range peers {
		for key := range peer {
			switch key {
			case "publickey", "presharedkey", "endpoint", "allowedips", "persistentkeepalive", "reserved":
			default:
				return nil, errors.New("WireGuard Peer 含无法无损导入的字段")
			}
		}
		n, err := wireGuardNode(peer["endpoint"])
		if err != nil {
			return nil, err
		}
		n.WGPrivateKey, n.WGPublicKey, n.WGPresharedKey, n.WGAddress, n.WGDNS, n.WGAllowedIPs = iface["privatekey"], peer["publickey"], peer["presharedkey"], iface["address"], iface["dns"], peer["allowedips"]
		n.WGReserved, err = reservedValue(peer["reserved"])
		if err != nil {
			return nil, err
		}
		if v := iface["mtu"]; v != "" {
			n.WGMTU, err = strconv.Atoi(v)
			if err != nil {
				return nil, errors.New("WireGuard MTU 无效")
			}
		}
		if v := peer["persistentkeepalive"]; v != "" {
			n.WGKeepalive, err = strconv.Atoi(v)
			if err != nil {
				return nil, errors.New("WireGuard Keepalive 无效")
			}
		}
		nodes = append(nodes, n)
	}
	return nodes, nil
}

func stringList(value any) (string, error) {
	list, ok := value.([]any)
	if !ok || len(list) > 16 {
		return "", errors.New("WireGuard 地址列表无效")
	}
	var out []string
	for _, v := range list {
		s, ok := v.(string)
		if !ok {
			return "", errors.New("WireGuard 地址列表类型无效")
		}
		out = append(out, s)
	}
	return strings.Join(out, ","), nil
}

func reservedList(value any) (string, error) {
	if s, ok := value.(string); ok {
		return reservedValue(s)
	}
	list, ok := value.([]any)
	if !ok || len(list) != 3 {
		return "", errors.New("WireGuard reserved 必须有 3 个字节")
	}
	values := make([]string, 3)
	for i, v := range list {
		n, err := intValue(map[string]any{"v": v}, "v")
		if err != nil {
			return "", err
		}
		values[i] = strconv.Itoa(n)
	}
	return reservedValue(strings.Join(values, ","))
}

func parseClashWireGuard(m map[string]any) (n model.Node, err error) {
	if err = onlyKeys(m, "name", "type", "server", "port", "ip", "ipv6", "private-key", "public-key", "pre-shared-key", "reserved", "mtu", "dns", "keepalive", "allowed-ips", "udp"); err != nil {
		return n, err
	}
	n.Protocol = "wireguard"
	if err = assignText(m, map[string]*string{"name": &n.Name, "server": &n.Server, "private-key": &n.WGPrivateKey, "public-key": &n.WGPublicKey, "pre-shared-key": &n.WGPresharedKey}); err != nil {
		return n, err
	}
	if n.Port, err = intValue(m, "port"); err != nil {
		return n, err
	}
	if n.WGMTU, err = intValue(m, "mtu"); err != nil {
		return n, err
	}
	if n.WGKeepalive, err = intValue(m, "keepalive"); err != nil {
		return n, err
	}
	if udp, ok := m["udp"]; ok && udp != true {
		return n, errors.New("WireGuard 需要启用 UDP")
	}
	// Map iteration is deliberately unordered in Go. Address order contributes
	// to node identity, so read dual-stack fields in a fixed IPv4/IPv6 order.
	for _, field := range []struct{ key, bits string }{{"ip", "32"}, {"ipv6", "128"}} {
		s, e := textValue(m, field.key)
		if e != nil {
			return n, e
		}
		if s != "" {
			if !strings.Contains(s, "/") {
				s += "/" + field.bits
			}
			if n.WGAddress != "" {
				n.WGAddress += ","
			}
			n.WGAddress += s
		}
	}
	if v, ok := m["reserved"]; ok {
		n.WGReserved, err = reservedList(v)
		if err != nil {
			return n, err
		}
	}
	if v, ok := m["dns"]; ok {
		n.WGDNS, err = stringList(v)
		if err != nil {
			return n, err
		}
	}
	if v, ok := m["allowed-ips"]; ok {
		n.WGAllowedIPs, err = stringList(v)
		if err != nil {
			return n, err
		}
	}
	return n, nil
}

func parseXrayWireGuard(m map[string]any) (n model.Node, err error) {
	if err = onlyKeys(m, "tag", "protocol", "settings"); err != nil {
		return n, err
	}
	n.Protocol = "wireguard"
	if n.Name, err = textValue(m, "tag"); err != nil {
		return n, err
	}
	s, err := obj(m["settings"])
	if err != nil {
		return n, err
	}
	if err = onlyKeys(s, "secretKey", "address", "peers", "mtu", "reserved", "remoteDNS", "noKernelTun"); err != nil {
		return n, err
	}
	if v, ok := s["noKernelTun"]; ok && v != true {
		return n, errors.New("仅支持 WireGuard 用户态实现")
	}
	if n.WGPrivateKey, err = textValue(s, "secretKey"); err != nil {
		return n, err
	}
	if n.WGAddress, err = stringList(s["address"]); err != nil {
		return n, err
	}
	if n.WGMTU, err = intValue(s, "mtu"); err != nil {
		return n, err
	}
	if v, ok := s["reserved"]; ok {
		n.WGReserved, err = reservedList(v)
		if err != nil {
			return n, err
		}
	}
	if v, ok := s["remoteDNS"]; ok {
		n.WGDNS, err = stringList(v)
		if err != nil {
			return n, err
		}
	}
	peer, err := oneObject(s["peers"])
	if err != nil {
		return n, err
	}
	if err = onlyKeys(peer, "publicKey", "preSharedKey", "endpoint", "keepAlive", "allowedIPs"); err != nil {
		return n, err
	}
	address, err := textValue(peer, "endpoint")
	if err != nil {
		return n, err
	}
	endpoint, e := wireGuardNode(address)
	if e != nil {
		return n, e
	}
	n.Server, n.Port = endpoint.Server, endpoint.Port
	if err = assignText(peer, map[string]*string{"publicKey": &n.WGPublicKey, "preSharedKey": &n.WGPresharedKey}); err != nil {
		return n, err
	}
	if n.WGKeepalive, err = intValue(peer, "keepAlive"); err != nil {
		return n, err
	}
	if v, ok := peer["allowedIPs"]; ok {
		n.WGAllowedIPs, err = stringList(v)
		if err != nil {
			return n, err
		}
	}
	return n, nil
}
