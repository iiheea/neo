package network

import (
	"encoding/binary"
	"errors"
	"io"
)

// The on-disk asset contains many countries. Locate CN with bounded header
// reads, then allocate exactly its existing protobuf payload. No persistent
// cache, second rule database, or change to matching semantics is introduced.
func chinaDNSRuleAt(r io.ReaderAt, size int64) (map[string]any, error) {
	if size < 0 || size > maxGeoSiteBytes {
		return nil, errors.New("geosite.dat 超过 64 MB")
	}
	scan := geoFileScanner{reader: r}
	for offset := int64(0); offset < size; {
		entry, err := scan.fieldAt(offset, size)
		if err != nil {
			return nil, err
		}
		offset = entry.next
		if entry.field != 1 || entry.wire != 2 {
			continue
		}
		for p := entry.start; p < entry.next; {
			field, err := scan.fieldAt(p, entry.next)
			if err != nil {
				return nil, err
			}
			p = field.next
			if field.field != 1 || field.wire != 2 {
				continue
			}
			// Match the byte parser's first country-code field, including case.
			if field.size == 2 {
				country, err := scan.headerAt(field.start, field.next)
				if err != nil {
					return nil, err
				}
				if (country[0] == 'C' || country[0] == 'c') && (country[1] == 'N' || country[1] == 'n') {
					data := make([]byte, int(entry.size))
					if _, err = r.ReadAt(data, entry.start); err != nil {
						return nil, err
					}
					return chinaGeoEntry(data)
				}
			}
			break
		}
	}
	return nil, errors.New("geosite.dat 缺少 CN 分类")
}

type geoFileField struct {
	field, wire       uint64
	start, size, next int64
}

type geoFileScanner struct {
	reader io.ReaderAt
	buffer [4096]byte
	start  int64
	used   int
}

func (s *geoFileScanner) headerAt(offset, end int64) ([]byte, error) {
	n := min(int64(20), end-offset) // At most two uint64 varints.
	if offset < 0 || n <= 0 {
		return nil, io.ErrUnexpectedEOF
	}
	if offset < s.start || offset+n > s.start+int64(s.used) {
		buffer := s.buffer[:min(int64(len(s.buffer)), end-offset)]
		got, err := s.reader.ReadAt(buffer, offset)
		if got != len(buffer) || err != nil {
			return nil, io.ErrUnexpectedEOF
		}
		s.start, s.used = offset, got
	}
	return s.buffer[offset-s.start : offset-s.start+n], nil
}

func (s *geoFileScanner) fieldAt(offset, end int64) (geoFileField, error) {
	bad := func() (geoFileField, error) { return geoFileField{}, errors.New("geosite.dat 格式损坏") }
	if offset < 0 || offset >= end {
		return bad()
	}
	buffer, err := s.headerAt(offset, end)
	if err != nil {
		return bad()
	}
	key, used := binary.Uvarint(buffer)
	if used <= 0 || key>>3 == 0 {
		return bad()
	}
	f := geoFileField{field: key >> 3, wire: key & 7, start: offset + int64(used)}
	switch f.wire {
	case 0:
		_, n := binary.Uvarint(buffer[used:])
		if n <= 0 {
			return bad()
		}
		f.next = f.start + int64(n)
		return f, nil
	case 1:
		f.size = 8
	case 2:
		size, n := binary.Uvarint(buffer[used:])
		if n <= 0 {
			return bad()
		}
		f.start += int64(n)
		if size > uint64(end-f.start) {
			return bad()
		}
		f.size = int64(size)
	case 5:
		f.size = 4
	default:
		return bad()
	}
	if f.size > end-f.start {
		return bad()
	}
	f.next = f.start + f.size
	return f, nil
}
