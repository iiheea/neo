// Package warp registers only after an explicit user action. Registration is a
// bounded, cancellable Cloudflare HTTPS request; credentials never enter logs.
package warp

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"rain/internal/model"
)

const endpoint = "https://api.cloudflareclient.com/v0a2158/reg"

type Registrar struct {
	Client   *http.Client
	Endpoint string
}

func New(proxyPort int) *Registrar {
	t := &http.Transport{DialContext: (&net.Dialer{Timeout: 8 * time.Second}).DialContext, TLSHandshakeTimeout: 8 * time.Second, ResponseHeaderTimeout: 12 * time.Second, IdleConnTimeout: 5 * time.Second}
	if proxyPort > 0 && proxyPort <= 65535 {
		t.Proxy = http.ProxyURL(&url.URL{Scheme: "socks5", Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(proxyPort))})
	}
	return &Registrar{Endpoint: endpoint, Client: &http.Client{Transport: t, Timeout: 20 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return errors.New("拒绝注册接口重定向") }}}
}

func (r *Registrar) Close() { r.Client.CloseIdleConnections() }

func (r *Registrar) Register(ctx context.Context) (model.Node, error) {
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return model.Node{}, errors.New("无法生成 WireGuard 密钥")
	}
	body := map[string]string{"key": base64.StdEncoding.EncodeToString(key.PublicKey().Bytes()), "install_id": "", "fcm_token": "", "tos": time.Now().UTC().Format("2006-01-02T15:04:05.000Z"), "model": "PC", "serial_number": "", "locale": "en-US", "type": "a"}
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.Endpoint, bytes.NewReader(b))
	if err != nil {
		return model.Node{}, errors.New("注册地址无效")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "okhttp/3.12.1")
	req.Header.Set("CF-Client-Version", "a-6.10-2158")
	resp, err := r.Client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return model.Node{}, ctx.Err()
		}
		return model.Node{}, errors.New("无法连接 Cloudflare 注册接口")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return model.Node{}, fmt.Errorf("Cloudflare 注册返回 HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > 1<<20 {
		return model.Node{}, errors.New("Cloudflare 注册响应过大")
	}
	b, err = io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	if err != nil || len(b) > 1<<20 {
		return model.Node{}, errors.New("Cloudflare 注册响应读取失败或过大")
	}
	return registrationNode(b, base64.StdEncoding.EncodeToString(key.Bytes()))
}

func registrationNode(b []byte, private string) (model.Node, error) {
	var response struct {
		Config struct {
			ClientID  string `json:"client_id"`
			Interface struct {
				Addresses struct{ V4, V6 string } `json:"addresses"`
			} `json:"interface"`
			Peers []struct {
				PublicKey string                        `json:"public_key"`
				Endpoint  struct{ Host, V4, V6 string } `json:"endpoint"`
			} `json:"peers"`
		} `json:"config"`
	}
	if json.Unmarshal(b, &response) != nil || len(response.Config.Peers) != 1 {
		return model.Node{}, errors.New("Cloudflare 注册缺少唯一 Peer 配置")
	}
	cfg := response.Config
	peer := cfg.Peers[0]
	host := peer.Endpoint.Host
	if host == "" {
		host = peer.Endpoint.V4
	}
	if host == "" {
		host = peer.Endpoint.V6
	}
	server, portText, err := net.SplitHostPort(host)
	if err != nil {
		return model.Node{}, errors.New("Cloudflare Endpoint 无效")
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		return model.Node{}, errors.New("Cloudflare Endpoint 端口无效")
	}
	addresses := []string{}
	for _, raw := range []string{cfg.Interface.Addresses.V4, cfg.Interface.Addresses.V6} {
		if raw == "" {
			continue
		}
		if a, e := netip.ParseAddr(raw); e == nil {
			addresses = append(addresses, fmt.Sprintf("%s/%d", a, a.BitLen()))
		} else {
			return model.Node{}, errors.New("Cloudflare 接口地址无效")
		}
	}
	if cfg.ClientID == "" || len(addresses) == 0 {
		return model.Node{}, errors.New("Cloudflare 注册缺少地址或 reserved")
	}
	n := model.Node{Protocol: "wireguard", Name: "WARP", Server: server, Port: port, WGPrivateKey: private, WGPublicKey: peer.PublicKey, WGAddress: strings.Join(addresses, ","), WGReserved: cfg.ClientID, WGMTU: 1280, WGKeepalive: 25, WGDNS: "1.1.1.1,2606:4700:4700::1111"}
	if err = n.Normalize(); err != nil {
		return model.Node{}, errors.New("Cloudflare 返回的 WireGuard 配置未通过校验")
	}
	return n, nil
}
