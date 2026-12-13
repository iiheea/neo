package probe

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"rain/internal/model"
	"rain/internal/platform"
)

func TestActualXrayWireGuardRequests(t *testing.T) {
	exe := os.Getenv("RAIN_XRAY_TEST")
	if exe == "" {
		t.Skip("requires actual Xray")
	}
	clientKey, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serverKey, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	encode := base64.StdEncoding.EncodeToString
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	defer target.Close()
	port := localProtocolPort(t, true)
	dir := t.TempDir()
	type obj = map[string]any
	server := obj{"log": obj{"loglevel": "warning", "access": "none"}, "inbounds": []any{obj{"listen": "127.0.0.1", "port": port, "protocol": "wireguard", "settings": obj{"secretKey": encode(serverKey.Bytes()), "address": []string{"10.88.0.1/32"}, "mtu": 1280, "noKernelTun": true, "peers": []any{obj{"publicKey": encode(clientKey.PublicKey().Bytes()), "allowedIPs": []string{"10.88.0.2/32"}}}}}}, "outbounds": []any{obj{"protocol": "freedom", "settings": obj{"redirect": target.Listener.Addr().String(), "finalRules": []any{obj{"action": "allow", "ip": []string{"127.0.0.1/32"}, "port": target.Listener.Addr().(*net.TCPAddr).Port}}}}}}
	b, _ := json.Marshal(server)
	config := filepath.Join(dir, "server.json")
	if err = os.WriteFile(config, b, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "run", "-c", config)
	platform.HideCommand(cmd)
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	release, err := platform.OwnProcess(cmd.Process.Pid)
	if err != nil {
		cancel()
		_ = cmd.Wait()
		t.Fatal(err)
	}
	defer release()
	wait := make(chan error, 1)
	go func() { wait <- cmd.Wait() }()
	stopped := false
	defer func() {
		if !stopped {
			cancel()
			<-wait
		}
	}()
	select {
	case <-wait:
		stopped = true
		t.Fatalf("WG server exited: %s", output.String())
	case <-time.After(200 * time.Millisecond):
	}
	n := model.Node{Name: "local WG", Protocol: "wireguard", Server: "127.0.0.1", Port: port, WGPrivateKey: encode(clientKey.Bytes()), WGPublicKey: encode(serverKey.PublicKey().Bytes()), WGAddress: "10.88.0.2/32", WGMTU: 1280, WGKeepalive: 25}
	if err = n.Normalize(); err != nil {
		t.Fatal(err)
	}
	s := model.Default().Settings
	s.KernelPath = exe
	for range 2 {
		// A userspace TCP/IP stack consumes 127/8 itself. Use a documentation
		// destination over WG; the controlled server redirects it to our local
		// HTTP listener, so no packet reaches the external network.
		delay, e := realNode(ctx, n, s, filepath.Join(dir, "probes"), []string{"http://198.18.0.1:80"})
		if e != nil || delay <= 0 {
			t.Fatalf("WG request: %v (server %s)", e, output.String())
		}
	}
	files, e := os.ReadDir(filepath.Join(dir, "probes"))
	if e != nil || len(files) != 0 {
		t.Fatal("WG probe session survived stop")
	}
	cancel()
	<-wait
	stopped = true
	t.Log("actual WireGuard handshake and two requests passed; both userspace cores stopped")
}
