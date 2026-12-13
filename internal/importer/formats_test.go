package importer

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"rain/internal/kernel"
	"rain/internal/model"
)

const testUUID = "00000000-0000-4000-8000-000000000001"

func TestClashNodeListsPreserveConnectionFields(t *testing.T) {
	input := `# A URL in a comment must not cause link-format detection: https://example.test/
proxies:
  - {name: 'VLESS # name', type: vless, server: '2001:db8::1', port: 443, uuid: ` + testUUID + `, tls: true, servername: example.com, client-fingerprint: chrome, flow: xtls-rprx-vision, reality-opts: {public-key: test-key, short-id: abcd}}
  - name: VMess
    type: vmess
    server: example.com
    port: '443'
    uuid: ` + testUUID + `
    alterId: 0
    cipher: auto
    tls: true
    servername: example.com
    network: ws
    ws-opts:
      path: '/socket?x=https://example.test/'
      headers: {Host: ws.example.com}
  - {name: Trojan, type: trojan, server: example.com, port: 443, password: 'test # password', sni: example.com, network: grpc, grpc-opts: {grpc-service-name: tunnel}}
  - {name: SS, type: ss, server: example.com, port: 8388, cipher: aes-128-gcm, password: test-password, udp: true}
  - {name: H2, type: hysteria2, server: example.com, password: test-password, sni: example.com, ports: '20000-20100', alpn: [h3], fingerprint: '` + strings.Repeat("a", 64) + `'}
  - {name: SOCKS, type: socks5, server: localhost, port: 1080, username: user, password: pass}
  - {name: HTTP, type: http, server: example.com, port: 443, username: user, password: pass, tls: true, sni: example.com}
`
	nodes, err := Parse(input, "test-sub")
	if err != nil {
		t.Fatal(err)
	}
	if len(nodes) != 7 {
		t.Fatalf("got %d nodes", len(nodes))
	}
	for _, n := range nodes {
		if n.ID == "" || n.SubscriptionID != "test-sub" {
			t.Fatal("structured import lost subscription identity")
		}
	}
	if n := nodes[0]; n.Name != "VLESS # name" || n.Address() != "[2001:db8::1]:443" || n.Security != "reality" || n.PublicKey != "test-key" || n.ShortID != "abcd" || n.Flow != "xtls-rprx-vision" {
		t.Fatal("VLESS Reality identity, TLS or flow not preserved")
	}
	if n := nodes[1]; n.Protocol != "vmess" || n.Security != "tls" || n.Network != "ws" || n.Host != "ws.example.com" || n.Path != "/socket?x=https://example.test/" || n.Port != 443 {
		t.Fatal("VMess TLS or WebSocket fields not preserved")
	}
	if n := nodes[2]; n.Password != "test # password" || n.Network != "grpc" || n.ServiceName != "tunnel" || n.Security != "tls" {
		t.Fatal("Trojan authentication or gRPC service not preserved")
	}
	if n := nodes[4]; n.Protocol != "hysteria2" || n.Port != 443 || n.Auth != "test-password" || n.PortRange != "20000-20100" || n.CertPin != strings.Repeat("a", 64) {
		t.Fatal("Hysteria2 parameters not preserved")
	}
	if n := nodes[6]; n.Protocol != "http" || n.Security != "tls" || n.UUID != "user" || n.Password != "pass" {
		t.Fatal("HTTPS authentication or TLS not preserved")
	}
}

func TestClashRejectsWholeConfigsUnsupportedAndUnsafeNodesAtomically(t *testing.T) {
	base := `{name: test, type: vless, server: example.com, port: 443, uuid: ` + testUUID + `, tls: true, sni: example.com}`
	cases := map[string]string{
		"rules":          "proxies: [" + base + "]\nrules: [MATCH,test]",
		"DNS":            "proxies: [" + base + "]\ndns: {enable: true}",
		"groups":         "proxies: [" + base + "]\nproxy-groups: [{name: auto, type: select, proxies: [test]}]",
		"providers":      "proxy-providers: {remote: {type: http, url: https://example.com/test}}\nproxies: [" + base + "]",
		"duplicate TLS":  "proxies:\n - {type: trojan, name: test, server: example.com, port: 443, password: secret, skip-cert-verify: false, skip-cert-verify: true}",
		"bypass":         strings.Replace("proxies: ["+base+"]", "tls: true", "tls: true, skip-cert-verify: true", 1),
		"bypass string":  strings.Replace("proxies: ["+base+"]", "tls: true", "tls: true, skip-cert-verify: 'false'", 1),
		"TLS ECH":        strings.Replace("proxies: ["+base+"]", "tls: true", "tls: true, ech-opts: {enable: true}", 1),
		"XHTTP":          strings.Replace("proxies: ["+base+"]", "tls: true", "network: xhttp, tls: true", 1),
		"WS early data":  strings.Replace("proxies: ["+base+"]", "tls: true", "network: ws, ws-opts: {path: /, max-early-data: 2048}, tls: true", 1),
		"chain":          strings.Replace("proxies: ["+base+"]", "tls: true", "dialer-proxy: another-node, tls: true", 1),
		"unknown option": strings.Replace("proxies: ["+base+"]", "tls: true", "unknown-key: value, tls: true", 1),
		"unsupported":    "proxies: [" + base + ", {name: new, type: tuic, server: example.com, port: 443}]",
		"anchors":        "proxies:\n - &node " + base + "\n - *node",
		"multiple docs":  "proxies: [" + base + "]\n---\nproxies: [" + base + "]",
		"no type":        "proxies: [{name: test, server: example.com, port: 443}]",
		"integer pass":   "proxies: [{type: trojan, server: example.com, port: 443, password: 1234}]",
		"protocol opts":  "proxies: [{type: socks5, server: example.com, port: 1080, cipher: aes-128-gcm}]",
		"HY2 conflict":   "proxies: [{type: hysteria2, server: example.com, password: secret, network: ws}]",
		"SS no cipher":   "proxies: [{type: ss, server: example.com, port: 8388, password: secret}]",
		"inert SNI":      strings.Replace("proxies: ["+base+"]", "tls: true", "tls: false", 1),
	}
	for name, input := range cases {
		t.Run(name, func(t *testing.T) {
			if nodes, err := Parse(input, "sub"); err == nil || len(nodes) != 0 {
				t.Fatal("unsafe, unsupported or partial input accepted")
			}
		})
	}
}

func TestXrayOutboundsRoundTripSupportedProtocols(t *testing.T) {
	cases := []model.Node{
		{Name: "vless", Protocol: "vless", Server: "example.com", Port: 443, UUID: testUUID, Network: "tcp", Security: "reality", SNI: "example.com", PublicKey: "test-key", ShortID: "abcd", Fingerprint: "chrome", Flow: "xtls-rprx-vision"},
		{Name: "vmess", Protocol: "vmess", Server: "example.com", Port: 443, UUID: testUUID, Network: "ws", Path: "/socket", Host: "ws.example.com", Security: "tls", SNI: "example.com"},
		{Name: "trojan", Protocol: "trojan", Server: "example.com", Port: 443, Password: "test-password", Network: "grpc", ServiceName: "tunnel", Security: "tls", SNI: "example.com"},
		{Name: "SS", Protocol: "shadowsocks", Server: "example.com", Port: 8388, Password: "test-password", Cipher: "aes-128-gcm"},
		{Name: "H2", Protocol: "hysteria2", Server: "example.com", Port: 443, Auth: "test-password", SNI: "example.com"},
		{Name: "SOCKS", Protocol: "socks", Server: "127.0.0.1", Port: 1080, UUID: "user", Password: "pass"},
		{Name: "HTTPS", Protocol: "http", Server: "example.com", Port: 443, UUID: "user", Password: "pass", Security: "tls", SNI: "example.com"},
	}
	var outs []any
	for _, original := range cases {
		t.Run(original.Protocol, func(t *testing.T) {
			if err := original.Normalize(); err != nil {
				t.Fatal(err)
			}
			config, err := kernel.Config(original, model.Default().Settings)
			if err != nil {
				t.Fatal(err)
			}
			var root map[string]any
			if err = json.Unmarshal(config, &root); err != nil {
				t.Fatal(err)
			}
			out := root["outbounds"].([]any)[0].(map[string]any)
			out["tag"] = original.Name
			outs = append(outs, out)
			b, _ := json.Marshal(out)
			nodes, err := Parse(string(b), "")
			if err != nil {
				t.Fatal(err)
			}
			if len(nodes) != 1 || nodes[0] != original {
				t.Fatal("Xray outbound round-trip changed connection fields")
			}
		})
	}
	for name, root := range map[string]any{"list": outs, "object": map[string]any{"outbounds": outs}} {
		b, _ := json.Marshal(root)
		nodes, err := Parse(string(b), "roundtrip")
		if err != nil || len(nodes) != len(cases) {
			t.Fatalf("%s multi-outbound failed: %v", name, err)
		}
	}
}

func TestXrayRejectsWholeConfigsSecurityLossAndPartialImports(t *testing.T) {
	base := `{"protocol":"vless","tag":"test","settings":{"vnext":[{"address":"example.com","port":443,"users":[{"id":"` + testUUID + `","encryption":"none"}]}]},"streamSettings":{"network":"tcp","security":"tls","tlsSettings":{"serverName":"example.com","allowInsecure":false}}}`
	cases := map[string]string{
		"whole DNS":         `{"outbounds":[` + base + `],"dns":{"servers":["1.1.1.1"]}}`,
		"whole routing":     `{"outbounds":[` + base + `],"routing":{"rules":[]}}`,
		"whole inbounds":    `{"outbounds":[` + base + `],"inbounds":[]}`,
		"mixed unsupported": `{"outbounds":[` + base + `,{"protocol":"wireguard","settings":{}}]}`,
		"unknown option":    strings.Replace(base, `"network":"tcp"`, `"network":"tcp","sockopt":{"tcpFastOpen":true}`, 1),
		"insecure":          strings.Replace(base, `"allowInsecure":false`, `"allowInsecure":true`, 1),
		"duplicate TLS":     strings.Replace(base, `"allowInsecure":false`, `"allowInsecure":false,"allowInsecure":true`, 1),
		"ALPN":              strings.Replace(base, `"allowInsecure":false`, `"allowInsecure":false,"alpn":["h2"]`, 1),
		"TLS pin":           strings.Replace(base, `"allowInsecure":false`, `"allowInsecure":false,"pinnedPeerCertSha256":"`+strings.Repeat("a", 64)+`"`, 1),
		"custom root":       strings.Replace(base, `"allowInsecure":false`, `"allowInsecure":false,"disableSystemRoot":true`, 1),
		"mux":               strings.Replace(base, `"tag":"test"`, `"tag":"test","mux":{"enabled":true}`, 1),
		"chain":             strings.Replace(base, `"tag":"test"`, `"tag":"test","proxySettings":{"tag":"another-node"}`, 1),
		"encryption":        strings.Replace(base, `"encryption":"none"`, `"encryption":"new-unsupported-mode"`, 1),
		"multiple users":    strings.Replace(base, `"encryption":"none"}`, `"encryption":"none"},{"id":"`+testUUID+`","encryption":"none"}`, 1),
		"bad number":        strings.Replace(base, `"port":443`, `"port":443.1`, 1),
		"bad type":          strings.Replace(base, `"allowInsecure":false`, `"allowInsecure":"false"`, 1),
		"WS conflict":       strings.Replace(base, `"network":"tcp"`, `"network":"tcp","wsSettings":{"path":"/"}`, 1),
	}
	for name, input := range cases {
		t.Run(name, func(t *testing.T) {
			if nodes, err := Parse(input, "sub"); err == nil || len(nodes) != 0 {
				t.Fatal("unsafe, unsupported or partial Xray input accepted")
			}
		})
	}
}

func TestStructuredBase64DedupAndSizeBounds(t *testing.T) {
	one := `{name: A, type: socks5, server: example.com, port: 1080}`
	input := "proxies: [" + one + "," + one + "]"
	for _, encoded := range []string{input, "\ufeff" + input, base64.StdEncoding.EncodeToString([]byte(input)), base64.RawURLEncoding.EncodeToString([]byte(input))} {
		ns, err := Parse(encoded, "sub")
		if err != nil || len(ns) != 1 || ns[0].SubscriptionID != "sub" {
			t.Fatalf("structured identity/dedup failed: %v", err)
		}
	}
	for name, input := range map[string]string{
		"too many":  "proxies: [" + strings.Repeat(one+",", 5001) + "]",
		"too deep":  strings.Repeat("[", 40) + "0" + strings.Repeat("]", 40),
		"too large": "proxies: [" + strings.Repeat(" ", MaxBytes) + "]",
	} {
		t.Run(name, func(t *testing.T) {
			if ns, err := Parse(input, ""); err == nil || len(ns) != 0 {
				t.Fatal("input bound was not enforced")
			}
		})
	}
}

func TestLinkParametersCannotBeSilentlyDropped(t *testing.T) {
	base := strings.SplitN(vless, "#", 2)[0]
	for i, input := range []string{
		base + "&alpn=h2", base + "&allowInsecure=2", base + "&security=tls", base + "&flow=test&flow=other",
		strings.Replace(vless, "type=grpc", "type=grpc&host=ignored.example.com", 1),
		"trojan://pass@example.com:443?flow=xtls-rprx-vision",
		"hy2://pass@example.com:443?type=ws",
		"ss://" + base64.RawStdEncoding.EncodeToString([]byte("aes-128-gcm:pass")) + "@example.com:8388?uot=1",
		"vmess://" + base64.RawStdEncoding.EncodeToString([]byte(`{"ps":"test","add":"example.com","port":443,"id":"`+testUUID+`","net":"tcp","tls":"tls","allowInsecure":true}`)),
		"vmess://" + base64.RawStdEncoding.EncodeToString([]byte(`{"ps":"test","add":"example.com","port":443,"id":"`+testUUID+`","net":"tcp","tls":"tls","alpn":"h2"}`)),
		"vmess://" + base64.RawStdEncoding.EncodeToString([]byte(`{"ps":"test","add":"example.com","port":443,"id":"`+testUUID+`","net":"tcp","tls":"tls","ech":"hidden"}`)),
	} {
		if ns, err := Parse(input, ""); err == nil || len(ns) != 0 {
			t.Fatalf("unsupported or ambiguous link parameter %d accepted", i)
		}
	}
	if ns, err := Parse("hy2://pass@example.com:443?sni=example.com", ""); err != nil || len(ns) != 1 || ns[0].Protocol != "hysteria2" {
		t.Fatal("standard hy2 alias not accepted")
	}
}

func TestLegacyExportDisabledDefaultsDoNotChangeNode(t *testing.T) {
	base := strings.SplitN(vless, "#", 2)[0]
	want, err := Parse(base, "sub")
	if err != nil || len(want) != 1 {
		t.Fatal("test fixture rejected")
	}
	for _, suffix := range []string{"&pcs=", "&quicSecurity=", "&quicSecurity=none", "&pcs=&quicSecurity=none"} {
		got, err := Parse(base+suffix, "sub")
		if err != nil || len(got) != 1 || got[0] != want[0] {
			t.Fatalf("disabled legacy fields changed node: %v", err)
		}
	}
	for _, suffix := range []string{"&pcs=active-pin", "&quicSecurity=aes-128-gcm", "&pcs=&pcs=", "&quicSecurity=none&quicSecurity=none"} {
		if got, err := Parse(base+suffix, "sub"); err == nil || len(got) != 0 {
			t.Fatal("active or duplicate legacy setting was silently dropped")
		}
	}
	for _, suffix := range []string{"&pcs=%zz", "&allowInsecure=%zz", "&security=tls;allowInsecure=true"} {
		if got, err := Parse(base+suffix, "sub"); err == nil || len(got) != 0 {
			t.Fatal("malformed query silently discarded a parameter")
		}
	}
}

func TestMalformedStructuredErrorsDoNotLeakSecrets(t *testing.T) {
	const secret = "DO-NOT-LOG-CREDENTIAL-7b18"
	for _, input := range []string{
		`proxies: [{name: bad, password: "` + secret + `, type: trojan}]`,
		`{"outbounds":[{"protocol":"trojan","settings":{"servers":[{"address":"example.com","port":443,"password":"` + secret + `"}]},"streamSettings":{"security":"tls","tlsSettings":{"allowInsecure":true}}}]}`,
	} {
		_, err := Parse(input, "")
		if err == nil || strings.Contains(err.Error(), secret) {
			t.Fatal("malformed/security error leaked source credentials")
		}
	}
}

func TestActualXrayAcceptsImportedClashNodes(t *testing.T) {
	xray := os.Getenv("RAIN_XRAY_TEST")
	if xray == "" {
		t.Skip("set RAIN_XRAY_TEST to validate actual Xray configs")
	}
	input := `proxies:
 - {name: VLESS, type: vless, server: example.com, port: 443, uuid: ` + testUUID + `, network: ws, ws-opts: {path: /socket, headers: {Host: example.com}}, tls: true, servername: example.com}
 - {name: VMess, type: vmess, server: example.com, port: 443, uuid: ` + testUUID + `, network: grpc, grpc-opts: {grpc-service-name: tunnel}, tls: true, servername: example.com}
 - {name: Trojan, type: trojan, server: example.com, port: 443, password: test-password, sni: example.com}
 - {name: SS, type: ss, server: example.com, port: 8388, password: test-password, cipher: aes-128-gcm}
 - {name: H2, type: hysteria2, server: example.com, port: 443, password: test-password, sni: example.com}
 - {name: SOCKS, type: socks5, server: example.com, port: 1080, username: test-user, password: test-password}
 - {name: HTTPS, type: http, server: example.com, port: 443, username: test-user, password: test-password, tls: true, sni: example.com}
`
	nodes, err := Parse(input, "test-sub")
	if err != nil {
		t.Fatal(err)
	}
	for i, n := range nodes {
		cfg, err := kernel.Config(n, model.Default().Settings)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), fmt.Sprintf("config-%d.json", i))
		if err = os.WriteFile(path, cfg, 0600); err != nil {
			t.Fatal(err)
		}
		if output, err := exec.Command(xray, "run", "-test", "-c", path).CombinedOutput(); err != nil {
			t.Fatalf("%s config rejected: %v: %s", n.Protocol, err, output)
		}
	}
}

func FuzzStructuredImportDoesNotPanic(f *testing.F) {
	for _, s := range []string{"proxies: []", "proxies: [{type: socks5, server: localhost, port: 1080}]", `{"outbounds":[]}`, `[{"protocol":"http","settings":{"servers":[{"address":"example.com","port":8080}]}}]`, "proxies: [{skip-cert-verify: {bad: false}}]"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, input string) {
		if len(input) > 8192 {
			t.Skip()
		}
		nodes, err := Parse(input, "fuzz")
		if err != nil && len(nodes) != 0 {
			t.Fatal("failed import returned partial nodes")
		}
	})
}
