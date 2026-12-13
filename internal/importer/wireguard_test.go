package importer

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"rain/internal/kernel"
	"rain/internal/model"
)

func TestWireGuardFormatsRoundTripWithoutLostParameters(t *testing.T) {
	private, _ := ecdh.X25519().GenerateKey(rand.Reader)
	peer, _ := ecdh.X25519().GenerateKey(rand.Reader)
	priv, pub := base64.StdEncoding.EncodeToString(private.Bytes()), base64.StdEncoding.EncodeToString(peer.PublicKey().Bytes())
	q := url.Values{"publickey": {pub}, "address": {"172.16.0.2/32,2606:4700::2/128"}, "allowedips": {"0.0.0.0/0,::/0"}, "mtu": {"1280"}, "keepalive": {"25"}, "dns": {"1.1.1.1"}, "reserved": {"AQID"}}
	link := (&url.URL{Scheme: "wireguard", User: url.User(priv), Host: "[2001:db8::1]:2408", RawQuery: q.Encode(), Fragment: "WG"}).String()
	conf := "[Interface]\nPrivateKey = " + priv + "\nAddress = 172.16.0.2/32,2606:4700::2/128\nDNS = 1.1.1.1\nMTU = 1280\n[Peer]\nPublicKey = " + pub + "\nEndpoint = [2001:db8::1]:2408\nAllowedIPs = 0.0.0.0/0,::/0\nPersistentKeepalive = 25\nReserved = 1,2,3\n"
	clash := "proxies:\n - {name: WG, type: wireguard, server: '2001:db8::1', port: 2408, ip: 172.16.0.2, ipv6: '2606:4700::2', private-key: '" + priv + "', public-key: '" + pub + "', reserved: [1,2,3], mtu: 1280, keepalive: 25, dns: [1.1.1.1], allowed-ips: ['0.0.0.0/0','::/0'], udp: true}"
	var reference model.Node
	for name, input := range map[string]string{"link": link, "conf": conf, "clash": clash} {
		nodes, err := Parse(input, "")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(nodes) != 1 {
			t.Fatal("node count")
		}
		n := nodes[0]
		if n.WGPrivateKey != priv || n.WGPublicKey != pub || n.WGReserved != "AQID" || n.WGAddress != "172.16.0.2/32,2606:4700::2/128" || n.WGAllowedIPs != "0.0.0.0/0,::/0" || n.WGKeepalive != 25 || n.WGMTU != 1280 || n.WGDNS != "1.1.1.1" {
			t.Fatal(name, "lost fields")
		}
		if reference.ID != "" && reference.ID != n.ID {
			t.Fatal(name, "inconsistent node identity")
		}
		reference = n
	}
	// Repeated imports must preserve address order as well as stable identity;
	// an unordered map of ip/ipv6 fields used to randomly reverse both.
	for range 32 {
		nodes, err := Parse(clash, "")
		if err != nil || len(nodes) != 1 || nodes[0].WGAddress != reference.WGAddress || nodes[0].ID != reference.ID {
			t.Fatal("repeated dual-stack Clash import changed addresses or identity")
		}
	}
	cfg, err := kernel.Config(reference, model.Default().Settings)
	if err != nil {
		t.Fatal(err)
	}
	var root map[string]any
	if err = json.Unmarshal(cfg, &root); err != nil {
		t.Fatal(err)
	}
	outbounds := root["outbounds"].([]any)
	serialized, _ := json.Marshal(map[string]any{"outbounds": outbounds})
	nodes, err := Parse(string(serialized), "")
	if err != nil || len(nodes) != 1 || nodes[0].ID != reference.ID {
		t.Fatalf("Xray roundtrip: %v", err)
	}
	for _, input := range []string{conf + "Unknown = x", strings.Replace(conf, "MTU = 1280", "MTU = 1280\nMTU = 1400", 1), strings.Replace(conf, pub, "broken", 1), strings.Replace(conf, "Reserved = 1,2,3", "Reserved = 1,2,999", 1), strings.Replace(link, "#WG", "&unknown=true#WG", 1)} {
		if nodes, err := Parse(input, ""); err == nil || len(nodes) > 0 {
			t.Fatal("unsupported/bad WG config partly accepted")
		}
	}
	old := reference.ID
	reference.WGKeepalive++
	if reference.Normalize() != nil || reference.ID == old {
		t.Fatal("WG critical change did not change identity")
	}
}
