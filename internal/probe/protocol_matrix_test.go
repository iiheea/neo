package probe

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"rain/internal/model"
	"rain/internal/platform"
)

// This test uses a real Xray server and client with real encrypted protocol
// handshakes. Targets and credentials are temporary and stay on loopback.
// It does not change Windows trust, proxies, routing, TUN or the user's state.
func TestActualXrayProtocolAndTransportRequests(t *testing.T) {
	exe := os.Getenv("RAIN_XRAY_TEST")
	if exe == "" {
		t.Skip("requires RAIN_XRAY_TEST")
	}
	var targetHits atomic.Int64
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { targetHits.Add(1); w.WriteHeader(204) }))
	defer target.Close()
	const uuid = "00000000-0000-4000-8000-000000000042"
	for _, protocol := range []string{"vless", "vmess", "trojan", "shadowsocks", "socks", "http", "hysteria2"} {
		transports := []string{"tcp"}
		if protocol == "vless" || protocol == "vmess" || protocol == "trojan" {
			transports = append(transports, "ws", "grpc")
		}
		if protocol == "hysteria2" {
			transports = []string{"hysteria"}
		}
		for _, transport := range transports {
			t.Run(protocol+"/"+transport, func(t *testing.T) {
				dir := t.TempDir()
				port := localProtocolPort(t, transport == "hysteria")
				n := model.Node{Name: "controlled", Protocol: protocol, Server: "127.0.0.1", Port: port, Network: transport, Security: "none"}
				type obj = map[string]any
				stream := obj{"network": transport, "security": "none"}
				settings := obj{}
				switch protocol {
				case "vless":
					n.UUID = uuid
					settings = obj{"clients": []any{obj{"id": uuid}}, "decryption": "none"}
				case "vmess":
					n.UUID = uuid
					settings = obj{"clients": []any{obj{"id": uuid}}}
				case "trojan":
					n.Password = "temporary-local-password"
					settings = obj{"clients": []any{obj{"password": n.Password}}}
				case "shadowsocks":
					n.Cipher, n.Password = "chacha20-ietf-poly1305", "temporary-local-password"
					settings = obj{"method": n.Cipher, "password": n.Password, "network": "tcp,udp"}
				case "socks":
					n.UUID, n.Password = "local-user", "local-pass"
					settings = obj{"auth": "password", "accounts": []any{obj{"user": n.UUID, "pass": n.Password}}}
				case "http":
					n.UUID, n.Password = "local-user", "local-pass"
					settings = obj{"accounts": []any{obj{"user": n.UUID, "pass": n.Password}}}
				case "hysteria2":
					n.Auth, n.Security, n.SNI = "temporary-local-password", "tls", "rain-local.invalid"
					cert, key, pin := localProtocolCertificate(t, dir)
					n.CertPin = pin
					settings = obj{"version": 2}
					stream = obj{"network": "hysteria", "security": "tls", "tlsSettings": obj{"alpn": []string{"h3"}, "certificates": []any{obj{"certificateFile": cert, "keyFile": key}}}, "hysteriaSettings": obj{"version": 2, "auth": n.Auth}}
				}
				switch transport {
				case "ws":
					n.Path, n.Host = "/rain-test", "rain-local.invalid"
					stream["wsSettings"] = obj{"path": n.Path}
				case "grpc":
					n.ServiceName = "rain-test"
					stream["grpcSettings"] = obj{"serviceName": n.ServiceName}
				}
				if err := n.Normalize(); err != nil {
					t.Fatal(err)
				}
				serverProtocol := protocol
				if protocol == "hysteria2" {
					serverProtocol = "hysteria"
				}
				// The bundled core blocks server-side private targets by default.
				// Allow only this exact temporary loopback test port.
				_, targetPort, _ := net.SplitHostPort(target.Listener.Addr().String())
				config := obj{"log": obj{"loglevel": "warning", "access": "none"}, "inbounds": []any{obj{"listen": "127.0.0.1", "port": port, "protocol": serverProtocol, "settings": settings, "streamSettings": stream}}, "outbounds": []any{obj{"protocol": "freedom", "settings": obj{"finalRules": []any{obj{"action": "allow", "ip": []string{"127.0.0.1/32"}, "port": targetPort}}}}}}
				b, _ := json.Marshal(config)
				path := filepath.Join(dir, "server.json")
				if err := os.WriteFile(path, b, 0600); err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				cmd := exec.CommandContext(ctx, exe, "run", "-config", path)
				platform.HideCommand(cmd)
				var output bytes.Buffer
				cmd.Stdout, cmd.Stderr = &output, &output
				if err := cmd.Start(); err != nil {
					t.Fatal(err)
				}
				job, err := platform.OwnProcess(cmd.Process.Pid)
				if err != nil {
					cancel()
					_ = cmd.Wait()
					t.Fatal(err)
				}
				defer job()
				wait := make(chan error, 1)
				go func() { wait <- cmd.Wait() }()
				stopped := false
				defer func() {
					if !stopped {
						cancel()
						<-wait
					}
				}()
				if transport == "hysteria" {
					select {
					case <-wait:
						stopped = true
						t.Fatalf("server exited: %s", output.String())
					case <-time.After(200 * time.Millisecond):
					}
				} else {
					deadline := time.Now().Add(4 * time.Second)
					for {
						conn, err := net.DialTimeout("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 30*time.Millisecond)
						if err == nil {
							conn.Close()
							break
						}
						select {
						case <-wait:
							stopped = true
							t.Fatalf("server exited: %s", output.String())
						default:
						}
						if time.Now().After(deadline) {
							t.Fatal("local server did not listen")
						}
						time.Sleep(10 * time.Millisecond)
					}
				}
				s := model.Default().Settings
				s.KernelPath = exe
				work := filepath.Join(dir, "probes")
				for range 2 {
					delay, err := realNode(ctx, n, s, work, []string{target.URL})
					if err != nil || delay <= 0 {
						cancel()
						<-wait
						stopped = true
						t.Fatalf("real protocol request failed: %v (server: %s)", err, output.String())
					}
				}
				if transport == "tcp" || transport == "hysteria" {
					bad := n
					switch protocol {
					case "vless", "vmess":
						bad.UUID = "00000000-0000-4000-8000-000000000099"
					case "trojan", "shadowsocks", "socks", "http":
						bad.Password = "invalid-temporary-password"
					case "hysteria2":
						bad.CertPin = strings.Repeat("0", 64)
					}
					before := targetHits.Load()
					negative, stopNegative := context.WithTimeout(ctx, 2*time.Second)
					_, rejectErr := realNode(negative, bad, s, work, []string{target.URL})
					stopNegative()
					if rejectErr == nil || targetHits.Load() != before {
						t.Fatal("invalid credentials or certificate pin reached the target")
					}
				}
				entries, err := os.ReadDir(work)
				if err != nil || len(entries) != 0 {
					t.Fatal("probe session survived stop")
				}
				cancel()
				<-wait
				stopped = true
				t.Logf("real requests and cleanup passed: %s/%s", protocol, transport)
			})
		}
	}
}

func localProtocolPort(t *testing.T, udp bool) int {
	t.Helper()
	if udp {
		c, err := net.ListenPacket("udp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		return c.LocalAddr().(*net.UDPAddr).Port
	}
	c, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	return c.Addr().(*net.TCPAddr).Port
}

func localProtocolCertificate(t *testing.T, dir string) (string, string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cert := &x509.Certificate{SerialNumber: big.NewInt(42), Subject: pkix.Name{CommonName: "rain-local.invalid"}, DNSNames: []string{"rain-local.invalid"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	private, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certPath, keyPath := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: private}), 0600); err != nil {
		t.Fatal(err)
	}
	pin := sha256.Sum256(der)
	return certPath, keyPath, hex.EncodeToString(pin[:])
}
