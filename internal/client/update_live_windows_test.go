//go:build windows

package client

import (
	"context"
	"crypto/sha256"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"rain/internal/kernel"
	"rain/internal/maintenance"
	"rain/internal/model"
	"rain/internal/probe"
	"rain/internal/store"
)

// Use the same explicit current-session HTTP route as the update UI. The
// formal account is read-only; no system proxy, TUN, or formal install changes.
func TestLiveOfficialUpdatesThroughCurrentProxy(t *testing.T) {
	if os.Getenv("RAIN_LIVE_PROXY_UPDATE_TEST") != "1" {
		t.Skip("requires authorized real-node official update downloads")
	}
	formal, exe := os.Getenv("RAIN_DATA_DIR"), os.Getenv("RAIN_XRAY_TEST")
	if formal == "" || exe == "" {
		t.Fatal("formal read-only account and actual kernel are required")
	}
	before, err := os.ReadFile(filepath.Join(formal, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		after, err := os.ReadFile(filepath.Join(formal, "state.json"))
		if err != nil || sha256.Sum256(before) != sha256.Sum256(after) {
			t.Error("formal account changed")
		}
	}()
	source, err := store.Load(formal)
	if err != nil {
		t.Fatal(err)
	}
	state := model.Default()
	state.Nodes, state.Subscriptions, state.SelectedID = source.Nodes, source.Subscriptions, source.SelectedID
	state.Settings.KernelPath = exe
	a, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	b, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		a.Close()
		t.Fatal(err)
	}
	state.Settings.SOCKSPort, state.Settings.HTTPPort = a.Addr().(*net.TCPAddr).Port, b.Addr().(*net.TCPAddr).Port
	a.Close()
	b.Close()
	state.Settings.SystemProxy, state.Settings.TUN, state.Settings.AutoStart, state.Settings.AutoUpdate = false, false, false, false
	work := t.TempDir()
	if err = store.Save(work, state); err != nil {
		t.Fatal(err)
	}
	c := New(work, false)
	defer c.Close()
	c.exitProbe = func(context.Context, int) (probe.Exit, error) { return probe.Exit{}, nil }
	c.toggleConnect()
	ready := false
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		c.Poll()
		if c.status.Phase == kernel.Running && !c.network.Busy {
			ready = true
			break
		}
	}
	if !ready {
		t.Fatal("isolated real proxy did not become ready")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	if err = probe.CheckConnectivity(ctx, state.Settings.HTTPPort); err != nil {
		t.Fatal("current proxy connectivity", err)
	}
	for _, kind := range []string{"xray", "sing", "mihomo"} {
		t.Run(kind, func(t *testing.T) {
			u := maintenance.New(state.Settings.HTTPPort)
			defer u.Close()
			update, err := u.Check(ctx, kind, "")
			if err != nil {
				t.Fatal("proxied official metadata", err)
			}
			cache := t.TempDir()
			archive, err := u.Download(ctx, update, cache, nil)
			if err != nil {
				t.Fatal("proxied official archive", err)
			}
			stage, err := maintenance.Extract(ctx, update, archive, cache)
			if err != nil {
				t.Fatal("official package preflight", err)
			}
			target := t.TempDir()
			core := map[string]string{"xray": "xray.exe", "sing": "sing-box.exe", "mihomo": "mihomo.exe"}[kind]
			var version string
			if err = maintenance.Install(ctx, stage, target, t.TempDir(), func() error {
				var e error
				version, e = maintenance.BinaryVersion(ctx, kind, filepath.Join(target, core))
				return e
			}); err != nil {
				t.Fatal("isolated install", err)
			}
			if version != update.Version {
				t.Fatal("installed version differs from verified official metadata")
			}
			t.Logf("current-proxy official %s: %d bytes, SHA256/extraction/version and isolated install passed", kind, update.Asset.Size)
		})
	}
}
