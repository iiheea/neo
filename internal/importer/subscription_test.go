package importer

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFetchedSubscriptionRequestsCompatibleNodeCatalog(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.UserAgent(), "v2rayN/7.24.8") || r.Method != http.MethodGet {
			t.Error("subscription-format negotiation differs from original client")
			w.WriteHeader(http.StatusNotAcceptable)
			return
		}
		w.Write([]byte(fullClashSubscription))
	}))
	defer srv.Close()
	fetched, err := FetchSubscription(context.Background(), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if nodes, err := ParseSubscription(fetched.Body, "sub"); err != nil || len(nodes) != 1 {
		t.Fatal("negotiated node catalog was not imported", err)
	}
}

const fullClashSubscription = `mixed-port: 7890
allow-lan: true
dns: {enable: true, nameserver: [1.1.1.1]}
proxy-groups: [{name: Auto, type: select, proxies: [Tokyo]}]
rules: [MATCH,Auto]
proxies:
 - {name: Tokyo, type: vless, server: example.com, port: 443, uuid: ` + testUUID + `, tls: true, servername: example.com}
`

func TestFetchedSubscriptionExtractsNodesFromFullClashConfig(t *testing.T) {
	for _, body := range []string{fullClashSubscription, base64.StdEncoding.EncodeToString([]byte(fullClashSubscription))} {
		nodes, err := ParseSubscription(body, "sub")
		if err != nil || len(nodes) != 1 {
			t.Fatalf("full subscription node extraction: nodes=%d err=%v", len(nodes), err)
		}
		if n := nodes[0]; n.Name != "Tokyo" || n.SubscriptionID != "sub" || n.SNI != "example.com" || n.Security != "tls" {
			t.Fatal("connection fields changed")
		}
	}
	if _, err := Parse(fullClashSubscription, ""); err == nil {
		t.Fatal("manual whole-config import must remain explicit and strict")
	}
}

func TestFetchedSubscriptionKeepsNodeValidationAtomic(t *testing.T) {
	for _, body := range []string{strings.Replace(fullClashSubscription, "tls: true", "tls: true, skip-cert-verify: true", 1), strings.Replace(fullClashSubscription, "tls: true", "tls: true, dialer-proxy: another-node", 1), fullClashSubscription + "---\nproxies: []\n", "proxies: []\n", "rules: [MATCH,Auto]\n"} {
		if nodes, err := ParseSubscription(body, "sub"); err == nil || len(nodes) != 0 {
			t.Fatal("invalid or dependent subscription silently replaced nodes")
		}
	}
}

func TestFetchedSubscriptionExtractsXrayNodesWithoutLocalConfig(t *testing.T) {
	const proxy = `{"tag":"Tokyo","protocol":"vless","settings":{"vnext":[{"address":"example.com","port":443,"users":[{"id":"` + testUUID + `","encryption":"none"}]}]},"streamSettings":{"network":"tcp","security":"tls","tlsSettings":{"serverName":"example.com"}}}`
	full := `{"dns":{"servers":["1.1.1.1"]},"inbounds":[{"port":9999}],"routing":{"rules":[]},"outbounds":[` + proxy + `,{"tag":"direct","protocol":"freedom"},{"tag":"block","protocol":"blackhole"},{"tag":"dns","protocol":"dns"}]}`
	nodes, err := ParseSubscription(full, "sub")
	if err != nil || len(nodes) != 1 {
		t.Fatalf("Xray node extraction: nodes=%d err=%v", len(nodes), err)
	}
	if n := nodes[0]; n.Protocol != "vless" || n.SNI != "example.com" || n.SubscriptionID != "sub" || n.Security != "tls" {
		t.Fatal("Xray connection parameters changed")
	}
	if _, err := Parse(full, ""); err == nil {
		t.Fatal("manual whole-config import unexpectedly accepted")
	}
	for _, invalid := range []string{
		`{"outbounds":[{"protocol":"freedom"}]}`,
		strings.Replace(full, `"serverName":"example.com"`, `"serverName":"example.com","allowInsecure":true`, 1),
		strings.Replace(full, `"tag":"Tokyo"`, `"tag":"Tokyo","proxySettings":{"tag":"direct"}`, 1),
		strings.Replace(full, `"outbounds":`, `"proxies":[],"outbounds":`, 1),
	} {
		if got, err := ParseSubscription(invalid, "sub"); err == nil || len(got) != 0 {
			t.Fatal("empty, ambiguous, unsafe or dependent Xray config accepted")
		}
	}
}
