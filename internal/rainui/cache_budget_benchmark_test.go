package rainui

import (
	"strconv"
	"testing"
)

// Empty metal owners isolate eviction bookkeeping from image allocation.
// Cover a normal single-entry eviction and a large stale set after navigation.
func BenchmarkImageCacheBudgetEviction(b *testing.B) {
	for _, count := range []int{9, 1025} {
		b.Run(strconv.Itoa(count), func(b *testing.B) {
			g := &Game{cacheFrameStart: 2000, metalBufferCache: map[[2]int]*metalBuffers{}}
			owners := make([]metalBuffers, count)
			for i := range owners {
				owners[i].used = uint64(i + 1)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				for i := range owners {
					g.metalBufferCache[[2]int{i, 0}] = &owners[i]
				}
				g.cacheBudgetDirty = true
				g.trimImageCaches()
			}
		})
	}
}
