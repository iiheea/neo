//go:build windows

package store

import (
	"os"
	"path/filepath"
	"testing"

	"rain/internal/model"
)

func TestEncryptedUserConfigDirectoryCanReplaceState(t *testing.T) {
	base, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp(base, "rain-store-replace-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)

	want := model.Default()
	want.Settings.Dark = true
	if err = Save(dir, want); err != nil {
		t.Fatalf("initial save: %v", err)
	}
	want.Settings.Dark = false
	want.Settings.HTTPPort++
	if err = Save(dir, want); err != nil {
		t.Fatalf("replace existing state: %v", err)
	}
	got, err := Load(dir)
	if err != nil {
		t.Fatalf("load replaced state: %v", err)
	}
	if got.Settings.Dark || got.Settings.HTTPPort != want.Settings.HTTPPort {
		t.Fatal("replacement did not persist the latest state")
	}
	if _, err = os.Stat(filepath.Join(dir, "state.json")); err != nil {
		t.Fatalf("state file missing after replacement: %v", err)
	}
}
