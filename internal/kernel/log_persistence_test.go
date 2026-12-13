package kernel

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestNewSessionDoesNotReplayOldFailuresOrReadyMarkers(t *testing.T) {
	dir := t.TempDir()
	logDir := filepath.Join(dir, "kernel-logs")
	if err := os.MkdirAll(logDir, 0700); err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(-time.Hour)
	want := []persistentLog{
		{At: at, Text: "维护操作失败：更新包下载中断"},
		{At: at.Add(time.Minute), Text: "Rain 已就绪；连接失败"},
		{At: at.Add(2 * time.Minute), Text: "无法连接官方更新服务器，请检查网络后重试"},
	}
	var original bytes.Buffer
	encoder := json.NewEncoder(&original)
	for _, r := range want {
		if err := encoder.Encode(r); err != nil {
			t.Fatal(err)
		}
		// Obsolete startup noise must not evict an earlier real failure.
		for range maxLogRecords + 1 {
			if err := encoder.Encode(persistentLog{At: r.At, Text: "Rain 已就绪；未连接"}); err != nil {
				t.Fatal(err)
			}
		}
	}
	path := filepath.Join(logDir, "kernel-"+at.Format("20060102")+"-000001.jsonl")
	if err := os.WriteFile(path, original.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	m := New(dir, func() {})
	if err := m.EnableLogPersistence(7); err != nil {
		t.Fatal(err)
	}
	_, logs := m.Snapshot()
	m.Close()
	if len(logs) != 0 {
		t.Fatalf("restored %d historical logs into a new session", len(logs))
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	actual, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(actual, original.Bytes()) || !before.ModTime().Equal(after.ModTime()) {
		t.Fatal("loading filtered history rewrote the original log file")
	}
}

func TestLogPersistenceRetainsBoundedArchiveWithoutReplayOrIdleWrites(t *testing.T) {
	dir := t.TempDir()
	m := New(dir, func() {})
	if err := m.EnableLogPersistence(7); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(filepath.Join(dir, "kernel-logs")); len(entries) != 0 {
		t.Fatal("idle logger created an empty file")
	}
	for i := 0; i < 140; i++ {
		m.Log("saved record")
	}
	m.Close()
	m.Close()
	files, err := m.persistence.files()
	if err != nil || len(files) != 1 {
		t.Fatalf("flush failed: %v %d", err, len(files))
	}
	before, err := os.Stat(filepath.Join(m.persistence.dir, files[0].name))
	if err != nil {
		t.Fatal(err)
	}
	reloaded := New(dir, func() {})
	if err := reloaded.EnableLogPersistence(7); err != nil {
		t.Fatal(err)
	}
	_, logs := reloaded.Snapshot()
	if len(logs) != 0 {
		t.Fatalf("history replayed %d records into a new session", len(logs))
	}
	archive, err := reloaded.persistence.loadRecent()
	if err != nil || len(archive) != maxLogRecords {
		t.Fatalf("bounded disk archive lost: %d, %v", len(archive), err)
	}
	time.Sleep(160 * time.Millisecond)
	reloaded.Close()
	after, err := os.Stat(filepath.Join(m.persistence.dir, files[0].name))
	if err != nil {
		t.Fatal(err)
	}
	if !before.ModTime().Equal(after.ModTime()) || before.Size() != after.Size() {
		t.Fatal("restoring/idle logger rewrote unchanged logs")
	}
}

func TestPersistentLogRedactionCoversURLsUUIDAddressesAndStateSecrets(t *testing.T) {
	m := New(t.TempDir(), func() {})
	m.SetLogSecrets([]string{"literal-password", "my-private-key", "my-host.invalid", "node private label", "short"})
	if err := m.EnableLogPersistence(7); err != nil {
		t.Fatal(err)
	}
	m.Log(`https://host.invalid/sub?token=hidden vless://uuid@host.invalid password="literal-password" publicKey=my-private-key uuid=12345678-1234-1234-1234-123456789abc Authorization: Bearer abcdef.token 203.0.113.7 [2001:db8::9] my-host.invalid node private label short`)
	m.Close()
	files, _ := m.persistence.files()
	b, err := os.ReadFile(filepath.Join(m.persistence.dir, files[0].name))
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"host.invalid", "hidden", "literal-password", "my-private-key", "12345678-1234", "abcdef.token", "203.0.113.7", "2001:db8::9", "my-host.invalid", "node private label", "short"} {
		if strings.Contains(string(b), value) {
			t.Fatalf("sensitive field persisted: %q", value)
		}
	}
	if !strings.Contains(string(b), "已隐藏") {
		t.Fatal("redaction markers missing")
	}
}

func TestPersistentLogsRecoverCrashTailAndSkipCorruptLongRecords(t *testing.T) {
	dir := t.TempDir()
	logDir := filepath.Join(dir, "kernel-logs")
	if err := os.MkdirAll(logDir, 0700); err != nil {
		t.Fatal(err)
	}
	valid, _ := json.Marshal(persistentLog{At: time.Now(), Text: "old complete record"})
	path := filepath.Join(logDir, "kernel-"+time.Now().Format("20060102")+"-000001.jsonl")
	data := strings.Repeat("x", 10000) + "\n" + string(valid) + "\n" + `{"at":`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	m := New(dir, func() {})
	if err := m.EnableLogPersistence(7); err != nil {
		t.Fatal(err)
	}
	_, logs := m.Snapshot()
	if len(logs) != 0 {
		t.Fatal("history was replayed during crash-tail recovery")
	}
	m.Log("new complete record")
	m.Close()
	files, _ := m.persistence.files()
	b, err := os.ReadFile(filepath.Join(logDir, files[len(files)-1].name))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), `{"at":{"at"`) {
		t.Fatal("new write joined corrupt tail")
	}
	loaded, err := m.persistence.loadRecent()
	if err != nil || len(loaded) != 2 || loaded[1].Text != "new complete record" {
		t.Fatalf("post-crash append unavailable: %v %d", err, len(loaded))
	}
}

func TestPersistentLogsStayWithinDiskAndFileBoundsAndRetention(t *testing.T) {
	dir := t.TempDir()
	m := New(dir, func() {})
	if err := m.EnableLogPersistence(7); err != nil {
		t.Fatal(err)
	}
	// Exercise the worker's actual append/rotation path with bounded batches.
	p := m.persistence
	rows := make([]persistentLog, 64)
	for i := range rows {
		rows[i] = persistentLog{At: time.Now(), Text: strings.Repeat("雨", 600)}
	}
	for range 45 {
		if err := p.append(rows, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	files, err := p.files()
	if err != nil {
		t.Fatal(err)
	}
	var total int64
	for _, f := range files {
		if f.size > logFileLimit {
			t.Fatal("single log exceeded 1 MiB")
		}
		total += f.size
	}
	if total > logDiskLimit || len(files) > 5 {
		t.Fatalf("logs unbounded: %d bytes %d files", total, len(files))
	}
	old := filepath.Join(p.dir, files[0].name)
	before := time.Now().Add(-8 * 24 * time.Hour)
	if err := os.Chtimes(old, before, before); err != nil {
		t.Fatal(err)
	}
	if err := p.prune(time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("expired file remained")
	}
	m.UpdateLogRetention(15)
	m.Close()
}

func TestHighVolumeLogQueueIsBoundedAndCountsDrops(t *testing.T) {
	var secrets atomic.Pointer[strings.Replacer]
	p := &logPersistence{queue: make(chan persistentLog, 256), stop: make(chan struct{}), secrets: &secrets}
	for range 1000 {
		p.enqueue(Log{At: time.Now(), Text: "bounded record"})
	}
	if len(p.queue) != 256 || p.dropped.Load() != 744 {
		t.Fatal("log producer blocked or queued unbounded history")
	}
	close(p.stop)
	p.enqueue(Log{At: time.Now(), Text: "after exit"})
	if len(p.queue) != 256 {
		t.Fatal("closed logger accepted work")
	}
}
