package importer

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const vless = "vless://00000000-0000-4000-8000-000000000001@[2001:db8::1]:443?security=reality&sni=example.com&pbk=test-key&sid=abcd&type=grpc&serviceName=hello#节点一"

func TestBase64SubscriptionIdentityAndIPv6(t *testing.T) {
	nodes, err := Parse(base64.RawStdEncoding.EncodeToString([]byte(vless+"\n"+vless)), "sub-a")
	if err != nil {
		t.Fatal(err)
	}
	if len(nodes) != 1 || nodes[0].Address() != "[2001:db8::1]:443" || nodes[0].ServiceName != "hello" {
		t.Fatalf("bad import: %+v", nodes)
	}
	id := nodes[0].ID
	nodes[0].Name = "新名字"
	nodes[0].Normalize()
	if nodes[0].ID != id {
		t.Fatal("renaming changed connection identity")
	}
	other, err := Parse(vless, "sub-b")
	if err != nil {
		t.Fatal(err)
	}
	if other[0].ID == id {
		t.Fatal("different subscriptions collided")
	}
}

func TestUnsafeOrPartialImportIsRejected(t *testing.T) {
	for _, input := range []string{vless + "\nunknown://node", strings.Replace(vless, "security=reality", "security=reality&allowInsecure=1", 1), strings.Replace(vless, ":443?", ":99999?", 1), strings.Replace(vless, "type=grpc", "type=xhttp", 1), "<html>not a subscription</html>", strings.Repeat("a", MaxBytes+1)} {
		if ns, err := Parse(input, ""); err == nil || len(ns) != 0 {
			t.Fatalf("accepted unsafe/partial import %q", input[:min(90, len(input))])
		}
	}
}

func TestVMessAndShadowsocks(t *testing.T) {
	vmess := "vmess://" + base64.StdEncoding.EncodeToString([]byte(`{"ps":"vmess","add":"example.com","port":443,"id":"00000000-0000-4000-8000-000000000001","aid":"0","net":"ws","type":"none","host":"host.example","path":"/socket","tls":"tls"}`))
	ss := "ss://" + base64.RawURLEncoding.EncodeToString([]byte("aes-128-gcm:password")) + "@example.com:8388#SS"
	ns, err := Parse(vmess+"\n"+ss, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(ns) != 2 || ns[0].Host != "host.example" || ns[0].Path != "/socket" || ns[1].Password != "password" || ns[1].Cipher != "aes-128-gcm" {
		t.Fatalf("wrong parsed values: %+v", ns)
	}
}

func TestHysteria2ImportsAuthPinSNIAndPortHopping(t *testing.T) {
	pin := strings.Repeat("a", 64)
	input := "hysteria2://test%3Asecret@[2001:db8::1]:443?sni=example.com&alpn=h3&insecure=0&pinSHA256=" + pin + "&mport=20000-20100#H2"
	nodes, err := Parse(input, "sub-h2")
	if err != nil {
		t.Fatal("valid Hysteria2 link rejected")
	}
	if len(nodes) != 1 {
		t.Fatalf("expected one node, got %d", len(nodes))
	}
	n := nodes[0]
	if n.Protocol != "hysteria2" || n.Server != "2001:db8::1" || n.Address() != "[2001:db8::1]:443" || n.Auth != "test:secret" {
		t.Fatal("Hysteria2 identity or authentication was not preserved")
	}
	if n.Network != "hysteria" || n.Security != "tls" || n.SNI != "example.com" || n.CertPin != pin || n.PortRange != "20000-20100" {
		t.Fatal("Hysteria2 transport, TLS or port hopping fields were not preserved")
	}
	if n.SubscriptionID != "sub-h2" || n.ID == "" {
		t.Fatal("Hysteria2 subscription identity was not preserved")
	}
}

func TestHysteria2DefaultsPortButRejectsUnsafeOrUnsupportedFields(t *testing.T) {
	base := "hysteria2://test-secret@example.com?sni=example.com&insecure=0&mport=20000-20100"
	nodes, err := Parse(base, "")
	if err != nil || len(nodes) != 1 || nodes[0].Port != 443 {
		t.Fatal("default Hysteria2 port was not applied")
	}
	for name, input := range map[string]string{
		"certificate bypass": strings.Replace(base, "insecure=0", "insecure=1", 1),
		"missing auth":       "hysteria2://@example.com?sni=example.com",
		"invalid pin":        base + "&pinSHA256=not-a-pin",
		"invalid mport":      strings.Replace(base, "20000-20100", "20100-20000", 1),
		"unsupported obfs":   base + "&obfs=salamander&obfs-password=hidden",
		"unsupported ALPN":   base + "&alpn=h2",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse(input, ""); err == nil {
				t.Fatal("unsafe or unsupported Hysteria2 link accepted")
			} else if strings.Contains(err.Error(), "test-secret") || strings.Contains(err.Error(), "hidden") {
				t.Fatal("Hysteria2 error leaked credentials")
			}
		})
	}
}

func TestCertificateBypassFlagsCannotBeImported(t *testing.T) {
	for _, flag := range []string{"allowInsecure=true", "allowInsecure=1", "insecure=YES", "skip-cert-verify=true"} {
		input := strings.Replace(vless, "security=reality", "security=tls&"+flag, 1)
		if _, err := Parse(input, ""); err == nil {
			t.Fatalf("accepted %s", flag)
		}
	}
}

func TestFetchBoundedVerifiedAndCancelled(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			w.Write([]byte(vless))
		case "/large":
			w.Write([]byte(strings.Repeat("x", MaxBytes+1)))
		case "/wait":
			<-r.Context().Done()
		default:
			http.Error(w, "missing", 404)
		}
	}))
	defer srv.Close()
	if b, err := Fetch(context.Background(), srv.URL+"/ok"); err != nil || b != vless {
		t.Fatalf("fetch %v", err)
	}
	if _, err := Fetch(context.Background(), srv.URL+"/large"); err == nil {
		t.Fatal("unbounded subscription accepted")
	}
	if _, err := Fetch(context.Background(), srv.URL+"/bad?token=secret-do-not-log"); err == nil || strings.Contains(err.Error(), "secret-do-not-log") {
		t.Fatalf("error leaked token: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := Fetch(ctx, srv.URL+"/wait"); err == nil || time.Since(start) > time.Second {
		t.Fatal("cancellation did not stop request")
	}
	tls := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(vless)) }))
	defer tls.Close()
	if _, err := Fetch(context.Background(), tls.URL); err == nil {
		t.Fatal("untrusted server certificate accepted")
	}
}
