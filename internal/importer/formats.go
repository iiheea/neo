package importer

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"rain/internal/model"
)

// Node-list import deliberately does not impersonate the original client's
// whole-config passthrough. Local routing, DNS, chained outbounds and provider
// groups cannot be represented by model.Node and must not be silently dropped.
var errWholeConfig = errors.New("这是包含路由、DNS 或代理组的整份配置；目前仅支持节点列表，整次导入未保存")

func structuredInput(s string) bool {
	if strings.HasPrefix(s, "{") || strings.HasPrefix(s, "[") || strings.HasPrefix(s, "---") {
		return true
	}
	for _, line := range strings.Split(s, "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		key, _, hasKey := strings.Cut(t, ":")
		return hasKey && !strings.Contains(t, "://") && strings.TrimSpace(key) != ""
	}
	return false
}

func parseStructured(input string, subscription bool) ([]model.Node, error) {
	var value any
	if strings.HasPrefix(input, "{") || strings.HasPrefix(input, "[") {
		// yaml.v3 also accepts JSON, but the JSON decoder is needed to retain
		// number types and reject duplicate/security-sensitive object members.
		if !json.Valid([]byte(input)) {
			return nil, errors.New("JSON 格式无效，整次导入未保存")
		}
		if err := rejectJSONDuplicates(input); err != nil {
			return nil, err
		}
		d := json.NewDecoder(strings.NewReader(input))
		d.UseNumber()
		if d.Decode(&value) != nil {
			return nil, errors.New("JSON 格式无效，整次导入未保存")
		}
	} else {
		d := yaml.NewDecoder(strings.NewReader(input))
		var doc yaml.Node
		if d.Decode(&doc) != nil || !boundedYAML(&doc, 0, new(int)) || doc.Decode(&value) != nil {
			return nil, errors.New("Clash YAML 格式无效、过深或包含不支持的别名，整次导入未保存")
		}
		var extra yaml.Node
		if d.Decode(&extra) != io.EOF {
			return nil, errors.New("不支持多个 YAML 文档，整次导入未保存")
		}
	}
	if root, ok := value.(map[string]any); ok {
		if subscription {
			_, clash := root["proxies"]
			_, xray := root["outbounds"]
			if clash && xray {
				return nil, errors.New("订阅同时包含多种配置格式，未替换现有节点")
			}
			if clash {
				return parseClashRoot(map[string]any{"proxies": root["proxies"]})
			}
		}
		if _, ok := root["proxies"]; ok {
			return parseClashRoot(root)
		}
		if _, ok := root["outbounds"]; ok {
			if err := onlyKeys(root, "outbounds"); err != nil && !subscription {
				return nil, errWholeConfig
			}
			list, ok := root["outbounds"].([]any)
			if !ok {
				return nil, errors.New("Xray outbounds 必须是列表")
			}
			if subscription {
				proxies := make([]any, 0, len(list))
				for _, item := range list {
					if outbound, ok := item.(map[string]any); ok {
						switch outbound["protocol"] {
						case "freedom", "blackhole", "dns":
							continue
						}
					}
					proxies = append(proxies, item)
				}
				list = proxies
			}
			return parseXrayList(list)
		}
		if _, ok := root["protocol"]; ok {
			return parseXrayList([]any{root})
		}
		return nil, errors.New("未找到 Clash proxies 或 Xray outbounds 节点列表")
	}
	if list, ok := value.([]any); ok {
		return parseXrayList(list)
	}
	return nil, errors.New("订阅格式无效，整次导入未保存")
}

func boundedYAML(n *yaml.Node, depth int, count *int) bool {
	*count++
	if depth > 32 || *count > 100000 || n.Kind == yaml.AliasNode {
		return false
	}
	for _, child := range n.Content {
		if !boundedYAML(child, depth+1, count) {
			return false
		}
	}
	return true
}

func rejectJSONDuplicates(input string) error {
	d := json.NewDecoder(strings.NewReader(input))
	var walk func(int) error
	walk = func(depth int) error {
		if depth > 32 {
			return errors.New("JSON 嵌套过深，整次导入未保存")
		}
		t, err := d.Token()
		if err != nil {
			return errors.New("JSON 格式无效，整次导入未保存")
		}
		switch t {
		case json.Delim('{'):
			seen := map[string]bool{}
			for d.More() {
				key, err := d.Token()
				if err != nil {
					return err
				}
				name, ok := key.(string)
				if !ok || seen[name] {
					return errors.New("JSON 含重复字段，整次导入未保存")
				}
				seen[name] = true
				if err := walk(depth + 1); err != nil {
					return err
				}
			}
			_, err = d.Token()
		case json.Delim('['):
			for d.More() {
				if err := walk(depth + 1); err != nil {
					return err
				}
			}
			_, err = d.Token()
		}
		return err
	}
	return walk(0)
}

func normalizeNodes(input []model.Node, subscriptionID string) ([]model.Node, error) {
	if len(input) == 0 {
		return nil, errors.New("没有找到可用的节点")
	}
	if len(input) > 5000 {
		return nil, errors.New("单次最多导入 5000 个节点")
	}
	nodes := make([]model.Node, 0, len(input))
	seen := make(map[string]bool, len(input))
	for i, n := range input {
		n.SubscriptionID = subscriptionID
		if err := validateLinkSemantics(n, nil); err != nil {
			return nil, fmt.Errorf("第 %d 个节点：%w", i+1, err)
		}
		if err := n.Normalize(); err != nil {
			return nil, fmt.Errorf("第 %d 个节点：%w", i+1, err)
		}
		if !seen[n.ID] {
			nodes = append(nodes, n)
			seen[n.ID] = true
		}
	}
	return nodes, nil
}

func onlyKeys(m map[string]any, names ...string) error {
	allowed := make(map[string]bool, len(names))
	for _, name := range names {
		allowed[name] = true
	}
	for key := range m {
		if !allowed[key] {
			return errors.New("包含尚未支持的连接参数，整次导入未保存")
		}
	}
	return nil
}

func obj(v any) (map[string]any, error) {
	if v == nil {
		return map[string]any{}, nil
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, errors.New("节点参数类型错误，整次导入未保存")
	}
	return m, nil
}

func textValue(m map[string]any, key string) (string, error) {
	v, ok := m[key]
	if !ok || v == nil {
		return "", nil
	}
	if s, ok := v.(string); ok {
		return s, nil
	}
	return "", errors.New("节点文本参数类型错误，整次导入未保存")
}

func intValue(m map[string]any, key string) (int, error) {
	v, ok := m[key]
	if !ok {
		return 0, nil
	}
	var s string
	switch x := v.(type) {
	case int:
		return x, nil
	case json.Number:
		s = string(x)
	case string:
		s = x
	default:
		return 0, errors.New("节点整数参数类型错误，整次导入未保存")
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, errors.New("节点整数参数无效，整次导入未保存")
	}
	return n, nil
}

func boolValue(m map[string]any, key string) (bool, error) {
	v, ok := m[key]
	if !ok {
		return false, nil
	}
	if b, ok := v.(bool); ok {
		return b, nil
	}
	return false, errors.New("节点开关参数类型错误，整次导入未保存")
}

func assignText(m map[string]any, values map[string]*string) error {
	for key, dest := range values {
		v, err := textValue(m, key)
		if err != nil {
			return err
		}
		*dest = v
	}
	return nil
}

func oneObject(v any) (map[string]any, error) {
	a, ok := v.([]any)
	if !ok || len(a) != 1 {
		return nil, errors.New("每个出站必须恰好包含一个服务器或用户，整次导入未保存")
	}
	return obj(a[0])
}

func emptyOrFalse(v any) bool {
	if v == nil || v == false || v == "" || v == 0 || v == json.Number("0") {
		return true
	}
	switch x := v.(type) {
	case []any:
		return len(x) == 0
	case map[string]any:
		return len(x) == 0
	}
	return false
}

func rejectActive(m map[string]any, keys ...string) error {
	for _, key := range keys {
		if !emptyOrFalse(m[key]) {
			return errors.New("包含尚未支持的连接参数，整次导入未保存")
		}
	}
	return nil
}

func validateLinkQuery(protocol string, q url.Values) error {
	allowed := "security type sni peer pbk sid fp host path serviceName flow allowInsecure insecure skip-cert-verify encryption headerType pcs quicSecurity"
	if protocol == "hysteria2" || protocol == "hy2" {
		allowed += " obfs obfs-password alpn mport pinSHA256"
	}
	set := map[string]bool{}
	for _, key := range strings.Fields(allowed) {
		set[key] = true
	}
	for key, values := range q {
		if !set[key] || len(values) != 1 {
			return errors.New("节点链接含重复或尚未支持的参数，整次导入未保存")
		}
	}
	for _, key := range []string{"allowInsecure", "insecure", "skip-cert-verify"} {
		if v := q.Get(key); v != "" && !flagTrue(v) && !strings.EqualFold(v, "false") && !strings.EqualFold(v, "no") && v != "0" {
			return errors.New("证书校验参数无效，整次导入未保存")
		}
	}
	if enc := q.Get("encryption"); enc != "" && enc != "none" {
		return errors.New("暂不支持此加密设置，整次导入未保存")
	}
	if h := q.Get("headerType"); h != "" && h != "none" {
		return errors.New("暂不支持此伪装设置，整次导入未保存")
	}
	// Neo's legacy exporter writes these fields even when disabled. Recognize
	// only those inert defaults; an active certificate pin or QUIC encryption
	// must not silently disappear when translating the link.
	if q.Get("pcs") != "" {
		return errors.New("暂不支持此证书固定设置，整次导入未保存")
	}
	if v := q.Get("quicSecurity"); v != "" && v != "none" {
		return errors.New("暂不支持此 QUIC 加密设置，整次导入未保存")
	}
	return nil
}

func validateLinkSemantics(n model.Node, q url.Values) error {
	if n.Protocol == "wireguard" {
		return nil
	}
	if n.Flow != "" && n.Protocol != "vless" {
		return errors.New("此协议不支持 flow 参数，整次导入未保存")
	}
	if n.Security != "reality" && (n.PublicKey != "" || n.ShortID != "") || n.Security == "reality" && n.Protocol != "vless" {
		return errors.New("Reality 参数与协议或安全方式不匹配，整次导入未保存")
	}
	if n.Host != "" && n.Network != "ws" || n.Path != "" && n.Network != "ws" || n.ServiceName != "" && n.Network != "grpc" {
		return errors.New("传输方式与传输参数不匹配，整次导入未保存")
	}
	if q.Get("encryption") != "" && n.Protocol != "vless" {
		return errors.New("此协议不支持 encryption 参数，整次导入未保存")
	}
	if n.Protocol == "hysteria2" || n.Protocol == "hy2" {
		if n.Security != "" && n.Security != "tls" || n.Network != "" && n.Network != "hysteria" {
			return errors.New("Hysteria2 传输或安全参数冲突，整次导入未保存")
		}
	}
	security := n.Security
	if security == "" && (n.Protocol == "trojan" || n.Protocol == "hysteria2" || n.Protocol == "hy2") {
		security = "tls"
	}
	if (security == "" || security == "none") && (n.SNI != "" || n.Fingerprint != "") {
		return errors.New("TLS 参数与节点安全方式不匹配，整次导入未保存")
	}
	if n.Flow != "" && (n.Flow != "xtls-rprx-vision" || n.Network != "" && n.Network != "tcp" && n.Network != "raw" || security != "tls" && security != "reality") {
		return errors.New("此 VLESS flow 与传输或安全方式不匹配，整次导入未保存")
	}
	return nil
}
