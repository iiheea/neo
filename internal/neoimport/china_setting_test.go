package neoimport

import (
	"os"
	"path/filepath"
	"testing"
)

func TestImportedChinaRoutingPreservesOriginalDefaultAndExplicitChoice(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want bool
	}{{`{}`, true}, {`{"BypassCn":true}`, true}, {`{"BypassCn":false}`, false}} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(tc.raw), 0600); err != nil {
			t.Fatal(err)
		}
		s, _, err := Read(dir)
		if err != nil {
			t.Fatal(err)
		}
		if s.Settings.BypassChina != tc.want {
			t.Fatalf("%s: original CN setting lost", tc.raw)
		}
	}
}
