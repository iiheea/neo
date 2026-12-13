package kernel

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestLogFloodRemainsBoundedAndSnapshotsImmutable(t *testing.T) {
	m := New(t.TempDir(), func() {})
	m.Log("retained snapshot")
	_, old, v := m.SnapshotSince(0, nil)
	for range 100_000 {
		m.Log("new event")
	}
	_, rows, next := m.SnapshotSince(v, old)
	if len(rows) != 120 || rows[0].ID != 99882 || rows[119].ID != 100001 || old[0].Text != "retained snapshot" || next != 100001 {
		t.Fatal("ring lost bounds/order/immutable snapshot")
	}
	m.Log(strings.Repeat("中", 10000))
	_, rows, _ = m.SnapshotSince(next, rows)
	if utf8.RuneCountInString(rows[len(rows)-1].Text) != 601 || !utf8.ValidString(rows[len(rows)-1].Text) {
		t.Fatal("log did not limit complete unicode characters")
	}
	m.ClearLogs()
	for _, row := range m.logRing {
		if row.Text != "" {
			t.Fatal("clear retained log storage")
		}
	}
}
func BenchmarkLogBurst(b *testing.B) {
	m := New(b.TempDir(), func() {})
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		m.Log("existing immutable string")
	}
}
