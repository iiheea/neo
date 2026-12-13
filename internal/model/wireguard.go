package model

import (
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/netip"
	"strings"
)

func WireGuardKey(s string) (string, error) {
	var b []byte
	var err error
	if len(s) == 64 {
		b, err = hex.DecodeString(s)
	} else {
		for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
			b, err = enc.DecodeString(s)
			if err == nil {
				break
			}
		}
	}
	if err != nil || len(b) != 32 {
		return "", fmt.Errorf("WireGuard 密钥必须为 32 字节")
	}
	nonzero := false
	for _, v := range b {
		nonzero = nonzero || v != 0
	}
	if !nonzero {
		return "", fmt.Errorf("WireGuard 密钥不能全为零")
	}
	return base64.StdEncoding.EncodeToString(b), nil
}

func (n Node) hasWireGuardFields() bool {
	return n.WGPrivateKey != "" || n.WGPublicKey != "" || n.WGPresharedKey != "" || n.WGAddress != "" || n.WGAllowedIPs != "" || n.WGReserved != "" || n.WGDNS != "" || n.WGMTU != 0 || n.WGKeepalive != 0
}

func (n *Node) normalizeWireGuard() error {
	if n.Network != "" && n.Network != "udp" || n.Security != "" && n.Security != "none" || n.UUID != "" || n.Password != "" || n.Auth != "" || n.CertPin != "" || n.PortRange != "" || n.Cipher != "" || n.Flow != "" || n.SNI != "" || n.PublicKey != "" || n.ShortID != "" || n.Fingerprint != "" || n.Host != "" || n.Path != "" || n.ServiceName != "" {
		return fmt.Errorf("WireGuard 包含不匹配的传输或安全参数")
	}
	var err error
	if n.WGPrivateKey, err = WireGuardKey(n.WGPrivateKey); err != nil {
		return err
	}
	if n.WGPublicKey, err = WireGuardKey(n.WGPublicKey); err != nil {
		return err
	}
	if n.WGPresharedKey != "" {
		if n.WGPresharedKey, err = WireGuardKey(n.WGPresharedKey); err != nil {
			return err
		}
	}
	if n.WGAddress, err = wireGuardAddresses(n.WGAddress, false); err != nil {
		return err
	}
	if n.WGAllowedIPs == "" {
		n.WGAllowedIPs = "0.0.0.0/0,::/0"
	}
	if n.WGAllowedIPs, err = wireGuardAddresses(n.WGAllowedIPs, true); err != nil {
		return err
	}
	if n.WGReserved != "" {
		b, e := base64.StdEncoding.DecodeString(n.WGReserved)
		if e != nil || len(b) != 3 {
			return fmt.Errorf("WireGuard reserved 必须为 3 字节 Base64")
		}
		n.WGReserved = base64.StdEncoding.EncodeToString(b)
	}
	if n.WGMTU == 0 {
		n.WGMTU = 1280
	}
	if n.WGMTU < 576 || n.WGMTU > 9000 || n.WGKeepalive < 0 || n.WGKeepalive > 65535 {
		return fmt.Errorf("WireGuard MTU 或心跳间隔无效")
	}
	if n.WGDNS != "" {
		parts := strings.Split(n.WGDNS, ",")
		for i, p := range parts {
			a, e := netip.ParseAddr(strings.TrimSpace(p))
			if e != nil {
				return fmt.Errorf("WireGuard DNS 必须为 IP 地址")
			}
			parts[i] = a.String()
		}
		n.WGDNS = strings.Join(parts, ",")
	}
	n.Network, n.Security = "udp", "none"
	n.ID = n.StableID()
	return nil
}

func wireGuardAddresses(s string, mask bool) (string, error) {
	parts := strings.Split(s, ",")
	if len(parts) > 16 {
		return "", fmt.Errorf("WireGuard 地址数量过多")
	}
	seen := map[string]bool{}
	for i, p := range parts {
		v, e := netip.ParsePrefix(strings.TrimSpace(p))
		if e != nil {
			return "", fmt.Errorf("WireGuard 地址必须为 IP/前缀")
		}
		if !mask && (v.Addr().IsUnspecified() || v.Addr().IsMulticast()) {
			return "", fmt.Errorf("WireGuard 接口地址不能为未指定或组播地址")
		}
		if mask {
			v = v.Masked()
		}
		parts[i] = v.String()
		if seen[parts[i]] {
			return "", fmt.Errorf("WireGuard 地址重复")
		}
		seen[parts[i]] = true
	}
	return strings.Join(parts, ","), nil
}
