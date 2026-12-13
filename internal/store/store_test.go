package store

import (
	"os"
	"path/filepath"
	"testing"

	"rain/internal/model"
)

func TestSaveLoadAndRejectedWritePreservesOldState(t *testing.T) {
	dir := t.TempDir()
	s := model.Default()
	s.Settings.Dark = true
	if err := Save(dir, s); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(filepath.Join(dir, "state.json"))
	s.Settings.HTTPPort = s.Settings.SOCKSPort
	if err := Save(dir, s); err == nil {
		t.Fatal("invalid settings were saved")
	}
	after, _ := os.ReadFile(filepath.Join(dir, "state.json"))
	if string(before) != string(after) {
		t.Fatal("failed save changed existing state")
	}
	loaded, err := Load(dir)
	if err != nil || !loaded.Settings.Dark {
		t.Fatalf("round trip: %v", err)
	}
	files, _ := filepath.Glob(filepath.Join(dir, ".state-*"))
	if len(files) != 0 {
		t.Fatal("temporary state files leaked")
	}
}

func TestCorruptConfigurationIsNotSilentlyReset(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	os.WriteFile(path, []byte("{broken"), 0600)
	if _, err := Load(dir); err == nil {
		t.Fatal("corrupt state accepted")
	}
	b, _ := os.ReadFile(path)
	if string(b) != "{broken" {
		t.Fatal("corrupt file was overwritten")
	}
}
