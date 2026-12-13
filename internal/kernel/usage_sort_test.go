package kernel

import (
	"fmt"
	"math"
	"math/rand"
	"os"
	"rain/internal/model"
	"slices"
	"sort"
	"testing"
	"time"
)

func TestUsageCanReplaceInUserConfigDirectory(t *testing.T) {
	base, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp(base, "rain-usage-replace-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)

	at := time.Date(2026, 12, 9, 12, 0, 0, 0, time.Local)
	var ledger usageLedger
	ledger.add(at, 10, 20)
	if err = ledger.save(dir, true); err != nil {
		t.Fatalf("initial usage save: %v", err)
	}
	ledger.add(at, 3, 7)
	if err = ledger.save(dir, true); err != nil {
		t.Fatalf("usage replacement: %v", err)
	}
	got := loadUsage(dir, nil)
	if got.readError != nil {
		t.Fatal(got.readError)
	}
	if len(got.days) != 1 || got.days[0].Upload != 13 || got.days[0].Download != 27 {
		t.Fatalf("replacement did not persist latest usage: %+v", got.days)
	}
}

func referenceUsageAdd(u *usageLedger, at time.Time, up, down uint64) bool {
	if up == 0 && down == 0 {
		return false
	}
	date, cutoff := at.Format("2006-01-02"), at.AddDate(0, 0, -59).Format("2006-01-02")
	next := make([]model.DailyUsage, 0, min(60, len(u.days)+1))
	found := false
	for _, d := range u.days {
		if d.Date < cutoff {
			continue
		}
		if d.Date == date {
			d.Upload, d.Download, found = satAdd(d.Upload, up), satAdd(d.Download, down), true
		}
		next = append(next, d)
	}
	if !found {
		next = append(next, model.DailyUsage{Date: date, Upload: up, Download: down})
	}
	sort.Slice(next, func(i, j int) bool { return next[i].Date < next[j].Date })
	u.days, u.dirty = next, true
	return true
}

func TestUsageSortPreservesAllAccountingAndSnapshots(t *testing.T) {
	rng := rand.New(rand.NewSource(91))
	base := time.Date(2026, 12, 7, 23, 59, 50, 0, time.FixedZone("test", -5*3600))
	var actual, expected usageLedger
	for i := range 60 {
		d := model.DailyUsage{Date: base.AddDate(0, 0, -i).Format("2006-01-02"), Upload: uint64(i), Download: uint64(i * 3)}
		actual.days = append(actual.days, d)
	}
	actual.days[0].Upload = math.MaxUint64 - 1
	expected.days = slices.Clone(actual.days)
	var snapshots, contents [][]model.DailyUsage
	for i := range 450 {
		at := base.AddDate(0, 0, rng.Intn(70)-2)
		up, down := uint64(rng.Intn(500)), uint64(rng.Intn(2000))
		if i%19 == 0 {
			up, down = 0, 0
		}
		got, want := actual.add(at, up, down), referenceUsageAdd(&expected, at, up, down)
		if got != want || actual.dirty != expected.dirty || !slices.Equal(actual.days, expected.days) {
			t.Fatalf("accounting diverged at %d", i)
		}
		if i%7 == 0 {
			snapshots = append(snapshots, actual.days)
			contents = append(contents, slices.Clone(actual.days))
		}
	}
	for i := range snapshots {
		if !slices.Equal(snapshots[i], contents[i]) {
			t.Fatalf("published snapshot %d changed", i)
		}
	}
}

var usageSortSink []model.DailyUsage

func TestUsageSortExplicitBoundaries(t *testing.T) {
	at := time.Date(2026, 12, 7, 23, 59, 59, 0, time.FixedZone("test", -5*3600))
	u := usageLedger{days: []model.DailyUsage{
		{Date: at.Format("2006-01-02"), Upload: math.MaxUint64 - 1},
		{Date: at.AddDate(0, 0, -60).Format("2006-01-02"), Upload: 25},
		{Date: at.AddDate(0, 0, -59).Format("2006-01-02"), Upload: 30},
	}}
	old, snapshot := u.days, slices.Clone(u.days)
	if !u.add(at, 3, 6) || len(u.days) != 2 || u.days[1].Upload != math.MaxUint64 || u.days[1].Download != 6 {
		t.Fatal("saturation, cutoff or sorted order changed")
	}
	if !slices.Equal(old, snapshot) {
		t.Fatal("old published array changed")
	}
	before := u.days
	u.dirty = false
	if u.add(at, 0, 0) || u.dirty || &u.days[0] != &before[0] {
		t.Fatal("zero increment rebuilt the ledger")
	}
	if !u.add(at.Add(2*time.Second), 4, 5) || len(u.days) != 2 || u.days[0].Date != at.Format("2006-01-02") || u.days[1].Date != at.Add(2*time.Second).Format("2006-01-02") {
		t.Fatal("midnight rollover or retention boundary changed")
	}
}

func BenchmarkUsageSortAdd(b *testing.B) {
	at := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	for _, count := range []int{1, 7, 60} {
		for _, reverse := range []bool{false, true} {
			b.Run(fmt.Sprintf("days-%d/reversed-%v", count, reverse), func(b *testing.B) {
				days := make([]model.DailyUsage, count)
				for i := range days {
					days[i] = model.DailyUsage{Date: at.AddDate(0, 0, -count+1+i).Format("2006-01-02"), Upload: uint64(i)}
				}
				if reverse {
					slices.Reverse(days)
				}
				b.ReportAllocs()
				b.ResetTimer()
				for range b.N {
					ledger := usageLedger{days: days}
					ledger.add(at, 13, 51)
					usageSortSink = ledger.days
				}
			})
		}
	}
}
