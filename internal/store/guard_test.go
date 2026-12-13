package store

import (
	"os"
	"path/filepath"
	"rain/internal/model"
	"testing"
)

func TestGuardRefusesStaleAndUnexpectedAccount(t *testing.T) {
	for _, initiallyPresent := range []bool{false, true} {
		t.Run(map[bool]string{false: "appears-after-empty-load", true: "external-change"}[initiallyPresent], func(t *testing.T) {
			dir := t.TempDir()
			initial := model.Default()
			if initiallyPresent {
				if err := Save(dir, initial); err != nil {
					t.Fatal(err)
				}
			}
			stale, g, err := LoadGuarded(dir)
			if err != nil {
				t.Fatal(err)
			}
			fresh := model.Default()
			fresh.Settings.Dark = true
			if err := Save(dir, fresh); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "state.json")
			before, _ := os.ReadFile(path)
			if err := g.Save(stale); err == nil {
				t.Fatal("stale process replaced account")
			}
			after, _ := os.ReadFile(path)
			if string(before) != string(after) {
				t.Fatal("account changed after rejected save")
			}
		})
	}
}

func TestGuardSupportsFirstAndRepeatedSavesAndRejectsDeletedFile(t *testing.T) {
	dir := t.TempDir()
	s, g, err := LoadGuarded(dir)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		s.Settings.Dark = !s.Settings.Dark
		if err := g.Save(s); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(filepath.Join(dir, "state.json")); err != nil {
		t.Fatal(err)
	}
	if err := g.Save(s); err == nil {
		t.Fatal("unexpected deletion was silently replaced")
	}
}

func TestMissingExistingAccountIsNotAcceptedAsFirstRun(t *testing.T) {
	for _, evidence := range []string{"startup", "backup"} {
		t.Run(evidence, func(t *testing.T) {
			dir := t.TempDir()
			if evidence == "startup" {
				os.WriteFile(filepath.Join(dir, "startup.json"), []byte(`{"nodes":58,"subscriptions":2}`), 0600)
			} else {
				p := filepath.Join(dir, "backups", "install-example", "data")
				os.MkdirAll(p, 0700)
				os.WriteFile(filepath.Join(p, "state.json"), []byte(`{}`), 0600)
			}
			if _, err := Load(dir); err == nil {
				t.Fatal("missing existing account accepted as empty")
			}
			if _, err := os.Stat(filepath.Join(dir, "state.json")); !os.IsNotExist(err) {
				t.Fatal("missing data was replaced")
			}
		})
	}
}
