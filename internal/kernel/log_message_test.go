package kernel

import (
	"fmt"
	"strings"
	"testing"
)

func TestLogRedactionPreservesTimesAndConnectionIDs(t *testing.T) {
	for _, value := range []string{"15:20:30", "15:20:30.123456", "[1234567890]", "[443]", "12:34:56 +0900", "2026/12/12 15:20:30.123 [Warning] [123456]"} {
		if got := sanitizePersistentLog(value, nil); got != value {
			t.Fatalf("non-address changed: %q -> %q", value, got)
		}
	}
	for _, address := range []string{"[2001:db8::9]", "2001:db8::9", "::1", "[fe80::1%12]", "[fe80::1%Ethernet]", "fe80::1%eth0", "[::ffff:192.0.2.1]", "::ffff:192.0.2.1"} {
		got := sanitizePersistentLog("dial "+address+" failed", nil)
		if got != "dial [地址已隐藏] failed" {
			t.Fatalf("IPv6 address was not redacted: %q", got)
		}
	}
}

func TestKernelLogNormalizesTerminalColorsTimestampsAndTemporaryIDs(t *testing.T) {
	cases := []struct{ input, want string }{
		{"2026/12/12 15:20:30.123 [Warning] [123456] proxy/http: failed > io: closed pipe", "[Warning] proxy/http: failed > io: closed pipe"},
		{"[TUN] +0900 2026-12-12 15:20:30 " + "\x1b[33mWARN\x1b[0m [123456 10.0s] connection: i/o timeout", "[TUN] WARN connection: i/o timeout"},
	}
	for _, test := range cases {
		got, repeatable := normalizeKernelLog(test.input)
		if got != test.want || !repeatable {
			t.Fatalf("got %q repeatable=%v; want %q", got, repeatable, test.want)
		}
	}
	if got, repeatable := normalizeKernelLog("订阅更新失败：HTTP 503"); got != "订阅更新失败：HTTP 503" || repeatable {
		t.Fatal("an application operation was treated as a duplicate kernel line")
	}
}

func TestRepeatedKernelFaultKeepsCountLatestTimeAndStableRow(t *testing.T) {
	wakes := 0
	m := New(t.TempDir(), func() { wakes++ })
	m.Log("2026/12/12 15:20:30.123 [Warning] [123456] proxy/http: io: closed pipe")
	_, first, version := m.SnapshotSince(0, nil)
	for i := range 2000 {
		m.Log(fmt.Sprintf("2026/12/12 15:20:31.456 [Warning] [%d] proxy/http: io: closed pipe", i+100))
	}
	_, next, nextVersion := m.SnapshotSince(version, first)
	if len(next) != 1 || next[0].Count != 2001 || next[0].ID != first[0].ID || nextVersion <= version || !next[0].At.After(first[0].At) {
		t.Fatalf("fault was lost or inflated the ring: %+v", next)
	}
	if first[0].Count != 1 || !strings.Contains(next[0].DisplayText(), "累计 2001 次") || strings.Contains(next[0].Text, "地址已隐藏") {
		t.Fatal("immutable snapshot, repeat count or readable message is wrong")
	}
	if wakes != 8 {
		t.Fatalf("warning storm woke the UI %d times instead of the source's 8 milestones", wakes)
	}
	m.Log("2026/12/12 15:20:32 [Warning] [999] proxy/http: different failure")
	m.Log("user started update")
	m.Log("user started update")
	_, rows := m.Snapshot()
	if len(rows) != 4 {
		t.Fatal("different faults or separate user actions were collapsed")
	}
	m.ClearLogs()
	m.Log("2026/12/12 15:20:33 [Warning] [123456] proxy/http: io: closed pipe")
	_, rows = m.Snapshot()
	if len(rows) != 1 || rows[0].Count != 1 {
		t.Fatal("clearing logs retained old aggregate state")
	}
}

func TestRepeatedKernelFaultPersistsItsTotal(t *testing.T) {
	m := New(t.TempDir(), func() {})
	if err := m.EnableLogPersistence(7); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		m.Log("[TUN] +0900 2026-12-12 15:20:30 WARN [123456 1s] connection: i/o timeout")
	}
	m.Close()
	saved, err := m.persistence.loadRecent()
	if err != nil || len(saved) == 0 || saved[len(saved)-1].Count != 3 || strings.Contains(saved[len(saved)-1].Text, "地址已隐藏") {
		t.Fatalf("repeat summary was not flushed: %+v, %v", saved, err)
	}
}

func TestKernelErrorsRemainSeparateAndLocalAddressesRemainReadable(t *testing.T) {
	m := New(t.TempDir(), func() {})
	for range 3 {
		m.Log("[TUN] +0900 2026-12-12 15:20:30 ERROR [123456 1s] connection: dial 192.0.2.1:443: i/o timeout")
	}
	_, records := m.Snapshot()
	if len(records) != 3 {
		t.Fatal("source error events were suppressed as repeated warnings")
	}
	for _, record := range records {
		if !strings.Contains(record.Text, "192.0.2.1:443") || strings.ContainsAny(record.Text, "\x1b") {
			t.Fatal("local diagnostic address lost or terminal color escaped into the UI")
		}
		if strings.Contains(RedactLogForExport(record.Text), "192.0.2.1") {
			t.Fatal("export leaked a diagnostic address")
		}
	}
}

func TestWarningMilestonesFlushFinalTotalBeforeClear(t *testing.T) {
	m := New(t.TempDir(), func() {})
	if err := m.EnableLogPersistence(7); err != nil {
		t.Fatal(err)
	}
	for range 2001 {
		m.Log("2026/12/12 15:20:30 [Warning] [123] proxy/http: closed pipe")
	}
	m.ClearLogs()
	m.Close()
	saved, err := m.persistence.loadRecent()
	if err != nil || len(saved) != 9 || saved[len(saved)-1].Count != 2001 {
		t.Fatalf("source milestones or final count lost: rows=%d err=%v", len(saved), err)
	}
	_, current := m.Snapshot()
	if len(current) != 0 {
		t.Fatal("cleared logs reappeared")
	}
}
