package rainui

import (
	"io"
	"sync"
)

const fontPageSize = 4096
const fontPageLimit = 128

type fontPage struct {
	bytes [fontPageSize]byte
	n     int
	used  uint64
}

// SFNT requests the same tiny cmap/metrics records repeatedly. Retain at most
// 512 KiB per open font instead of either rereading every record or retaining
// the entire Chinese TTC. Large table reads bypass this small-record cache.
type fontReader struct {
	source io.ReaderAt
	mu     sync.Mutex
	pages  map[int64]*fontPage
	clock  uint64
}

func (r *fontReader) ReadAt(dst []byte, off int64) (int, error) {
	if off < 0 || len(dst) > 4*fontPageSize {
		return r.source.ReadAt(dst, off)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.pages == nil {
		r.pages = make(map[int64]*fontPage)
	}
	n := 0
	for n < len(dst) {
		index, offset := off/fontPageSize, int(off%fontPageSize)
		p := r.pages[index]
		if p == nil {
			if len(r.pages) == fontPageLimit {
				var oldest int64
				var age uint64 = ^uint64(0)
				for key, page := range r.pages {
					if page.used < age {
						oldest, age = key, page.used
					}
				}
				p = r.pages[oldest]
				delete(r.pages, oldest)
			} else {
				p = &fontPage{}
			}
			var err error
			p.n, err = r.source.ReadAt(p.bytes[:], index*fontPageSize)
			if err != nil && err != io.EOF {
				return n, err
			}
			r.pages[index] = p
		}
		r.clock++
		p.used = r.clock
		if offset >= p.n {
			return n, io.EOF
		}
		copied := copy(dst[n:], p.bytes[offset:p.n])
		n += copied
		off += int64(copied)
	}
	return n, nil
}
