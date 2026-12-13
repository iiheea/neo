//go:build windows && amd64

package vulkan

import (
	"testing"
	"time"
)

func TestNativeTimingOptInAndBoundedSnapshot(t *testing.T) {
	t.Setenv("RAIN_VULKAN_TIMING", "")
	if newNativeCallTiming() != nil {
		t.Fatal("production enabled native timers")
	}
	t.Setenv("RAIN_VULKAN_TIMING", "1")
	timing := newNativeCallTiming()
	for i := 0; i < 200; i++ {
		timing.record("vkAllocateMemory", timing.start.Add(time.Duration(i)*time.Second), 9*time.Millisecond)
	}
	snapshot := timing.snapshot().(map[string]any)
	slow := snapshot["slow_calls"].([]nativeSlowCall)
	if len(slow) != 128 || slow[0].At != 72 || slow[127].At != 199 {
		t.Fatal("slow-call ring unbounded or out of order")
	}
	calls := snapshot["calls"].(map[string]nativeCallSummary)
	if calls["vkAllocateMemory"].Count != 200 || calls["vkAllocateMemory"].TotalMS != 1800 {
		t.Fatal("native totals incorrect")
	}
	delete(calls, "vkAllocateMemory")
	if len(timing.calls) != 1 {
		t.Fatal("snapshot exposes mutable live storage")
	}
}
