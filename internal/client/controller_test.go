package client

import (
	"context"
	"os"
	"path/filepath"
	"rain/internal/model"
	"rain/internal/store"
	"strings"
	"testing"
)

func TestChangingProbeModeCancelsAndClearsIncompatibleMeasurements(t *testing.T) {
	c := New(t.TempDir(), true)
	defer c.Close()
	ctx, cancel := context.WithCancel(context.Background())
	c.probeCancel = cancel
	c.delays["old"] = delay{ms: 20}
	c.probeDone, c.probeTotal = 1, 5
	settings := c.state.Settings
	settings.TCPOnly = true
	if !c.SaveSettings(settings) || ctx.Err() == nil || c.probeCancel != nil || len(c.delays) != 0 || c.probeDone != 0 || c.probeTotal != 0 {
		t.Fatal("TCP and HTTPS measurements were mixed or in-flight results remained valid")
	}
}

func TestPollOnlyRefreshesOnNewEvents(t *testing.T) {
	c := New(t.TempDir(), true)
	defer c.Close()
	if !c.Poll() {
		t.Fatal("initial state missing")
	}
	for range 300 {
		if c.Poll() {
			t.Fatal("unchanged state refreshed")
		}
	}
	c.core.Log("new record")
	if !c.Poll() || len(c.View().Logs) != 1 {
		t.Fatal("new log not delivered")
	}
	if c.Poll() {
		t.Fatal("same log delivered twice")
	}
}

func TestNormalRestartsDoNotAppendReadyLogs(t *testing.T) {
	dir := t.TempDir()
	const operationError = "维护操作失败：更新包下载中断"
	for restart := range 5 {
		t.Run("restart", func(t *testing.T) {
			c := New(dir, false)
			defer c.Close()
			if c.LoadError() != nil {
				t.Fatal(c.LoadError())
			}
			c.Poll()
			logs := c.View().Logs
			if len(logs) != 0 {
				t.Fatal("ordinary launch replayed history or generated an unsolicited log")
			}
			if restart == 0 {
				files, err := filepath.Glob(filepath.Join(dir, "kernel-logs", "*.jsonl"))
				if err != nil || len(files) != 0 {
					t.Fatalf("ordinary launch wrote a log file: %v %v", files, err)
				}
				c.core.Log(operationError)
				c.Poll()
				logs = c.View().Logs
				if len(logs) != 1 || logs[0].Text != operationError {
					t.Fatalf("current-session error was not delivered: %+v", logs)
				}
			}
		})
	}
	if strings.Count(archivedOperationLogs(t, dir), operationError) != 1 {
		t.Fatal("restarts duplicated or erased the saved real error")
	}
}

// Opt-in check against the installed account. The test is run from the real
// desktop context because the development shell can virtualize AppData.
func TestInstalledLogHistoryContainsOnlyUsefulRecords(t *testing.T) {
	dir := os.Getenv("RAIN_INSTALLED_LOG_CHECK_DIR")
	if dir == "" {
		t.Skip("requires explicit installed-account log directory")
	}
	c := New(dir, false)
	defer c.Close()
	if err := c.LoadError(); err != nil {
		t.Fatal(err)
	}
	c.Poll()
	logs := c.View().Logs
	if len(logs) != 0 {
		t.Fatalf("restored %d historical records into the new session", len(logs))
	}
	requireLogParts(t, archivedOperationLogs(t, dir), "更新包下载中断", "无法连接官方更新服务器")
}

func TestIsolatedPreviewCannotSaveOrUseProductionClient(t *testing.T) {
	dir := t.TempDir()
	c := New(dir, true)
	s := model.Default()
	s.Subscriptions = []model.Subscription{{ID: "preview", Name: "Preview", URL: "https://example.invalid"}}
	if err := c.PreviewState(s); err != nil {
		t.Fatal(err)
	}
	c.SaveSettings(s.Settings)
	c.Import("subscription", "Preview", "https://example.invalid/subscription")
	if c.View().Busy {
		t.Fatal("isolated preview started a subscription request")
	}
	c.Close()
	if _, err := os.Stat(filepath.Join(dir, "state.json")); !os.IsNotExist(err) {
		t.Fatal("isolated preview saved account state")
	}
	normal := New(t.TempDir(), false)
	defer normal.Close()
	if normal.PreviewState(s) == nil {
		t.Fatal("production controller accepted preview data")
	}
}

func TestReadOnlyControllerLoadsSavedDataWithoutNetworkOrWrites(t *testing.T) {
	dir := t.TempDir()
	want := model.Default()
	want.Subscriptions = []model.Subscription{{ID: "saved", Name: "Saved", URL: "https://example.invalid/sub"}}
	if err := store.Save(dir, want); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "state.json")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	c := NewReadOnly(dir)
	if !c.check || len(c.View().State.Subscriptions) != 1 {
		c.Close()
		t.Fatal("read-only controller did not load saved data with network operations disabled")
	}
	c.Import("subscription", "Saved", "https://example.invalid/sub")
	if c.View().Busy {
		c.Close()
		t.Fatal("read-only controller started a subscription request")
	}
	c.Close()
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("read-only controller changed saved data")
	}
}
