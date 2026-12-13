// Copyright 2023 The Ebitengine Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package graphics

import (
	"runtime"
	"sync"
)

// ManagedBytes is a managed byte slice.
// The internal byte alice are managed in a pool.
// ManagedBytes is useful when its lifetime is explicit, as the underlying byte slice can be reused for another ManagedBytes later.
// This can reduce allocations and GCs.
type ManagedBytes struct {
	bytes   []byte
	pool    *bytesPool
	cleanup runtime.Cleanup
}

// Len returns the length of the slice.
func (m *ManagedBytes) Len() int {
	return len(m.bytes)
}

// Read reads the byte slice's content to dst.
func (m *ManagedBytes) Read(dst []byte, from, to int) {
	copy(dst, m.bytes[from:to])
}

// Clone creates a new ManagedBytes with the same content.
func (m *ManagedBytes) Clone() *ManagedBytes {
	return NewManagedBytes(len(m.bytes), func(bs []byte) {
		copy(bs, m.bytes)
	})
}

// GetAndRelease returns the raw byte slice and a finalizer.
// A finalizer should be called when you can ensure that the slice is no longer used,
// e.g. when a graphics command using this slice is sent and executed.
//
// After GetAndRelease is called, the underlying byte slice is no longer available.
func (m *ManagedBytes) GetAndRelease() ([]byte, func()) {
	bs := m.bytes
	m.bytes = nil
	return bs, func() {
		m.pool.put(bs)
		m.cleanup.Stop()
	}
}

// Release releases the underlying byte slice.
//
// After Release is called, the underlying byte slice is no longer available.
func (m *ManagedBytes) Release() {
	m.pool.put(m.bytes)
	m.bytes = nil
	m.cleanup.Stop()
}

// NewManagedBytes returns a managed byte slice initialized by the given constructor f.
//
// The byte slice is not zero-cleared at the constructor.
func NewManagedBytes(size int, f func([]byte)) *ManagedBytes {
	bs := theBytesPool.get(size)
	f(bs.bytes)
	return bs
}

type bytesPool struct {
	pool     [][]byte
	capacity int

	m sync.Mutex
}

var theBytesPool bytesPool

// Rain uploads large wallpaper/atlas images once, then animates on the GPU.
// Retaining those startup transfer buffers (the upstream limit is 1 GiB)
// keeps them alive even when subsequent uploads are only a few glyph bytes.
// These bounds apply only after ownership is released, never to live uploads.
// The two original subscription shadows are 4 MiB and 3.754 MiB. Keep their
// transfers reusable across navigation; a 1 MiB per-buffer limit recreated
// those arrays on each visit. Larger startup wallpaper/atlas buffers still
// leave the pool after release.
const rainTransferPoolBytes = 8 << 20
const rainTransferPoolBufferBytes = 4 << 20

func (b *bytesPool) get(size int) *ManagedBytes {
	bs := b.getFromCache(size)
	if bs == nil {
		bs = make([]byte, size)
	}
	m := &ManagedBytes{
		bytes: bs,
		pool:  b,
	}
	m.cleanup = runtime.AddCleanup(m, func(bytes []byte) {
		b.put(bytes)
	}, m.bytes)
	return m
}

func (b *bytesPool) getFromCache(size int) []byte {
	b.m.Lock()
	defer b.m.Unlock()

	best := -1
	for i, bs := range b.pool {
		// A tiny glyph must not borrow a multi-megabyte wallpaper/shadow
		// transfer. That pins its backing allocation until submission and
		// forces the next large upload to allocate the same storage again.
		// Keep the existing pool/budgets, but reuse similarly sized buffers.
		if cap(bs) >= size && cap(bs) <= max(8<<10, size*2) && (best < 0 || cap(bs) < cap(b.pool[best])) {
			best = i
		}
	}
	if best >= 0 {
		i, bs := best, b.pool[best]
		copy(b.pool[i:], b.pool[i+1:])
		b.pool[len(b.pool)-1] = nil
		b.pool = b.pool[:len(b.pool)-1]
		b.capacity -= cap(bs)
		return bs[:size]
	}

	return nil
}

func (b *bytesPool) put(bs []byte) {
	if len(bs) == 0 || cap(bs) > rainTransferPoolBufferBytes {
		return
	}

	b.m.Lock()
	defer b.m.Unlock()

	b.pool = append(b.pool, bs)
	b.capacity += cap(bs)

	// Count retained backing allocations, including a large buffer returned
	// through a shorter view. Keep the original count and FIFO eviction policy
	// within Rain's byte budget. Compact and clear evicted slots: reslicing the front
	// alone leaves their byte arrays reachable through the backing allocation.
	var dropped int
	for len(b.pool)-dropped >= 32 || b.capacity > rainTransferPoolBytes {
		b.capacity -= cap(b.pool[dropped])
		dropped++
	}
	if dropped != 0 {
		remaining := copy(b.pool, b.pool[dropped:])
		clear(b.pool[remaining:])
		b.pool = b.pool[:remaining]
	}
}
