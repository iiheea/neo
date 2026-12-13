package client

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"testing"
	"time"

	"rain/internal/model"
	"rain/internal/store"
)

func TestWARPRegistrationPersistsOnlyARealSuccessfulResult(t *testing.T) {
	dir := t.TempDir()
	c := New(dir, false)
	defer c.Close()
	k, _ := ecdh.X25519().GenerateKey(rand.Reader)
	p, _ := ecdh.X25519().GenerateKey(rand.Reader)
	n := model.Node{Name: "fixture", Protocol: "wireguard", Server: "example.com", Port: 2408, WGPrivateKey: base64.StdEncoding.EncodeToString(k.Bytes()), WGPublicKey: base64.StdEncoding.EncodeToString(p.PublicKey().Bytes()), WGAddress: "172.16.0.2/32", WGReserved: "AQID"}
	if err := n.Normalize(); err != nil {
		t.Fatal(err)
	}
	c.warpRegister = func(context.Context, int) (model.Node, error) { return n, nil }
	c.modal = "warp"
	c.RegisterWARP()
	deadline := time.Now().Add(2 * time.Second)
	for c.busy && time.Now().Before(deadline) {
		c.Poll()
		time.Sleep(time.Millisecond)
	}
	if c.busy || len(c.state.Nodes) != 1 || c.modal != "" {
		t.Fatal("successful registration did not finish")
	}
	loaded, err := store.Load(dir)
	if err != nil || len(loaded.Nodes) != 1 || loaded.Nodes[0].WGPrivateKey != n.WGPrivateKey {
		t.Fatal("registered credentials not saved", err)
	}
}

func TestWARPRegistrationCancelCannotCommitStaleAccount(t *testing.T) {
	c := New(t.TempDir(), false)
	defer c.Close()
	started, done := make(chan struct{}), make(chan struct{})
	c.warpRegister = func(ctx context.Context, _ int) (model.Node, error) {
		close(started)
		<-ctx.Done()
		close(done)
		return model.Node{}, ctx.Err()
	}
	c.modal = "warp"
	c.RegisterWARP()
	<-started
	c.CloseModal()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("registration cancellation stalled")
	}
	c.networkJobs.Wait()
	c.Poll()
	if c.busy || len(c.state.Nodes) != 0 || c.modal != "" {
		t.Fatal("cancelled registration changed state")
	}
}
