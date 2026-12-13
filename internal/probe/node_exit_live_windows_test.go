//go:build windows

package probe

import (
	"context"
	"crypto/sha256"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"rain/internal/store"
)

// Opt-in only. Formal account state is read-only, and all transient credentials
// are restricted to the explicitly supplied EFS test directory.
func TestLiveSelectedNodeExit(t *testing.T) {
	data, work := os.Getenv("RAIN_LIVE_ACCOUNT_DATA"), os.Getenv("RAIN_LIVE_EFS_TEST_DIR")
	if data == "" || work == "" {
		t.Skip("requires explicit account and EFS directory")
	}
	if requireEncryptedDirectory(work) != nil {
		t.Fatal("test directory is not EFS encrypted")
	}
	path := filepath.Join(data, "state.json")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal("cannot read account")
	}
	state, err := store.Load(data)
	if err != nil {
		t.Fatal("cannot load selected node")
	}
	node, ok := state.Selected()
	if !ok || !state.NodeEnabled(node) {
		t.Fatal("selected node unavailable")
	}
	if xray := os.Getenv("RAIN_XRAY_TEST"); xray != "" {
		state.Settings.KernelPath = xray
	}
	ctx, cancel := context.WithTimeout(context.Background(), 22*time.Second)
	defer cancel()
	started := time.Now()
	result, err := NodeExit(ctx, node, state.Settings, work)
	if err != nil {
		t.Fatalf("selected exit query failed: category=%s", classifyProbeError(err))
	}
	addr, err := netip.ParseAddr(result.IP)
	if err != nil || addr.IsPrivate() || addr.IsLoopback() || addr.IsUnspecified() || addr.IsMulticast() {
		t.Fatal("exit service did not return a valid public address")
	}
	if len(result.Country) != 2 {
		t.Fatal("exit service did not return country")
	}
	for _, r := range result.Country {
		if r < 'A' || r > 'Z' {
			t.Fatal("country code is invalid")
		}
	}
	if err = assertProbeCleanup(work); err != nil {
		t.Fatal("temporary core or configuration was not cleaned")
	}
	after, err := os.ReadFile(path)
	if err != nil || sha256.Sum256(before) != sha256.Sum256(after) {
		t.Fatal("formal account changed during read-only query")
	}
	t.Logf("valid public IP returned=true; country=%s; elapsed=%d ms; formal state unchanged; core/config cleanup passed", result.Country, time.Since(started).Milliseconds())
}
