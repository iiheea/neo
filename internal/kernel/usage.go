package kernel

// UsageTracker.cs: first counter is a baseline, regressions don't double count,
// positive deltas survive long sample gaps, disk writes coalesce to 30 seconds.
import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"time"

	"rain/internal/model"
	"rain/internal/store"
)

type usageLedger struct {
	days      []model.DailyUsage
	dirty     bool
	lastSave  time.Time
	readError error
}

func loadUsage(dir string, fallback []model.DailyUsage) usageLedger {
	u := usageLedger{days: append([]model.DailyUsage(nil), fallback...)}
	f, err := os.Open(filepath.Join(dir, "usage.json"))
	if errors.Is(err, os.ErrNotExist) {
		return u
	}
	if err != nil {
		u.readError = err
		return u
	}
	defer f.Close()
	var stored struct {
		Version int
		Days    []model.DailyUsage
	}
	b, err := io.ReadAll(io.LimitReader(f, 128<<10+1))
	if err == nil && len(b) > 128<<10 {
		err = errors.New("用量文件过大")
	}
	if err == nil {
		err = json.Unmarshal(b, &stored)
	}
	if err == nil && (stored.Version != 1 || len(stored.Days) > 3660) {
		err = errors.New("用量文件版本或记录数无效")
	}
	seen := map[string]bool{}
	if err == nil {
		for _, d := range stored.Days {
			if _, e := time.Parse("2006-01-02", d.Date); e != nil || seen[d.Date] {
				err = errors.New("用量日期无效或重复")
				break
			}
			seen[d.Date] = true
		}
	}
	if err != nil {
		u.readError = err
		return u
	}
	u.days = stored.Days
	cutoff := time.Now().AddDate(0, 0, -59).Format("2006-01-02")
	retained := make([]model.DailyUsage, 0, len(u.days))
	for _, d := range u.days {
		if d.Date >= cutoff {
			retained = append(retained, d)
		}
	}
	if len(retained) != len(u.days) {
		u.dirty = true
	}
	u.days = retained
	return u
}
func satAdd(a, b uint64) uint64 {
	if math.MaxUint64-a < b {
		return math.MaxUint64
	}
	return a + b
}
func (u *usageLedger) add(at time.Time, up, down uint64) bool {
	if up == 0 && down == 0 {
		return false
	}
	date := at.Format("2006-01-02")
	cutoff := at.AddDate(0, 0, -59).Format("2006-01-02")
	next := make([]model.DailyUsage, 0, min(60, len(u.days)+1))
	found := false
	for _, d := range u.days {
		if d.Date < cutoff {
			continue
		}
		if d.Date == date {
			d.Upload = satAdd(d.Upload, up)
			d.Download = satAdd(d.Download, down)
			found = true
		}
		next = append(next, d)
	}
	if !found {
		next = append(next, model.DailyUsage{Date: date, Upload: up, Download: down})
	}
	slices.SortFunc(next, func(a, b model.DailyUsage) int { return cmp.Compare(a.Date, b.Date) })
	u.days = next
	u.dirty = true
	return true
}
func (u *usageLedger) save(dir string, force bool) error {
	if !u.dirty || (!force && time.Since(u.lastSave) < 30*time.Second) {
		return nil
	}
	u.lastSave = time.Now()
	if u.readError != nil {
		return fmt.Errorf("用量原文件读取失败，已保留：%w", u.readError)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	b, err := json.Marshal(struct {
		Version int
		Days    []model.DailyUsage
	}{1, u.days})
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".usage-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	ce := f.Close()
	if err == nil {
		err = ce
	}
	if err == nil {
		err = store.ReplaceFile(f.Name(), filepath.Join(dir, "usage.json"))
	}
	if err == nil {
		u.dirty = false
	}
	return err
}
