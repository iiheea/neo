package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"rain/internal/model"
)

func TestChinaRoutingMissingUsesOriginalDefaultAndExplicitChoiceSurvives(t *testing.T) {
	for _, tc := range []struct {
		name, extra string
		want        bool
	}{
		{"legacy-missing", "", true}, {"explicit-off", `,"bypassChina":false`, false}, {"explicit-on", `,"bypassChina":true`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			raw := `{"version":1,"settings":{"socksPort":17890,"httpPort":17891` + tc.extra + `},"nodes":[],"subscriptions":[]}`
			if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(raw), 0600); err != nil {
				t.Fatal(err)
			}
			s, guard, err := LoadGuarded(dir)
			if err != nil {
				t.Fatal(err)
			}
			if s.Settings.BypassChina != tc.want {
				t.Fatal("routing choice changed")
			}
			if err = guard.Save(s); err != nil {
				t.Fatal(err)
			}
			s, err = Load(dir)
			if err != nil || s.Settings.BypassChina != tc.want {
				t.Fatal("choice lost after save/reload", err)
			}
		})
	}
	dir := t.TempDir()
	s := model.Default()
	s.Settings.BypassChina = false
	if err := Save(dir, s); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"bypassChina": false`) {
		t.Fatal("explicit false omitted again")
	}
}
