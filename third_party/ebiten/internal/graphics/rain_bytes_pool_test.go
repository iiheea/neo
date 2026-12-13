package graphics

import (
	"sync"
	"testing"
)

func TestRainBytePoolDoesNotRetainOversizedStartupTransfers(t *testing.T) {
	var pool bytesPool
	managed := pool.get(rainTransferPoolBufferBytes + 1)
	managed.bytes[0], managed.bytes[len(managed.bytes)-1] = 17, 91
	pixels, release := managed.GetAndRelease()
	if pixels[0] != 17 || pixels[len(pixels)-1] != 91 {
		t.Fatal("live transfer changed before release")
	}
	release()
	if pool.capacity != 0 || len(pool.pool) != 0 {
		t.Fatal("one-time large transfer stayed retained")
	}
	pool.put(pixels[:8])
	if pool.capacity != 0 {
		t.Fatal("short view hid an oversized backing allocation")
	}
}

func TestRainBytePoolBoundAndBestFitPreserveActiveBuffers(t *testing.T) {
	var pool bytesPool
	large, small := make([]byte, 128), make([]byte, 32)
	large[0], small[0] = 71, 92
	pool.put(large)
	pool.put(small)
	got := pool.getFromCache(16)
	if &got[0] != &small[0] || got[0] != 92 {
		t.Fatal("small request consumed a larger retained buffer")
	}
	for range 8 {
		pool.put(make([]byte, rainTransferPoolBufferBytes))
	}
	if pool.capacity > rainTransferPoolBytes {
		t.Fatal("retained transfer bytes exceed bound")
	}
	if got[0] != 92 {
		t.Fatal("pool eviction touched an owned buffer")
	}
	var retained int
	for i, slot := range pool.pool[:cap(pool.pool)] {
		if i >= len(pool.pool) && slot != nil {
			t.Fatal("evicted owner remained reachable")
		}
		if i < len(pool.pool) {
			retained += cap(slot)
		}
	}
	if retained != pool.capacity {
		t.Fatal("retained byte count drifted")
	}
}

func TestRainBytePoolCountsBackingCapacityAndReusesContents(t *testing.T) {
	var pool bytesPool
	large := make([]byte, 16, 8192)
	large[0], large[15] = 71, 92
	pool.put(large)
	if pool.capacity != cap(large) {
		t.Fatalf("retained %d, want backing capacity %d", pool.capacity, cap(large))
	}
	view := pool.getFromCache(4)
	if len(view) != 4 || &view[0] != &large[0] || view[0] != 71 || pool.capacity != 0 {
		t.Fatal("cached buffer was not reused with its original bytes and capacity accounting")
	}
	pool.put(view)
	if pool.capacity != 8192 {
		t.Fatal("a short reused view hid its backing allocation")
	}
	view = pool.getFromCache(16)
	if view[15] != 92 || pool.capacity != 0 {
		t.Fatal("reuse overwrote bytes outside an earlier short view")
	}
	for _, slot := range pool.pool[:cap(pool.pool)] {
		if slot != nil {
			t.Fatal("checked-out buffer is still retained by the pool backing slice")
		}
	}
}

func TestRainBytePoolEvictionClearsAllObsoleteOwners(t *testing.T) {
	var pool bytesPool
	first := make([]byte, 64)
	pool.put(first)
	for n := 1; n < 32; n++ {
		pool.put(make([]byte, 64+n))
	}
	if len(pool.pool) != 31 {
		t.Fatalf("original pool count limit changed: %d", len(pool.pool))
	}
	var retained int
	for i, slot := range pool.pool[:cap(pool.pool)] {
		if len(slot) > 0 && &slot[0] == &first[0] {
			t.Fatal("evicted buffer still reachable in the pool backing allocation")
		}
		if i >= len(pool.pool) && slot != nil {
			t.Fatal("unused backing slot retains an evicted buffer")
		}
		if i < len(pool.pool) {
			retained += cap(slot)
		}
	}
	if pool.capacity != retained {
		t.Fatalf("retained backing bytes %d, counted %d", retained, pool.capacity)
	}
	for pool.getFromCache(1) != nil {
	}
	if pool.capacity != 0 {
		t.Fatal("empty cache retains a capacity count")
	}
	for _, slot := range pool.pool[:cap(pool.pool)] {
		if slot != nil {
			t.Fatal("empty cache still retains a buffer")
		}
	}
}

func TestRainBytePoolConcurrentExplicitRelease(t *testing.T) {
	var pool bytesPool
	var workers sync.WaitGroup
	for worker := range 8 {
		workers.Go(func() {
			for n := range 128 {
				managed := pool.get(64 + worker + n%17)
				managed.bytes[0] = byte(worker)
				if n%2 == 0 {
					managed.Release()
				} else {
					pixels, release := managed.GetAndRelease()
					if pixels[0] != byte(worker) {
						t.Error("concurrent cache users overwrote an owned buffer")
					}
					release()
				}
			}
		})
	}
	workers.Wait()
	var retained int
	for _, slot := range pool.pool {
		retained += cap(slot)
	}
	if pool.capacity != retained || len(pool.pool) >= 32 {
		t.Fatal("concurrent release lost pool accounting or original bound")
	}
}

// Exercise the exact upload sizes of the original parent/card shadows. They
// are recreated on navigation to release inactive GPU textures. Bounding the
// free CPU pool must not also recreate their multi-megabyte storage every time.
func TestRainBytePoolReusesOriginalShadowTransfersAcrossNavigation(t *testing.T) {
	var pool bytesPool
	parent := pool.get(1024 * 1024 * 4)
	card := pool.get(992 * 992 * 4)
	parentBytes, cardBytes := &parent.bytes[0], &card.bytes[0]
	parent.Release()
	card.Release()
	for range 50 {
		parent = pool.get(1024 * 1024 * 4)
		card = pool.get(992 * 992 * 4)
		if &parent.bytes[0] != parentBytes || &card.bytes[0] != cardBytes {
			t.Fatal("navigation allocated another original-shadow transfer")
		}
		parent.Release()
		card.Release()
	}
	if pool.capacity != 4*(1024*1024+992*992) || pool.capacity > rainTransferPoolBytes {
		t.Fatal("original shadow transfers were not bounded and reusable")
	}
}
