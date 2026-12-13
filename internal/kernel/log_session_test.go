package kernel

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestNewLogSessionStartsEmptyAndPreservesDiskHistory(t *testing.T) {
	dir := t.TempDir()
	first := New(dir, func() {})
	if err := first.EnableLogPersistence(7); err != nil {
		t.Fatal(err)
	}
	first.Log("previous-session failure")
	first.Close()
	files, err := first.persistence.files()
	if err != nil || len(files) != 1 {
		t.Fatal("missing history", err)
	}
	path := filepath.Join(first.persistence.dir, files[0].name)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	second := New(dir, func() {})
	if err := second.EnableLogPersistence(7); err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	_, logs := second.Snapshot()
	if len(logs) != 0 {
		t.Fatalf("new session restored %d historical records into current view", len(logs))
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("opening a session rewrote history")
	}
	second.Log("current-session event")
	_, logs = second.Snapshot()
	if len(logs) != 1 || logs[0].Text != "current-session event" {
		t.Fatal("current session includes old content")
	}
	second.ClearLogs()
	second.Log("event after clear")
	_, logs = second.Snapshot()
	if len(logs) != 1 || logs[0].Text != "event after clear" {
		t.Fatal("current-session clear broke new records")
	}
}
