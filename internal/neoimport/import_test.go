package neoimport

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"rain/internal/model"
	"rain/internal/store"
	"strings"
	"testing"
	"time"
)

const uuid = "11111111-1111-4111-8111-111111111111"

func fixture(t *testing.T) (string, []byte, []byte) {
	t.Helper()
	dir := t.TempDir()
	state := []byte(`{
  "Subscriptions": [
    {"Id":"sub-a","Name":"Feed A","Url":"https://secret.invalid/path?token=secret-token","Enabled":true,"SubUpload":12,"SubDownload":34,"SubTotal":100,"SubExpireUnix":2000000000,"LastFetchUnix":1700000000},
    {"Id":"sub-b","Name":"Disabled Feed","Url":"https://disabled.invalid/token","Enabled":false}
  ],
  "ManualLinks": ["vless://` + uuid + `@127.0.0.2:443?type=tcp&security=none#Manual\nhysteria2://secret-password@127.0.0.3:443#Unsupported"],
  "PrimarySubscriptionId":"sub-a",
  "LastNodeName":"Tokyo-1",
  "LastNodeSourceId":"sub-a"
}`)
	body := "vless://" + uuid + "@127.0.0.1:443?type=tcp&security=none#Tokyo-1\nhysteria2://secret-password@127.0.0.4:443#Unsupported"
	cache, err := json.Marshal(map[string]string{
		"sub-a": base64.StdEncoding.EncodeToString([]byte(body)),
		"sub-b": "vless://" + uuid + "@127.0.0.5:443?type=tcp&security=none#Disabled-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "state.json"), state, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "subscription-cache.json"), cache, 0600); err != nil {
		t.Fatal(err)
	}
	return dir, state, cache
}

func TestReadImportsSupportedSnapshotWithoutChangingSource(t *testing.T) {
	source, wantState, wantCache := fixture(t)
	state, report, err := Read(source)
	if err != nil {
		t.Fatal(err)
	}
	if report.Subscriptions != 2 || report.Nodes != 5 || report.ManualNodes != 2 || report.SkippedNodes != 0 {
		t.Fatalf("unexpected counts: %+v", report)
	}
	if state.PrimarySubscriptionID != "sub-a" {
		t.Fatalf("primary subscription lost: %q", state.PrimarySubscriptionID)
	}
	if state.SelectedID == "" {
		t.Fatal("selected node was not matched")
	}
	if len(state.Nodes) != 5 {
		t.Fatalf("unexpected imported nodes: %d", len(state.Nodes))
	}
	hysteriaNodes := 0
	for _, node := range state.Nodes {
		if node.Protocol == "hysteria2" {
			hysteriaNodes++
			if node.Auth == "" || node.Network != "hysteria" || node.Security != "tls" {
				t.Fatal("Hysteria2 node lost required connection fields")
			}
		}
	}
	if hysteriaNodes != 2 {
		t.Fatalf("expected two supported Hysteria2 nodes, got %d", hysteriaNodes)
	}
	disabledFound := false
	for _, node := range state.Nodes {
		if node.SubscriptionID == "sub-b" && !state.NodeEnabled(node) {
			disabledFound = true
		}
	}
	if !disabledFound {
		t.Fatal("disabled subscription node was not retained as disabled")
	}
	if state.Subscriptions[0].Quota.Upload == nil || *state.Subscriptions[0].Quota.Upload != 12 ||
		state.Subscriptions[0].Quota.Download == nil || *state.Subscriptions[0].Quota.Download != 34 {
		t.Fatal("real quota counters were not preserved")
	}
	if !state.Subscriptions[0].UpdatedAt.Equal(time.Unix(1700000000, 0)) {
		t.Fatal("subscription timestamp was not preserved")
	}
	for name, want := range map[string][]byte{"state.json": wantState, "subscription-cache.json": wantCache} {
		got, readErr := os.ReadFile(filepath.Join(source, name))
		if readErr != nil || string(got) != string(want) {
			t.Fatalf("source file %s changed", name)
		}
	}
}

func TestImportWritesOnlyIndependentTargetAndRefusesOverwrite(t *testing.T) {
	source, _, _ := fixture(t)
	target := filepath.Join(t.TempDir(), "RainGo")
	report, err := Import(source, target)
	if err != nil || report.Nodes != 5 {
		t.Fatalf("import failed: %+v %v", report, err)
	}
	loaded, err := store.Load(target)
	if err != nil || len(loaded.Nodes) != 5 || loaded.PrimarySubscriptionID != "sub-a" {
		t.Fatalf("independent Rain-Go state invalid: %v", err)
	}
	before, err := os.ReadFile(filepath.Join(target, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Import(source, target); err == nil || !strings.Contains(err.Error(), "未覆盖") {
		t.Fatalf("existing target should be refused: %v", err)
	}
	after, err := os.ReadFile(filepath.Join(target, "state.json"))
	if err != nil || string(before) != string(after) {
		t.Fatal("existing Rain-Go state was changed")
	}
}

func TestImportRejectsOverlappingDirectories(t *testing.T) {
	source, _, _ := fixture(t)
	if _, err := Import(source, source); err == nil {
		t.Fatal("same source and target must be rejected")
	}
	if _, err := Import(source, filepath.Join(source, "rain-go")); err == nil {
		t.Fatal("target nested under source must be rejected")
	}
}

func TestMergeVerifiedHysteria2AddsOnlySelectedNodesAndKeepsSelection(t *testing.T) {
	sourceDir, _, _ := fixture(t)
	source, _, err := Read(sourceDir)
	if err != nil {
		t.Fatal("source snapshot could not be read")
	}
	var enabledH2, unverifiedH2 string
	for _, node := range source.Nodes {
		if node.Protocol != "hysteria2" {
			continue
		}
		if node.SubscriptionID == "sub-a" {
			enabledH2 = node.ID
		} else if node.SubscriptionID == "" {
			unverifiedH2 = node.ID
		}
	}
	if enabledH2 == "" || unverifiedH2 == "" {
		t.Fatal("fixture is missing Hysteria2 migration cases")
	}
	selected := source.Nodes[0].ID
	target := source
	target.Nodes = append([]model.Node(nil), source.Nodes[:1]...)
	target.SelectedID = selected
	target.Subscriptions = append([]model.Subscription(nil), source.Subscriptions...)
	added, err := MergeVerifiedHysteria2(&target, source, []string{enabledH2})
	if err != nil || added != 1 {
		t.Fatalf("verified merge failed: added=%d err=%v", added, err)
	}
	if target.SelectedID != selected || len(target.Nodes) != 2 {
		t.Fatal("merge changed current selection or added unexpected nodes")
	}
	for _, node := range target.Nodes {
		if node.ID == unverifiedH2 {
			t.Fatal("unverified/disabled node was imported")
		}
	}
	if _, err := MergeVerifiedHysteria2(&target, source, []string{source.Nodes[0].ID}); err == nil {
		t.Fatal("non-Hysteria2 node accepted in verified list")
	}
}

func TestReadRejectsMalformedFilesWithoutLeakingContent(t *testing.T) {
	dir := t.TempDir()
	secret := "subscription-secret-that-must-not-appear"
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(secret), 0600); err != nil {
		t.Fatal(err)
	}
	_, _, err := Read(dir)
	if err == nil || strings.Contains(err.Error(), secret) {
		t.Fatalf("malformed file error must be generic: %v", err)
	}
}
