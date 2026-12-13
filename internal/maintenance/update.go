// Package maintenance implements bounded, cancellable maintenance work. It has
// no UI access and never interprets a successful animation as an operation.
package maintenance

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	Version         = "0.2.1-rc.7"
	maxReleaseBytes = 2 << 20
	maxArchiveBytes = 256 << 20
)

var ErrNoCompatibleRelease = errors.New("暂无 Rain-Go Windows 兼容更新包")

type Asset struct {
	Name   string `json:"name"`
	URL    string `json:"browser_download_url"`
	Size   int64  `json:"size"`
	Digest string `json:"digest"`
}

type Release struct {
	Tag        string  `json:"tag_name"`
	Draft      bool    `json:"draft"`
	Prerelease bool    `json:"prerelease"`
	Assets     []Asset `json:"assets"`
}

type Update struct {
	Kind, Tag, Version, SHA256 string
	Asset                      Asset
	CurrentVersion             string
	New                        bool
}

type Updater struct {
	Client  *http.Client
	APIBase string // Defaults to official GitHub. Overridden only by local tests.
	// DownloadIdleTimeout limits time without received bytes, not total transfer time.
	// Zero uses 30 seconds. Log receives only download lifecycle changes.
	DownloadIdleTimeout time.Duration
	Log                 func(string)
}

func New(proxyPort int) *Updater {
	t := &http.Transport{DialContext: (&net.Dialer{Timeout: 10 * time.Second}).DialContext, TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 15 * time.Second, IdleConnTimeout: 10 * time.Second}
	if proxyPort > 0 && proxyPort <= 65535 {
		t.Proxy = http.ProxyURL(&url.URL{Scheme: "http", Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(proxyPort))})
	}
	return &Updater{Client: &http.Client{Transport: t, Timeout: 3 * time.Minute, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 || !officialURL(req.URL) {
			return errors.New("更新下载被重定向到非官方地址")
		}
		return nil
	}}}
}

func (u *Updater) Close() {
	if u != nil && u.Client != nil {
		u.Client.CloseIdleConnections()
	}
}

func officialURL(v *url.URL) bool {
	if v == nil || v.Scheme != "https" || v.User != nil || v.Port() != "" {
		return false
	}
	switch strings.ToLower(v.Hostname()) {
	case "api.github.com", "github.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com":
		return true
	}
	return false
}

func repository(kind string) (string, error) {
	switch kind {
	case "xray":
		return "XTLS/Xray-core", nil
	case "sing":
		return "SagerNet/sing-box", nil
	case "mihomo":
		return "MetaCubeX/mihomo", nil
	case "app":
		return "lubenwei-lian/neo", nil
	}
	return "", errors.New("未知更新类型")
}

func (u *Updater) get(ctx context.Context, address string, limit int64) ([]byte, error) {
	resp, err := u.request(ctx, address)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.ContentLength > limit {
		return nil, errors.New("更新响应超过大小限制")
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, errors.New("更新响应读取失败")
	}
	if int64(len(b)) > limit {
		return nil, errors.New("更新响应超过大小限制")
	}
	return b, nil
}

func (u *Updater) request(ctx context.Context, address string) (*http.Response, error) {
	v, err := url.Parse(address)
	if err != nil || !officialURL(v) && u.APIBase == "" {
		return nil, errors.New("拒绝访问非官方更新地址")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, errors.New("更新地址无效")
	}
	req.Header.Set("User-Agent", "Rain-Go/"+Version)
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := u.Client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("无法连接官方更新服务器，请检查网络后重试")
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("官方更新服务器返回 HTTP %d", resp.StatusCode)
	}
	return resp, nil
}

func (u *Updater) Check(ctx context.Context, kind, executable string) (Update, error) {
	r := Update{Kind: kind}
	repo, err := repository(kind)
	if err != nil {
		return r, err
	}
	base := u.APIBase
	if base == "" {
		base = "https://api.github.com"
	}
	b, err := u.get(ctx, base+"/repos/"+repo+"/releases/latest", maxReleaseBytes)
	if err != nil {
		return r, err
	}
	var release Release
	if json.Unmarshal(b, &release) != nil || release.Tag == "" || release.Draft || release.Prerelease || len(release.Assets) > 1000 {
		return r, errors.New("官方稳定版发布信息无效")
	}
	r.Tag = release.Tag
	r.Version = releaseVersion(release.Tag)
	if r.Version == "" {
		return r, errors.New("官方发布版本号无法识别")
	}
	for _, a := range release.Assets {
		if assetMatches(kind, release.Tag, a.Name) {
			if r.Asset.Name != "" {
				return r, errors.New("官方发布包含多个候选更新包，已停止安装")
			}
			r.Asset = a
		}
	}
	if r.Asset.Name == "" {
		if kind == "app" {
			return r, ErrNoCompatibleRelease
		}
		return r, errors.New("官方发布没有兼容的 Windows amd64 更新包")
	}
	if r.Asset.Size <= 0 || r.Asset.Size > maxArchiveBytes {
		return r, errors.New("官方更新包大小无效或超过 256 MB")
	}
	if u.APIBase == "" {
		v, err := url.Parse(r.Asset.URL)
		if err != nil || !officialURL(v) || v.Hostname() != "github.com" || !strings.HasPrefix(v.Path, "/"+repo+"/releases/download/") {
			return r, errors.New("更新资产不属于该官方仓库")
		}
	}
	r.SHA256 = digestHex(r.Asset.Digest)
	if r.SHA256 == "" {
		r.SHA256, err = u.checksum(ctx, release, r.Asset)
		if err != nil {
			return r, err
		}
	}
	if kind == "app" {
		r.CurrentVersion = Version
	} else if executable != "" {
		r.CurrentVersion, err = BinaryVersion(ctx, kind, executable)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return r, err
		}
	}
	r.New = r.CurrentVersion == "" || compareVersion(r.Version, r.CurrentVersion) > 0
	return r, nil
}

func releaseVersion(tag string) string {
	tag = strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(tag, "desktop-"), "rain-go-"), "v")
	if regexp.MustCompile(`^\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?$`).MatchString(tag) {
		return tag
	}
	return ""
}

func compareVersion(a, b string) int {
	clean := func(s string) []string {
		s, _, _ = strings.Cut(strings.TrimPrefix(s, "v"), "+")
		return strings.SplitN(s, "-", 2)
	}
	aa, bb := clean(a), clean(b)
	ap, bp := strings.Split(aa[0], "."), strings.Split(bb[0], ".")
	for i := 0; i < 3; i++ {
		var x, y int
		if i < len(ap) {
			x, _ = strconv.Atoi(ap[i])
		}
		if i < len(bp) {
			y, _ = strconv.Atoi(bp[i])
		}
		if x > y {
			return 1
		}
		if x < y {
			return -1
		}
	}
	if len(aa) == 1 && len(bb) > 1 {
		return 1
	}
	if len(aa) > 1 && len(bb) == 1 {
		return -1
	}
	if len(aa) > 1 && len(bb) > 1 {
		ap, bp := strings.Split(aa[1], "."), strings.Split(bb[1], ".")
		for i := 0; i < min(len(ap), len(bp)); i++ {
			x, y := ap[i], bp[i]
			xn, yn := decimalIdentifier(x), decimalIdentifier(y)
			if xn && yn {
				x, y = strings.TrimLeft(x, "0"), strings.TrimLeft(y, "0")
				if len(x) != len(y) {
					if len(x) > len(y) {
						return 1
					}
					return -1
				}
			} else if xn != yn {
				if xn {
					return -1
				}
				return 1
			}
			if order := strings.Compare(x, y); order != 0 {
				return order
			}
		}
		if len(ap) > len(bp) {
			return 1
		}
		if len(ap) < len(bp) {
			return -1
		}
	}
	return 0
}

func decimalIdentifier(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func assetMatches(kind, tag, name string) bool {
	switch kind {
	case "xray":
		return name == "Xray-windows-64.zip"
	case "sing":
		return name == "sing-box-"+strings.TrimPrefix(tag, "v")+"-windows-amd64.zip"
	case "mihomo":
		return name == "mihomo-windows-amd64-v1-"+tag+".zip"
	case "app":
		// Existing WinUI installers share the Rain name. Require the Go-specific
		// archive name, then verify Go build metadata and BUILD.json before use.
		return name == "Rain-Go-"+releaseVersion(tag)+"-windows-amd64.zip" || name == "RainGo-"+releaseVersion(tag)+"-windows-amd64.zip"
	}
	return false
}

func digestHex(s string) string {
	if !strings.HasPrefix(strings.ToLower(s), "sha256:") {
		return ""
	}
	s = strings.TrimSpace(s[len("sha256:"):])
	if len(s) != 64 {
		return ""
	}
	if _, err := hex.DecodeString(s); err != nil {
		return ""
	}
	return strings.ToLower(s)
}

func (u *Updater) checksum(ctx context.Context, release Release, target Asset) (string, error) {
	for _, a := range release.Assets {
		lower := strings.ToLower(a.Name)
		if lower != strings.ToLower(target.Name)+".sha256" && lower != strings.ToLower(target.Name)+".dgst" && lower != "sha256sums" && lower != "sha256sums.txt" && lower != "checksums.txt" && lower != "sing-box-"+strings.TrimPrefix(release.Tag, "v")+"-checksums.txt" {
			continue
		}
		b, err := u.get(ctx, a.URL, 1<<20)
		if err != nil {
			return "", err
		}
		if sum := parseChecksum(string(b), target.Name, strings.HasPrefix(lower, strings.ToLower(target.Name)+".")); sum != "" {
			return sum, nil
		}
	}
	return "", errors.New("官方未提供可核验的 SHA-256，已拒绝下载安装")
}

func parseChecksum(text, name string, sidecar bool) string {
	var found string
	valid := regexp.MustCompile(`(?i)^[0-9a-f]{64}$`)
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		fields := strings.Fields(line)
		var sum string
		if len(fields) == 1 && sidecar && valid.MatchString(fields[0]) {
			sum = fields[0]
		}
		if len(fields) == 2 && valid.MatchString(fields[0]) && strings.TrimPrefix(fields[1], "*") == name {
			sum = fields[0]
		}
		if strings.HasPrefix(strings.ToUpper(line), "SHA2-256("+strings.ToUpper(name)+")=") || strings.HasPrefix(strings.ToUpper(line), "SHA256 ("+strings.ToUpper(name)+") =") {
			_, value, ok := strings.Cut(line, "=")
			if ok && valid.MatchString(strings.TrimSpace(value)) {
				sum = strings.TrimSpace(value)
			}
		}
		if sum != "" {
			sum = strings.ToLower(sum)
			if found != "" && found != sum {
				return ""
			}
			found = sum
		}
	}
	return found
}
