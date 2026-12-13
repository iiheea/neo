package client

import (
	"context"
	"errors"
	"testing"
	"time"

	"rain/internal/kernel"
	"rain/internal/model"
	"rain/internal/store"
)

func healthNodes(t *testing.T) []model.Node {
	t.Helper()
	nodes := []model.Node{{Name: "main", Protocol: "http", Server: "example.invalid", Port: 8080, SubscriptionID: "one"}, {Name: "backup1", Protocol: "http", Server: "example.invalid", Port: 8081, SubscriptionID: "two"}, {Name: "backup2", Protocol: "http", Server: "example.invalid", Port: 8082}}
	for i := range nodes {
		if err := nodes[i].Normalize(); err != nil {
			t.Fatal(err)
		}
	}
	return nodes
}

func TestSettingsAndCrossSubscriptionBackupsSurviveReload(t *testing.T) {
	dir := t.TempDir()
	s := model.Default()
	s.Nodes = healthNodes(t)
	s.Subscriptions = []model.Subscription{{ID: "one"}, {ID: "two"}}
	s.SelectedID = s.Nodes[0].ID
	if err := store.Save(dir, s); err != nil {
		t.Fatal(err)
	}
	c := New(dir, false)
	if !c.SaveBackups([]string{s.Nodes[1].ID, s.Nodes[2].ID}) {
		t.Fatal("cross-subscription selection rejected")
	}
	settings := c.state.Settings.Copy()
	settings.DNS = "https://dns.google/dns-query"
	settings.LogRetentionDays = 15
	settings.AutoRestartKernel = true
	settings.CloseToTray = true
	if !c.SaveSettings(settings) {
		t.Fatal("valid settings rejected")
	}
	c.Close()
	loaded, err := store.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Settings.DNS != settings.DNS || len(loaded.Settings.BackupNodeIDs) != 2 || loaded.Settings.BackupNodeIDs[0] != s.Nodes[1].ID || loaded.Settings.RetentionDays() != 15 || !loaded.Settings.CloseToTray {
		t.Fatal("settings lost on restart")
	}
}

func TestBackupValidationPreservesPriorSelection(t *testing.T) {
	c := New(t.TempDir(), true)
	defer c.Close()
	c.state.Nodes = healthNodes(t)
	c.state.Subscriptions = []model.Subscription{{ID: "one"}, {ID: "two"}}
	c.state.SelectedID = c.state.Nodes[0].ID
	if !c.SaveBackups([]string{c.state.Nodes[1].ID}) {
		t.Fatal("valid selection rejected")
	}
	for _, ids := range [][]string{{c.state.SelectedID}, {"deleted"}, {c.state.Nodes[1].ID, c.state.Nodes[1].ID}} {
		if c.SaveBackups(ids) || len(c.state.Settings.BackupNodeIDs) != 1 || c.state.Settings.BackupNodeIDs[0] != c.state.Nodes[1].ID {
			t.Fatal("failed save changed prior selection")
		}
	}
	c.state.Subscriptions[1].Disabled = true
	if c.SaveBackups([]string{c.state.Nodes[1].ID}) {
		t.Fatal("disabled subscription accepted")
	}
}

func TestDNSFailureAndLiveChangeDoNotReplaceSettings(t *testing.T) {
	c := New(t.TempDir(), true)
	defer c.Close()
	if c.SaveDNS("bad address") || c.state.Settings.DNS != "" {
		t.Fatal("malformed resolver saved")
	}
	c.status.Phase = kernel.Running
	if c.SaveDNS("1.1.1.1") || c.state.Settings.DNS != "" {
		t.Fatal("live resolver changed without reconnect")
	}
}

func TestBackupOrderSkipsDisabledAndNeverCycles(t *testing.T) {
	c := New(t.TempDir(), true)
	defer c.Close()
	c.state.Nodes = healthNodes(t)
	c.state.Subscriptions = []model.Subscription{{ID: "one"}, {ID: "two", Disabled: true}}
	c.state.SelectedID = c.state.Nodes[0].ID
	c.status.NodeID = c.state.SelectedID
	c.state.Settings.BackupNodeIDs = []string{c.state.Nodes[1].ID, c.state.Nodes[2].ID}
	if !c.queueBackup(time.Now()) || c.health.pending != c.state.Nodes[2].ID {
		t.Fatal("backup ignored eligibility/order")
	}
	c.state.SelectedID = c.state.Nodes[2].ID
	c.status.NodeID = c.state.SelectedID
	if c.queueBackup(time.Now()) {
		t.Fatal("automatic reconnect loop revisited failed node")
	}
}

func TestHealthWorkerIsSingleAndExitWaitsForCancellation(t *testing.T) {
	c := New(t.TempDir(), true)
	c.check = false
	c.state.Nodes = healthNodes(t)
	c.state.Settings.BackupNodeIDs = []string{c.state.Nodes[1].ID}
	c.health.wantConnected = true
	c.status = kernel.Status{Phase: kernel.Running, NodeID: c.state.Nodes[0].ID, Since: time.Now().Add(-time.Minute)}
	c.health.lastSession = c.status.Since
	started, cancelled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	c.health.check = func(ctx context.Context, _ int) error {
		close(started)
		<-ctx.Done()
		close(cancelled)
		<-release
		return ctx.Err()
	}
	c.tickHealth(time.Now())
	awaitExitSignal(t, started)
	for range 100 {
		c.tickHealth(time.Now().Add(time.Minute))
	}
	done := make(chan struct{})
	go func() { c.Close(); close(done) }()
	awaitExitSignal(t, cancelled)
	select {
	case <-done:
		t.Fatal("exit returned before owned worker cleanup")
	case <-time.After(25 * time.Millisecond):
	}
	close(release)
	awaitExitSignal(t, done)
}

func TestHealthNeedsConsecutiveFailuresBeforeSwitching(t *testing.T) {
	c := New(t.TempDir(), true)
	defer c.Close()
	c.check = false
	c.state.Nodes = healthNodes(t)
	c.state.Subscriptions = []model.Subscription{{ID: "one"}, {ID: "two"}}
	c.state.SelectedID = c.state.Nodes[0].ID
	c.state.Settings.BackupNodeIDs = []string{c.state.Nodes[1].ID}
	c.health.wantConnected = true
	c.status = kernel.Status{Phase: kernel.Running, NodeID: c.state.SelectedID, Since: time.Now().Add(-time.Minute)}
	c.health.lastSession = c.status.Since
	c.health.check = func(context.Context, int) error { return errors.New("timeout") }
	for i := 0; i < 2; i++ {
		c.tickHealth(time.Now().Add(time.Duration(i) * time.Minute))
		select {
		case f := <-c.posted:
			f()
		case <-time.After(time.Second):
			t.Fatal("health result absent")
		}
		if i == 0 && c.health.pending != "" {
			t.Fatal("one failure switched live node")
		}
	}
	if c.health.pending != c.state.Nodes[1].ID {
		t.Fatal("repeated failure did not queue selected backup")
	}
}

func TestPersistentRecordsPrunedOnceAndUnchangedTicksDoNotWrite(t *testing.T) {
	c := New(t.TempDir(), true)
	defer c.Close()
	c.check = false
	now := time.Now()
	c.state.SubscriptionRecords = []model.SubscriptionRecord{{ID: "old", Start: now.Add(-8 * 24 * time.Hour)}, {ID: "new", Start: now.Add(-time.Hour)}}
	c.tickLogRetention(now)
	if len(c.state.SubscriptionRecords) != 1 || c.state.SubscriptionRecords[0].ID != "new" {
		t.Fatal("expired records retained")
	}
	revision := c.revision
	c.tickLogRetention(now.Add(time.Minute))
	c.tickLogRetention(now.Add(2 * time.Hour))
	if c.revision != revision {
		t.Fatal("unchanged retention check rewrote account")
	}
}
