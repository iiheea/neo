// Package neoimport reads an installed Neo data snapshot without modifying it
// and converts only values supported by Rain-Go into a separate data directory.
package neoimport

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"rain/internal/importer"
	"rain/internal/model"
	"rain/internal/store"
)

const (
	maxStateBytes = 16 << 20
	maxCacheBytes = 32 << 20
	maxNodes      = 20_000
)

type Report struct {
	Subscriptions            int
	Nodes                    int
	ManualNodes              int
	SkippedNodes             int
	UnsupportedSubscriptions int
	SkippedByScheme          map[string]int
}

type sourceState struct {
	Subscriptions         []sourceSubscription `json:"Subscriptions"`
	ManualLinks           []string             `json:"ManualLinks"`
	PrimarySubscriptionID string               `json:"PrimarySubscriptionId"`
	LastNodeName          string               `json:"LastNodeName"`
	LastNodeSourceID      string               `json:"LastNodeSourceId"`
	BypassCn              *bool                `json:"BypassCn"`
}

type sourceSubscription struct {
	ID        string `json:"Id"`
	Name      string `json:"Name"`
	URL       string `json:"Url"`
	Enabled   *bool  `json:"Enabled"`
	Upload    int64  `json:"SubUpload"`
	Download  int64  `json:"SubDownload"`
	Total     int64  `json:"SubTotal"`
	Expire    int64  `json:"SubExpireUnix"`
	LastFetch int64  `json:"LastFetchUnix"`
}

// Import creates a Rain-Go state from the source snapshot. It refuses overlapping
// directories and never replaces an existing Rain-Go state.
func Import(sourceDir, targetDir string) (Report, error) {
	var report Report
	source, err := filepath.Abs(sourceDir)
	if err != nil {
		return report, errors.New("原版数据目录无效")
	}
	target, err := filepath.Abs(targetDir)
	if err != nil || pathsOverlap(source, target) {
		return report, errors.New("原版与 Rain-Go 数据目录必须完全分开")
	}
	if _, err := os.Stat(filepath.Join(target, "state.json")); err == nil {
		return report, errors.New("Rain-Go 已有数据，未覆盖")
	} else if !errors.Is(err, os.ErrNotExist) {
		return report, errors.New("无法检查 Rain-Go 数据目录，未写入")
	}

	state, report, err := Read(source)
	if err != nil {
		return report, err
	}
	if err = store.Save(target, state); err != nil {
		return report, fmt.Errorf("Rain-Go 独立数据写入失败：%w", err)
	}
	loaded, err := store.Load(target)
	if err != nil || len(loaded.Nodes) != report.Nodes || len(loaded.Subscriptions) != report.Subscriptions {
		return report, errors.New("Rain-Go 导入结果校验失败")
	}
	return report, nil
}

// Read parses a Neo data snapshot in memory only. It does not create or modify files.
func Read(sourceDir string) (model.State, Report, error) {
	state := model.Default()
	var report Report
	source, err := filepath.Abs(sourceDir)
	if err != nil {
		return state, report, errors.New("原版数据目录无效")
	}

	stateBytes, err := readBounded(filepath.Join(source, "state.json"), maxStateBytes)
	if err != nil {
		return state, report, errors.New("无法读取原版 state.json")
	}
	var src sourceState
	if json.Unmarshal(stateBytes, &src) != nil {
		return state, report, errors.New("原版 state.json 格式无效，未导入")
	}
	if src.BypassCn != nil {
		state.Settings.BypassChina = *src.BypassCn
	}

	cache := map[string]string{}
	cacheBytes, cacheErr := readBounded(filepath.Join(source, "subscription-cache.json"), maxCacheBytes)
	if cacheErr == nil {
		if json.Unmarshal(cacheBytes, &cache) != nil {
			return state, report, errors.New("原版订阅缓存格式无效，未导入")
		}
	} else if !errors.Is(cacheErr, os.ErrNotExist) {
		return state, report, errors.New("无法读取原版订阅缓存，未导入")
	}

	seenSubs := make(map[string]bool, len(src.Subscriptions))
	seenNodes := make(map[string]bool)
	state.Subscriptions = make([]model.Subscription, 0, len(src.Subscriptions))
	for index, sub := range src.Subscriptions {
		id := strings.TrimSpace(sub.ID)
		if id == "" {
			id = fallbackID(sub.Name, sub.URL)
		}
		if seenSubs[id] {
			return model.Default(), report, errors.New("原版订阅标识重复，未导入")
		}
		seenSubs[id] = true
		name := strings.TrimSpace(sub.Name)
		if name == "" {
			name = fmt.Sprintf("订阅 %d", index+1)
		}
		enabled := true // Neo's persisted model defaults an omitted Enabled field to true.
		if sub.Enabled != nil {
			enabled = *sub.Enabled
		}
		item := model.Subscription{ID: id, Name: name, URL: strings.TrimSpace(sub.URL), Disabled: !enabled}
		if sub.LastFetch > 0 {
			item.UpdatedAt = time.Unix(sub.LastFetch, 0)
			item.AttemptedAt = item.UpdatedAt
			item.Quota.Upload = int64ptr(sub.Upload)
			item.Quota.Download = int64ptr(sub.Download)
			if sub.Total > 0 {
				item.Quota.Total = int64ptr(sub.Total)
			}
			if sub.Expire > 0 {
				item.Quota.Expire = int64ptr(sub.Expire)
			}
		}
		state.Subscriptions = append(state.Subscriptions, item)
		report.Subscriptions++

		if raw, ok := cache[sub.ID]; ok && strings.TrimSpace(raw) != "" {
			nodes, skippedByScheme, unsupported := parseCompatible(raw, id)
			report.addSkipped(skippedByScheme)
			report.UnsupportedSubscriptions += unsupported
			for _, n := range nodes {
				if !seenNodes[n.ID] {
					seenNodes[n.ID] = true
					state.Nodes = append(state.Nodes, n)
				}
			}
		}
		if len(state.Nodes) > maxNodes {
			return model.Default(), Report{}, errors.New("原版节点数量超过导入上限，未导入")
		}
	}

	for _, raw := range src.ManualLinks {
		nodes, skippedByScheme, unsupported := parseCompatible(raw, "")
		report.addSkipped(skippedByScheme)
		report.UnsupportedSubscriptions += unsupported
		for _, n := range nodes {
			if !seenNodes[n.ID] {
				seenNodes[n.ID] = true
				state.Nodes = append(state.Nodes, n)
				report.ManualNodes++
			}
		}
		if len(state.Nodes) > maxNodes {
			return model.Default(), Report{}, errors.New("原版节点数量超过导入上限，未导入")
		}
	}

	state.PrimarySubscriptionID = strings.TrimSpace(src.PrimarySubscriptionID)
	if state.PrimarySubscriptionID == "" {
		state.PrimarySubscriptionID = strings.TrimSpace(src.LastNodeSourceID)
	}
	for _, n := range state.Nodes {
		if n.Name == src.LastNodeName && (src.LastNodeSourceID == "" || n.SubscriptionID == src.LastNodeSourceID) {
			state.SelectedID = n.ID
			break
		}
	}
	state.RepairSelection()
	report.Nodes = len(state.Nodes)
	return state, report, nil
}

func readBounded(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, errors.New("source file is not a bounded regular file")
	}
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(b)) > limit {
		return nil, errors.New("source file exceeds limit")
	}
	return b, nil
}

func parseCompatible(raw, subscriptionID string) ([]model.Node, map[string]int, int) {
	text := strings.TrimSpace(strings.TrimPrefix(raw, "\ufeff"))
	if text == "" {
		return nil, nil, 0
	}
	if nodes, err := importer.Parse(text, subscriptionID); err == nil {
		return nodes, nil, 0
	}

	// The source parser accepts multiple base64 export variants. Decode at most
	// twice, only in memory, then retry links one by one so one unsupported scheme
	// does not discard compatible nodes from the same subscription.
	candidates := []string{text}
	for level := 0; level < 2; level++ {
		previous := candidates[len(candidates)-1]
		decoded, ok := decodeBase64(previous)
		if !ok || decoded == previous {
			break
		}
		candidates = append(candidates, decoded)
		if nodes, err := importer.Parse(decoded, subscriptionID); err == nil {
			return nodes, nil, 0
		}
	}

	for i := len(candidates) - 1; i >= 0; i-- {
		candidate := candidates[i]
		if !strings.Contains(candidate, "://") {
			continue
		}
		var nodes []model.Node
		skipped := map[string]int{}
		for _, line := range strings.Split(strings.ReplaceAll(candidate, "\r", ""), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			if !strings.Contains(line, "://") {
				continue
			}
			parsed, err := importer.Parse(line, subscriptionID)
			if err != nil {
				skipped[schemeOf(line)]++
				continue
			}
			nodes = append(nodes, parsed...)
		}
		if len(nodes) > 0 || len(skipped) > 0 {
			return dedupe(nodes), skipped, 0
		}
	}
	return nil, nil, 1
}

func schemeOf(line string) string {
	index := strings.Index(line, "://")
	if index <= 0 {
		return "unknown"
	}
	name := strings.ToLower(line[:index])
	for _, r := range name {
		if !(r >= 'a' && r <= 'z') && !(r >= '0' && r <= '9') && r != '+' && r != '-' && r != '.' {
			return "unknown"
		}
	}
	return name
}

func (r *Report) addSkipped(byScheme map[string]int) {
	if len(byScheme) == 0 {
		return
	}
	if r.SkippedByScheme == nil {
		r.SkippedByScheme = make(map[string]int)
	}
	for scheme, count := range byScheme {
		r.SkippedNodes += count
		r.SkippedByScheme[scheme] += count
	}
}

func decodeBase64(input string) (string, bool) {
	compact := strings.Join(strings.Fields(input), "")
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		b, err := enc.DecodeString(compact)
		if err == nil && len(b) > 0 {
			return string(b), true
		}
	}
	return "", false
}

func dedupe(nodes []model.Node) []model.Node {
	seen := make(map[string]bool, len(nodes))
	result := nodes[:0]
	for _, n := range nodes {
		if !seen[n.ID] {
			seen[n.ID] = true
			result = append(result, n)
		}
	}
	return result
}

func fallbackID(name, address string) string {
	// Hash an absent source identifier; never put the URL itself in the ID.
	h := sha256.Sum256([]byte(strings.TrimSpace(name) + "\x00" + strings.TrimSpace(address)))
	return "neo-import-" + hex.EncodeToString(h[:12])
}

func int64ptr(v int64) *int64 { return &v }

func pathsOverlap(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if strings.EqualFold(a, b) {
		return true
	}
	return pathWithin(a, b) || pathWithin(b, a)
}

func pathWithin(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}
