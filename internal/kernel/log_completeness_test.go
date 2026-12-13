package kernel

import (
	"os"
	"path/filepath"
	"rain/internal/model"
	"strings"
	"testing"
)

func TestLogQueueLossIsAccurateVisibleAndPersisted(t *testing.T) {
	m := New(t.TempDir(), func() {})
	p := &logPersistence{dir: filepath.Join(m.dir, "kernel-logs"), queue: make(chan persistentLog, 1), stop: make(chan struct{})}
	p.retention.Store(7)
	if err := os.MkdirAll(p.dir, 0700); err != nil {
		t.Fatal(err)
	}
	m.persistence = p
	p.onDrop = func(s string) { m.recordLog(s, false) }
	for range 4 {
		m.Log("independent event")
	}
	p.drainAndWrite(nil)
	_, logs := m.Snapshot()
	want := "日志写盘队列已满，有 3 条记录未能保存"
	if logs[len(logs)-1].Text != want || p.dropped.Load() != 0 {
		t.Fatal("drop count missing/misrepresented in live log")
	}
	files, err := p.files()
	if err != nil || len(files) != 1 {
		t.Fatalf("loss report not saved: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(p.dir, files[0].name))
	if err != nil || !strings.Contains(string(data), want) {
		t.Fatal("disk missing accurate loss report")
	}
	if len(p.queue) != 0 {
		t.Fatal("loss report recursively enqueued itself")
	}
}

func TestRealChildPipeContinuesAfterLongLineAndFlushesTerminalLog(t *testing.T) {
	t.Setenv("RAIN_FAKE_CORE", "1")
	t.Setenv("RAIN_FAKE_CORE_LONG_LOG", "1")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	socks, http := freePorts(t)
	settings := model.Default().Settings
	settings.KernelPath, settings.SOCKSPort, settings.HTTPPort = exe, socks, http
	m := New(t.TempDir(), func() {})
	if err = m.EnableLogPersistence(7); err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if err = m.Start(model.Node{ID: "pipe-check", Protocol: "socks", Server: "example.invalid", Port: 1080}, settings); err != nil {
		t.Fatal(err)
	}
	await(t, m, Running)
	m.Close()
	_, logs := m.Snapshot()
	found := false
	for _, r := range logs {
		if r.Text == "after-long-line-kernel-error" {
			found = true
		}
	}
	if !found || logs[len(logs)-1].Text != "本地代理已停止" {
		t.Fatal("actual pipe lost subsequent error or final shutdown record")
	}
	restored := New(m.dir, func() {})
	if err = restored.EnableLogPersistence(7); err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if _, current := restored.Snapshot(); len(current) != 0 {
		t.Fatal("new session replayed the preceding session's shutdown")
	}
	saved, err := restored.persistence.loadRecent()
	if err != nil || len(saved) != len(logs) || saved[len(saved)-1].Text != "本地代理已停止" {
		t.Fatal("Close completed before its terminal log was persisted")
	}
}

func TestLiveLogRedactionMatchesPersistedAndExportableSnapshot(t *testing.T) {
	m := New(t.TempDir(), func() {})
	m.SetLogSecrets([]string{"private-node-password"})
	m.Log("operation failed: https://example.invalid/sub?token=hidden private-node-password")
	_, logs := m.Snapshot()
	if len(logs) != 1 || strings.Contains(logs[0].Text, "token=") || strings.Contains(logs[0].Text, "private-node-password") {
		t.Fatal("live/exported snapshot contains credentials")
	}
}

func TestLogDiskFailureAndRecoveryAreRecordedAsTransitions(t *testing.T) {
	parent := t.TempDir()
	path := filepath.Join(parent, "obstructed")
	if err := os.WriteFile(path, []byte("file blocks directory"), 0600); err != nil {
		t.Fatal(err)
	}
	p := &logPersistence{dir: filepath.Join(path, "logs")}
	p.retention.Store(7)
	errorsSeen, recovered := 0, 0
	p.onError = func(err error) {
		if err == nil {
			t.Fatal("error cause missing")
		}
		errorsSeen++
	}
	p.onRecover = func() { recovered++ }
	rows := []persistentLog{{Text: "operation result"}}
	p.write(rows)
	p.write(rows)
	if errorsSeen != 1 {
		t.Fatal("unchanged disk error repeatedly flooded the log")
	}
	p.dir = parent
	p.write(rows)
	if recovered != 1 {
		t.Fatal("disk recovery was not recorded")
	}
	p.dir = filepath.Join(path, "logs")
	p.write(rows)
	if errorsSeen != 2 {
		t.Fatal("new disk failure after recovery was silently suppressed")
	}
}
