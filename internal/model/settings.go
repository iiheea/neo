package model

import (
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strings"
)

func (s Settings) Route() string {
	if s.RoutingMode == "" {
		return "rule"
	}
	return s.RoutingMode
}

func (s Settings) DNSServer() string {
	if strings.TrimSpace(s.DNS) == "" {
		return "223.5.5.5"
	}
	return strings.TrimSpace(s.DNS)
}

func (s Settings) RetentionDays() int {
	if s.LogRetentionDays == 0 {
		return 7
	}
	return s.LogRetentionDays
}

// Copy prevents a cancelled dialog or a published view from mutating settings.
func (s Settings) Copy() Settings {
	s.BackupNodeIDs = append([]string(nil), s.BackupNodeIDs...)
	if s.CoreMap != nil {
		m := make(map[string]string, len(s.CoreMap))
		for k, v := range s.CoreMap {
			m[k] = v
		}
		s.CoreMap = m
	}
	return s
}

func (s Settings) validateBehavior() error {
	switch s.Route() {
	case "rule", "global", "direct":
	default:
		return fmt.Errorf("分流模式无效")
	}
	if err := ValidateDNS(s.DNSServer()); err != nil {
		return err
	}
	if s.LogRetentionDays != 0 && s.LogRetentionDays != 7 && s.LogRetentionDays != 15 && s.LogRetentionDays != 30 {
		return fmt.Errorf("日志保留天数须为 7、15 或 30 天")
	}
	if len(s.BackupNodeIDs) > 5 {
		return fmt.Errorf("最多选择 5 个备用节点")
	}
	seen := make(map[string]bool, len(s.BackupNodeIDs))
	for _, id := range s.BackupNodeIDs {
		if id == "" || seen[id] {
			return fmt.Errorf("备用节点为空或重复")
		}
		seen[id] = true
	}
	for protocol, core := range s.CoreMap {
		switch strings.ToLower(protocol) {
		case "vless", "vmess", "trojan", "shadowsocks", "hysteria2", "socks", "http", "wireguard":
		default:
			return fmt.Errorf("暂不支持 %s 的内核映射", protocol)
		}
		if core != "" && core != "自动" && core != "xray" {
			return fmt.Errorf("当前协议内核尚不支持 %s", core)
		}
	}
	return nil
}

// DNS is deliberately a single explicit resolver, matching the original field.
// Accept IP literals, IP:port, and encrypted resolver URLs understood by Xray.
func ValidateDNS(value string) error {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > 2048 || strings.ContainsAny(value, "\r\n\t ") {
		return fmt.Errorf("DNS 服务器地址无效")
	}
	if _, err := netip.ParseAddr(value); err == nil {
		return nil
	}
	if host, port, err := net.SplitHostPort(value); err == nil {
		if _, err := netip.ParseAddr(host); err == nil && validDNSPort(port) {
			return nil
		}
	}
	u, err := url.Parse(value)
	if err == nil && u.Hostname() != "" && u.User == nil && u.Fragment == "" {
		switch u.Scheme {
		case "https", "https+local", "tcp", "tcp+local", "quic", "tls":
			if u.Port() == "" || validDNSPort(u.Port()) {
				return nil
			}
		}
	}
	return fmt.Errorf("DNS 须填写 IP、IP:端口或有效的加密 DNS 地址")
}

func validDNSPort(s string) bool {
	var p int
	_, err := fmt.Sscanf(s, "%d", &p)
	return err == nil && fmt.Sprint(p) == s && p > 0 && p <= 65535
}

// Backups retain their saved order across automatic selection of a backup as
// the current node. Only deleted/disabled identities are removed; never replace
// a missing identity with another node merely sharing a name or server.
func (s *State) RepairBackups() {
	if len(s.Settings.BackupNodeIDs) == 0 {
		return
	}
	kept := make([]string, 0, min(5, len(s.Settings.BackupNodeIDs)))
	seen := make(map[string]bool, len(s.Settings.BackupNodeIDs))
	for _, id := range s.Settings.BackupNodeIDs {
		if seen[id] {
			continue
		}
		for _, n := range s.Nodes {
			if n.ID == id && s.NodeEnabled(n) {
				kept = append(kept, id)
				seen[id] = true
				break
			}
		}
		if len(kept) == 5 {
			break
		}
	}
	if len(kept) != len(s.Settings.BackupNodeIDs) {
		s.Settings = s.Settings.Copy()
		s.Settings.BackupNodeIDs = kept
	}
}

// SensitiveValues is used only by bounded diagnostic/log redaction. Callers
// must never print this list or include it in exported metadata.
func (s State) SensitiveValues() []string {
	values := make([]string, 0, len(s.Nodes)*8+len(s.Subscriptions))
	for _, n := range s.Nodes {
		values = append(values, n.UUID, n.Password, n.Auth, n.PublicKey, n.ShortID, n.CertPin, n.Server, n.Name, n.WGPrivateKey, n.WGPublicKey, n.WGPresharedKey, n.WGAddress, n.WGReserved)
	}
	for _, sub := range s.Subscriptions {
		values = append(values, sub.URL)
	}
	return values
}
