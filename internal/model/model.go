package model

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
)

// Node keeps connection identity separate from its subscription membership.
type Node struct {
	ID             string `json:"id"`
	SubscriptionID string `json:"subscriptionId,omitempty"`
	Name           string `json:"name"`
	Protocol       string `json:"protocol"`
	Server         string `json:"server"`
	Port           int    `json:"port"`
	UUID           string `json:"uuid,omitempty"`
	Password       string `json:"password,omitempty"`
	Auth           string `json:"auth,omitempty"`
	CertPin        string `json:"certPin,omitempty"`
	PortRange      string `json:"portRange,omitempty"`
	Cipher         string `json:"cipher,omitempty"`
	Flow           string `json:"flow,omitempty"`
	Security       string `json:"security,omitempty"`
	SNI            string `json:"sni,omitempty"`
	PublicKey      string `json:"publicKey,omitempty"`
	ShortID        string `json:"shortId,omitempty"`
	Fingerprint    string `json:"fingerprint,omitempty"`
	Network        string `json:"network,omitempty"`
	Host           string `json:"host,omitempty"`
	Path           string `json:"path,omitempty"`
	ServiceName    string `json:"serviceName,omitempty"`
	WGPrivateKey   string `json:"wgPrivateKey,omitempty"`
	WGPublicKey    string `json:"wgPublicKey,omitempty"`
	WGPresharedKey string `json:"wgPresharedKey,omitempty"`
	WGAddress      string `json:"wgAddress,omitempty"`
	WGAllowedIPs   string `json:"wgAllowedIPs,omitempty"`
	WGReserved     string `json:"wgReserved,omitempty"`
	WGDNS          string `json:"wgDNS,omitempty"`
	WGMTU          int    `json:"wgMTU,omitempty"`
	WGKeepalive    int    `json:"wgKeepalive,omitempty"`
}

func (n Node) Address() string { return net.JoinHostPort(n.Server, strconv.Itoa(n.Port)) }

func (n *Node) Normalize() error {
	n.Server = strings.Trim(strings.TrimSpace(n.Server), "[]")
	if n.Server == "" || strings.ContainsAny(n.Server, " \t\r\n/\\") || n.Port < 1 || n.Port > 65535 {
		return fmt.Errorf("节点服务器或端口无效")
	}
	if n.Name == "" {
		n.Name = n.Server
	}
	if len([]rune(n.Name)) > 240 {
		return fmt.Errorf("节点名称过长（最多 240 字）")
	}
	if n.Protocol == "wireguard" {
		return n.normalizeWireGuard()
	}
	if n.hasWireGuardFields() {
		return fmt.Errorf("节点包含与协议不匹配的 WireGuard 字段")
	}
	if n.Protocol == "hysteria2" {
		if n.Network == "" || n.Network == "tcp" {
			n.Network = "hysteria"
		}
		if n.Security == "" || n.Security == "none" {
			n.Security = "tls"
		}
		if n.CertPin != "" {
			pins := strings.Split(n.CertPin, ",")
			for i := range pins {
				pins[i] = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(pins[i]), ":", ""))
				if len(pins[i]) != 64 {
					return fmt.Errorf("Hysteria2 证书指纹无效")
				}
				if _, err := hex.DecodeString(pins[i]); err != nil {
					return fmt.Errorf("Hysteria2 证书指纹无效")
				}
			}
			n.CertPin = strings.Join(pins, ",")
		}
		n.PortRange = strings.Join(strings.Fields(n.PortRange), "")
		if strings.TrimSpace(n.Auth) == "" {
			return fmt.Errorf("Hysteria2 节点缺少认证信息")
		}
		if n.PortRange != "" {
			if err := validatePortRange(n.PortRange); err != nil {
				return err
			}
		}
	} else if n.Auth != "" || n.CertPin != "" || n.PortRange != "" {
		return fmt.Errorf("节点包含与协议不匹配的字段")
	}
	if n.Network == "" {
		n.Network = "tcp"
	}
	if n.Security == "" {
		n.Security = "none"
	}
	switch n.Protocol {
	case "vless", "vmess":
		if len(n.UUID) != 36 || n.UUID[8] != '-' || n.UUID[13] != '-' || n.UUID[18] != '-' || n.UUID[23] != '-' {
			return fmt.Errorf("%s 的 UUID 无效", n.Name)
		}
		if _, err := hex.DecodeString(strings.ReplaceAll(n.UUID, "-", "")); err != nil {
			return fmt.Errorf("%s 的 UUID 无效", n.Name)
		}
	case "trojan", "shadowsocks":
		if n.Password == "" {
			return fmt.Errorf("%s 缺少密码", n.Name)
		}
	case "hysteria2":
		if n.Network != "hysteria" || n.Security != "tls" {
			return fmt.Errorf("Hysteria2 传输或安全设置无效")
		}
	case "socks", "http":
	default:
		return fmt.Errorf("暂不支持 %s 协议", n.Protocol)
	}
	switch n.Network {
	case "tcp", "raw", "ws", "grpc":
	case "hysteria":
		if n.Protocol != "hysteria2" {
			return fmt.Errorf("暂不支持 %s 传输，未导入此节点", n.Network)
		}
	default:
		return fmt.Errorf("暂不支持 %s 传输，未导入此节点", n.Network)
	}
	switch n.Security {
	case "none", "tls":
	case "reality":
		if n.PublicKey == "" || n.SNI == "" {
			return fmt.Errorf("Reality 节点缺少公钥或服务器名称")
		}
	default:
		return fmt.Errorf("暂不支持 %s 安全方式", n.Security)
	}
	n.ID = n.StableID()
	return nil
}

func validatePortRange(value string) error {
	for _, part := range strings.Split(value, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			return fmt.Errorf("Hysteria2 端口跳跃范围无效")
		}
		first, last, hasRange := strings.Cut(part, "-")
		if !hasRange {
			last = first
		}
		start, startErr := strconv.Atoi(first)
		end, endErr := strconv.Atoi(last)
		if startErr != nil || endErr != nil || start < 1 || end > 65535 || start > end {
			return fmt.Errorf("Hysteria2 端口跳跃范围无效")
		}
	}
	return nil
}

func (n Node) StableID() string {
	n.ID = ""
	n.Name = "" // Renaming a node must not lose selection or test results.
	b, _ := json.Marshal(n)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:12])
}

type Subscription struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	URL         string            `json:"url"`
	UpdatedAt   time.Time         `json:"updatedAt"`
	Disabled    bool              `json:"disabled,omitempty"`
	Quota       SubscriptionQuota `json:"quota,omitempty"`
	AttemptedAt time.Time         `json:"attemptedAt,omitempty"`
}

// A missing counter is distinct from a real zero in subscription-userinfo.
type SubscriptionQuota struct {
	Upload   *int64 `json:"upload,omitempty"`
	Download *int64 `json:"download,omitempty"`
	Total    *int64 `json:"total,omitempty"`
	Expire   *int64 `json:"expire,omitempty"`
}

func (q SubscriptionQuota) Used() (float64, bool) {
	if q.Upload == nil || q.Download == nil {
		return 0, false
	}
	return float64(*q.Upload) + float64(*q.Download), true
}

type SubscriptionRecord struct {
	ID             string    `json:"id"`
	SubscriptionID string    `json:"subscriptionId"`
	Name           string    `json:"name"`
	Start          time.Time `json:"start"`
	End            time.Time `json:"end,omitempty"`
	Trigger        string    `json:"trigger"`
	Result         string    `json:"result"`
	HTTP           int       `json:"http,omitempty"`
	NodeCount      int       `json:"nodeCount"`
	ElapsedMS      int64     `json:"elapsedMs"`
	Host           string    `json:"host"`
	Error          string    `json:"error,omitempty"`
	ParseError     string    `json:"parseError,omitempty"`
}

const MaxSubscriptionRecords = 2000 // SubscriptionLogService.MaxEntries

type DailyUsage struct {
	Date     string `json:"date"`
	Upload   uint64 `json:"upload"`
	Download uint64 `json:"download"`
}

type Settings struct {
	KernelPath        string            `json:"kernelPath"`
	SOCKSPort         int               `json:"socksPort"`
	HTTPPort          int               `json:"httpPort"`
	Dark              bool              `json:"dark"`
	TCPOnly           bool              `json:"tcpOnly,omitempty"`
	AutoUpdate        bool              `json:"autoUpdate,omitempty"`
	AutoUpdateHours   int               `json:"autoUpdateHours,omitempty"`
	SystemProxy       bool              `json:"systemProxy,omitempty"`
	TUN               bool              `json:"tun,omitempty"`
	RoutingMode       string            `json:"routingMode,omitempty"`
	DNS               string            `json:"dns,omitempty"`
	BypassChina       bool              `json:"bypassChina"`
	AutoStart         bool              `json:"autoStart,omitempty"`
	CloseToTray       bool              `json:"closeToTray,omitempty"`
	AutoRepairProxy   bool              `json:"autoRepairProxy,omitempty"`
	AutoRestartKernel bool              `json:"autoRestartKernel,omitempty"`
	BackupNodeIDs     []string          `json:"backupNodeIds,omitempty"`
	LogRetentionDays  int               `json:"logRetentionDays,omitempty"`
	CoreMap           map[string]string `json:"coreMap,omitempty"`
}

func (s Settings) Validate() error {
	if err := s.validateBehavior(); err != nil {
		return err
	}
	if s.AutoUpdateHours < 0 || s.AutoUpdateHours > 720 {
		return fmt.Errorf("更新间隔须为 1–720 小时")
	}
	if s.SOCKSPort < 1024 || s.SOCKSPort > 65535 || s.HTTPPort < 1024 || s.HTTPPort > 65535 {
		return fmt.Errorf("端口须在 1024–65535 之间")
	}
	if s.HTTPPort == s.SOCKSPort {
		return fmt.Errorf("HTTP 和 SOCKS 不能使用同一个端口")
	}
	return nil
}

type State struct {
	Version               int                  `json:"version"`
	Settings              Settings             `json:"settings"`
	Nodes                 []Node               `json:"nodes"`
	Subscriptions         []Subscription       `json:"subscriptions"`
	SelectedID            string               `json:"selectedId,omitempty"`
	PrimarySubscriptionID string               `json:"primarySubscriptionId,omitempty"`
	SubscriptionRecords   []SubscriptionRecord `json:"subscriptionRecords,omitempty"`
	DailyUsage            []DailyUsage         `json:"dailyUsage,omitempty"`
}

func Default() State {
	// Match AppState.BypassCn in the original client. LoadGuarded decodes
	// onto these defaults, preserving an explicitly persisted false. Do not
	// omit false on save: missing and deliberately disabled are different.
	return State{Version: 1, Settings: Settings{SOCKSPort: 17890, HTTPPort: 17891, AutoUpdateHours: 12, BypassChina: true}}
}

func (s Settings) UpdateHours() int {
	if s.AutoUpdateHours == 0 {
		return 12
	}
	return s.AutoUpdateHours
}

func (s State) Selected() (Node, bool) {
	for _, n := range s.Nodes {
		if n.ID == s.SelectedID {
			return n, true
		}
	}
	return Node{}, false
}

func (s *State) RepairSelection() {
	s.RepairBackups()
	primaryValid := false
	for _, sub := range s.Subscriptions {
		if sub.ID == s.PrimarySubscriptionID && !sub.Disabled {
			primaryValid = true
		}
	}
	if !primaryValid {
		s.PrimarySubscriptionID = ""
		for _, sub := range s.Subscriptions {
			if !sub.Disabled {
				s.PrimarySubscriptionID = sub.ID
				break
			}
		}
	}
	if n, ok := s.Selected(); ok && s.NodeEnabled(n) {
		return
	}
	s.SelectedID = ""
	for _, n := range s.Nodes {
		if s.NodeEnabled(n) {
			s.SelectedID = n.ID
			break
		}
	}
}

func (s State) NodeEnabled(n Node) bool {
	if n.SubscriptionID == "" {
		return true
	}
	for _, sub := range s.Subscriptions {
		if sub.ID == n.SubscriptionID {
			return !sub.Disabled
		}
	}
	return false
}
