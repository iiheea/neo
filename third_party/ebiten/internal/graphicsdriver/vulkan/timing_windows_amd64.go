//go:build windows && amd64

package vulkan

import (
	"os"
	"sync"
	"time"
)

// Explicit diagnostic only. Normal rendering has neither clock reads nor
// records; bounded slow-call records never contain shader or account data.
type nativeCallTiming struct {
	mu          sync.Mutex
	start       time.Time
	calls       map[string]nativeCallSummary
	slow        [128]nativeSlowCall
	next, count int
}

type nativeCallSummary struct {
	Count          uint64
	TotalMS, MaxMS float64
}

type nativeSlowCall struct {
	Name   string
	At, MS float64
}

func newNativeCallTiming() *nativeCallTiming {
	if os.Getenv("RAIN_VULKAN_TIMING") != "1" {
		return nil
	}
	return &nativeCallTiming{start: time.Now(), calls: map[string]nativeCallSummary{}}
}

func (t *nativeCallTiming) finish(name string, start time.Time) {
	t.record(name, start, time.Since(start))
}

func (t *nativeCallTiming) record(name string, start time.Time, elapsed time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	ms := float64(elapsed) / float64(time.Millisecond)
	r := t.calls[name]
	r.Count++
	r.TotalMS += ms
	r.MaxMS = max(r.MaxMS, ms)
	t.calls[name] = r
	if elapsed >= 8*time.Millisecond {
		t.slow[t.next] = nativeSlowCall{name, start.Sub(t.start).Seconds(), ms}
		t.next = (t.next + 1) % len(t.slow)
		t.count = min(t.count+1, len(t.slow))
	}
}

func (t *nativeCallTiming) snapshot() any {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	calls := make(map[string]nativeCallSummary, len(t.calls))
	for name, value := range t.calls {
		calls[name] = value
	}
	slow := make([]nativeSlowCall, t.count)
	for i := range slow {
		slow[i] = t.slow[(t.next-t.count+len(t.slow)+i)%len(t.slow)]
	}
	return map[string]any{"calls": calls, "slow_calls": slow, "slow_threshold_ms": 8, "scope": "Opt-in native call durations; diagnostic overhead is included"}
}
