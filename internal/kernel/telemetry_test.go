package kernel

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func protoStat(name string, value uint64, omitZero bool) []byte {
	stat := append([]byte{10}, binary.AppendUvarint(nil, uint64(len(name)))...)
	stat = append(stat, []byte(name)...)
	if value != 0 || !omitZero {
		stat = append(stat, 16)
		stat = binary.AppendUvarint(stat, value)
	}
	out := append([]byte{10}, binary.AppendUvarint(nil, uint64(len(stat)))...)
	return append(out, stat...)
}
func testCounters(up, down uint64) []byte {
	return append(protoStat("outbound>>>proxy>>>traffic>>>uplink", up, true), protoStat("outbound>>>proxy>>>traffic>>>downlink", down, true)...)
}
func TestStatsReadOnlyHTTP2AndProtocolBounds(t *testing.T) {
	p := new(http.Protocols)
	p.SetUnencryptedHTTP2(true)
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.ProtoMajor != 2 || !bytes.Equal(body, make([]byte, 5)) || r.Header.Get("TE") != "trailers" {
			t.Error("not a read-only HTTP2 request")
		}
		w.Header().Set("Content-Type", "application/grpc")
		w.Header().Set("Trailer", "Grpc-Status")
		data := testCounters(1234, 0)
		frame := make([]byte, 5)
		binary.BigEndian.PutUint32(frame[1:], uint32(len(data)))
		w.Write(append(frame, data...))
		w.Header().Set("Grpc-Status", "0")
	}))
	s.Config.Protocols = p
	s.Start()
	defer s.Close()
	c := newStatsClient(s.Listener.Addr().(*net.TCPAddr).Port)
	defer c.Close()
	for range 2 {
		v, err := c.Query(context.Background())
		if err != nil || v != (Counters{1234, 0}) {
			t.Fatalf("zero or cumulative value lost: %+v %v", v, err)
		}
	}
	for _, b := range [][]byte{nil, {10, 255}, {0}, {11}, {10, 1, 0}, append(testCounters(1, 2), protoStat("outbound>>>proxy>>>traffic>>>uplink", 3, false)...), testCounters(^uint64(0), 1), protoStat("outbound>>>proxy>>>traffic>>>uplink", 0, true)} {
		if _, err := parseCounters(b); err == nil {
			t.Errorf("accepted malformed/incomplete counters %x", b)
		}
	}
}

func TestStatsRejectsFailureCompressedTruncatedAndCancelledResponses(t *testing.T) {
	for _, kind := range []string{"status", "compressed", "truncated", "missing-status", "oversize", "cancel"} {
		t.Run(kind, func(t *testing.T) {
			p := new(http.Protocols)
			p.SetUnencryptedHTTP2(true)
			s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if kind == "cancel" {
					<-r.Context().Done()
					return
				}
				w.Header().Set("Content-Type", "application/grpc")
				if kind != "missing-status" {
					w.Header().Set("Trailer", "Grpc-Status")
				}
				frame := make([]byte, 5)
				data := testCounters(1, 2)
				binary.BigEndian.PutUint32(frame[1:], uint32(len(data)))
				if kind == "compressed" {
					frame[0] = 1
				}
				if kind == "truncated" {
					data = data[:len(data)-1]
				}
				if kind == "oversize" {
					w.Write(make([]byte, (8<<20)+1))
				} else {
					w.Write(append(frame, data...))
				}
				status := "0"
				if kind == "status" {
					status = "13"
				}
				if kind != "missing-status" {
					w.Header().Set("Grpc-Status", status)
				}
			}))
			s.Config.Protocols = p
			s.Start()
			defer s.Close()
			client := newStatsClient(s.Listener.Addr().(*net.TCPAddr).Port)
			defer client.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			defer cancel()
			if _, err := client.Query(ctx); err == nil {
				t.Fatal("accepted invalid response")
			}
		})
	}
}
func TestTrafficBaselineRegressionGapAndBounds(t *testing.T) {
	var b trafficBuffer
	at := time.Now()
	if up, down, _ := b.sample(at, Counters{100, 200}); up != 0 || down != 0 || len(b.view.Points) != 0 || b.view.RateKnown {
		t.Fatal("first sample fabricated usage")
	}
	up, down, _ := b.sample(at.Add(2*time.Second), Counters{300, 600})
	if up != 200 || down != 400 || b.view.Up != 100 || b.view.Down != 200 {
		t.Fatal("not real elapsed time")
	}
	if _, _, ok := b.sample(at.Add(time.Second), Counters{1000, 1000}); ok {
		t.Fatal("accepted reordered sample")
	}
	old := b.view.Points
	up, down, _ = b.sample(at.Add(3*time.Second), Counters{1, 1})
	if up != 0 || down != 0 || b.view.RateKnown || len(b.view.Points) != 1 {
		t.Fatal("counter reset spike")
	}
	up, down, _ = b.sample(at.Add(20*time.Second), Counters{51, 71})
	if up != 50 || down != 70 || b.view.Up != 0 || b.view.RateKnown || len(b.view.Points) != 1 {
		t.Fatal("gap duplicated/lost usage or fabricated rate")
	}
	if len(old) != 1 || old[0].Up != 100 {
		t.Fatal("mutated published sample")
	}
	for i := range 1000 {
		b.sample(at.Add(21*time.Second+time.Duration(i)*time.Millisecond), Counters{1000 + uint64(i), 2000 + uint64(i)})
	}
	if len(b.view.Points) > 256 {
		t.Fatal("unbounded curve")
	}
}
func TestUsageAtomicReloadCoalescingAndCorruptPreservation(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	at := time.Date(now.Year(), now.Month(), now.Day(), 23, 59, 59, 0, time.Local)
	u := loadUsage(dir, nil)
	u.add(at, 12, 34)
	if err := u.save(dir, true); err != nil {
		t.Fatal(err)
	}
	u.add(at.Add(2*time.Second), 56, 78)
	if err := u.save(dir, false); err != nil {
		t.Fatal(err)
	}
	if len(loadUsage(dir, nil).days) != 1 {
		t.Fatal("did not coalesce disk writes")
	}
	if err := u.save(dir, true); err != nil {
		t.Fatal(err)
	}
	v := loadUsage(dir, nil)
	if len(v.days) != 2 || v.days[0].Upload != 12 || v.days[1].Download != 78 {
		t.Fatalf("lost cross-day bytes %+v", v)
	}
	v.add(at.AddDate(0, 0, 61), 1, 1)
	if len(v.days) != 1 {
		t.Fatal("old usage retained without bound")
	}
	path := filepath.Join(dir, "usage.json")
	os.WriteFile(path, []byte("broken"), 0600)
	u = loadUsage(dir, nil)
	u.add(at, 1, 1)
	if err := u.save(dir, true); err == nil {
		t.Fatal("silently overwrote corruption")
	}
	data, _ := os.ReadFile(path)
	if string(data) != "broken" {
		t.Fatal("lost corrupt evidence")
	}
}
func TestLogSnapshotReusesUnchangedIdentity(t *testing.T) {
	m := New(t.TempDir(), func() {})
	m.Log("first")
	_, a, v := m.SnapshotSince(0, nil)
	_, b, _ := m.SnapshotSince(v, a)
	if &a[0] != &b[0] {
		t.Fatal("unchanged log copied")
	}
	m.Log("second")
	_, c, _ := m.SnapshotSince(v, a)
	if len(a) != 1 || len(c) != 2 || a[0].Text != "first" {
		t.Fatal("published log mutated")
	}
}

func TestKernelLogIsBoundedAndUnchangedSnapshotDoesNotCopy(t *testing.T) {
	m := New(t.TempDir(), func() {})
	for range 250 {
		m.Log("bounded kernel event")
	}
	_, rows, version := m.SnapshotSince(0, nil)
	if len(rows) != 120 || rows[0].ID != 131 || rows[119].ID != 250 {
		t.Fatalf("log not bounded: %d", len(rows))
	}
	_, same, _ := m.SnapshotSince(version, rows)
	if &same[0] != &rows[0] {
		t.Fatal("unchanged bounded log rebuilt")
	}
	m.ClearLogs()
	_, empty, next := m.SnapshotSince(version, rows)
	if len(empty) != 0 || next <= version {
		t.Fatal("clear did not update version")
	}
}
