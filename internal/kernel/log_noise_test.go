package kernel

import (
	"fmt"
	"testing"
)

func TestRoutineKernelTeardownDoesNotPublishOrPersist(t *testing.T) {
	wakes := 0
	m := New(t.TempDir(), func() { wakes++ })
	if err := m.EnableLogPersistence(7); err != nil {
		t.Fatal(err)
	}
	for range 1000 {
		m.Log("[TUN] +0900 2026-12-12 20:00:00 ERROR [12345 1s] connection: connection download closed: close tcp 192.0.2.1:12345->192.0.2.2:443: endpoint not connected")
		m.Log("2026/12/12 20:00:00 [Warning] [123] proxy/http: failed to read response from ipv6.msftconnecttest.com > io: read/write on closed pipe")
	}
	_, rows, version := m.SnapshotSince(0, nil)
	if len(rows) != 0 || wakes != 0 || version != 0 {
		t.Fatalf("routine teardown published rows=%d wakes=%d version=%d", len(rows), wakes, version)
	}
	m.Close()
	saved, err := m.persistence.loadRecent()
	if err != nil || len(saved) != 0 {
		t.Fatalf("routine teardown reached disk: %d %v", len(saved), err)
	}
}

func TestUsefulNetworkFaultsAndApplicationActionsArePreserved(t *testing.T) {
	m := New(t.TempDir(), func() {})
	messages := []string{
		"[TUN] +0900 2026-12-12 20:00:00 ERROR [123 1s] connection: dial tcp 192.0.2.2:443: i/o timeout",
		"[TUN] +0900 2026-12-12 20:00:00 ERROR [123 1s] connection: connection download closed: unexpected EOF",
		"2026/12/12 20:00:00 [Warning] [123] proxy/http: failed to read response from ipv6.msftconnecttest.com > i/o timeout",
		"2026/12/12 20:00:00 [Error] tls: x509: certificate has expired",
		"订阅更新失败：远端返回 HTTP 503",
		"DNS 查询失败：no such host",
		"TUN 已关闭；系统网络已恢复",
	}
	for _, message := range messages {
		m.Log(message)
	}
	_, rows := m.Snapshot()
	if len(rows) != len(messages) {
		t.Fatalf("useful evidence lost: got %d want %d", len(rows), len(messages))
	}
}

func TestWarningBetweenMilestonesDoesNotInvalidateSnapshot(t *testing.T) {
	m := New(t.TempDir(), func() {})
	const message = "2026/12/12 20:00:00 [Warning] [123] proxy/http: unexpected EOF"
	for range 10 {
		m.Log(message)
	}
	_, previous, version := m.SnapshotSince(0, nil)
	for range 39 {
		m.Log(message)
	}
	_, next, gotVersion := m.SnapshotSince(version, previous)
	if gotVersion != version || &next[0] != &previous[0] || next[0].Count != 10 {
		t.Fatal("unpublished repeated warning rebuilt immutable snapshot")
	}
	m.Log(message)
	_, next, gotVersion = m.SnapshotSince(version, previous)
	if gotVersion == version || next[0].Count != 50 || previous[0].Count != 10 {
		t.Fatal("milestone did not publish an immutable current count")
	}
}

func BenchmarkRepeatedKernelWarningPoll(b *testing.B) {
	m := New(b.TempDir(), func() {})
	for i := range 100 {
		m.Log(fmt.Sprintf("retained operation %d", i))
	}
	m.Log("2026/12/12 20:00:00 [Warning] [123] proxy/http: unexpected EOF")
	_, rows, version := m.SnapshotSince(0, nil)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		m.Log("2026/12/12 20:00:00 [Warning] [123] proxy/http: unexpected EOF")
		_, rows, version = m.SnapshotSince(version, rows)
	}
}
