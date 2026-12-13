package warp

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"rain/internal/kernel"
	"rain/internal/maintenance"
	"rain/internal/model"
)

func responseFixture(t *testing.T) []byte {
	t.Helper()
	k, e := ecdh.X25519().GenerateKey(rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	b, _ := json.Marshal(map[string]any{"config": map[string]any{"client_id": "AQID", "interface": map[string]any{"addresses": map[string]string{"v4": "172.16.0.2", "v6": "2606:4700:110:1234::2"}}, "peers": []any{map[string]any{"public_key": base64.StdEncoding.EncodeToString(k.PublicKey().Bytes()), "endpoint": map[string]string{"host": "engage.cloudflareclient.com:2408"}}}}})
	return b
}

func TestWarpRegistrationPreservesParametersAndOnlyPostsPublicKey(t *testing.T) {
	response := responseFixture(t)
	var posted map[string]string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" {
			t.Error("invalid registration method")
		}
		if e := json.NewDecoder(r.Body).Decode(&posted); e != nil {
			t.Error(e)
		}
		_, _ = w.Write(response)
	}))
	defer s.Close()
	r := &Registrar{Client: s.Client(), Endpoint: s.URL}
	defer r.Close()
	n, err := r.Register(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if n.Protocol != "wireguard" || n.WGReserved != "AQID" || n.WGKeepalive != 25 || n.WGMTU != 1280 || n.WGAddress != "172.16.0.2/32,2606:4700:110:1234::2/128" || n.Server != "engage.cloudflareclient.com" || n.Port != 2408 {
		t.Fatal("returned fields missing")
	}
	private, _ := base64.StdEncoding.DecodeString(n.WGPrivateKey)
	key, err := ecdh.X25519().NewPrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	if posted["key"] != base64.StdEncoding.EncodeToString(key.PublicKey().Bytes()) || posted["key"] == n.WGPrivateKey || len(posted) != 8 {
		t.Fatal("request public key/shape incorrect")
	}
	state := model.State{Nodes: []model.Node{n}}
	found := false
	for _, secret := range state.SensitiveValues() {
		found = found || secret == n.WGPrivateKey
	}
	if !found {
		t.Fatal("private key absent from redaction")
	}
	cfg, err := kernel.Config(n, model.Default().Settings)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(cfg, []byte("streamSettings")) || !bytes.Contains(cfg, []byte(`"noKernelTun": true`)) {
		t.Fatal("WireGuard must use userspace implementation")
	}
}

func TestWarpMalformedResponsesAndCancellation(t *testing.T) {
	for _, b := range [][]byte{[]byte(`{}`), []byte(`{"config":{"peers":[]}}`), bytes.Replace(responseFixture(t), []byte("AQID"), []byte("broken"), 1), bytes.Replace(responseFixture(t), []byte("172.16.0.2"), []byte("bad"), 1)} {
		if _, err := registrationNode(b, "invalid"); err == nil {
			t.Fatal("malformed response accepted")
		}
	}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { select {case <-r.Context().Done():case <-time.After(time.Second):} }))
	defer s.Close()
	r := &Registrar{Client: s.Client(), Endpoint: s.URL}
	defer r.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := r.Register(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("registration not cancelled", err)
	}
}

func TestActualXrayWireGuardConfig(t *testing.T) {
	exe := os.Getenv("RAIN_XRAY_TEST")
	if exe == "" {
		t.Skip("requires actual Xray")
	}
	k, _ := ecdh.X25519().GenerateKey(rand.Reader)
	n, err := registrationNode(responseFixture(t), base64.StdEncoding.EncodeToString(k.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := kernel.Config(n, model.Default().Settings)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	b, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	copy := filepath.Join(dir, "xray.exe")
	if err = os.WriteFile(copy, b, 0700); err != nil {
		t.Fatal(err)
	}
	if err = maintenance.CheckConfig(context.Background(), "xray", copy, cfg); err != nil {
		t.Fatal(err)
	}
}
