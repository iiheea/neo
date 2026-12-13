package rainui

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"
)

type countedReader struct {
	*bytes.Reader
	reads int
}

func (r *countedReader) ReadAt(dst []byte, off int64) (int, error) {
	r.reads++
	return r.Reader.ReadAt(dst, off)
}

func TestFontReaderPreservesBytesAndBoundsMemory(t *testing.T) {
	data := make([]byte, (fontPageLimit+5)*fontPageSize+27)
	for i := range data {
		data[i] = byte(i*31 + i/71)
	}
	source := &countedReader{Reader: bytes.NewReader(data)}
	r := &fontReader{source: source}
	for _, off := range []int64{0, 3, fontPageSize - 3, int64(len(data) - 40), int64(len(data) + 1)} {
		got, want := make([]byte, 53), make([]byte, 53)
		n, err := r.ReadAt(got, off)
		wn, we := source.Reader.ReadAt(want, off)
		if n != wn || err != we || !bytes.Equal(got, want) {
			t.Fatalf("read at %d differs: %d/%v, want %d/%v", off, n, err, wn, we)
		}
	}
	var dst [4]byte
	r.ReadAt(dst[:], 9)
	before := source.reads
	for range 200 {
		r.ReadAt(dst[:], 9)
	}
	if source.reads != before {
		t.Fatal("repeated metrics reread source")
	}
	for i := 0; i < fontPageLimit+5; i++ {
		if _, err := r.ReadAt(dst[:], int64(i*fontPageSize)); err != nil {
			t.Fatal(err)
		}
	}
	if len(r.pages) != fontPageLimit {
		t.Fatal("font page cache exceeded its limit")
	}
	if n, err := r.ReadAt(dst[:], int64(len(data))); n != 0 || err != io.EOF {
		t.Fatal("font EOF changed")
	}
	large := make([]byte, fontPageSize*5)
	if _, err := r.ReadAt(large, 0); err != nil || !bytes.Equal(large, data[:len(large)]) {
		t.Fatal("large table bypass changed data")
	}
}

func BenchmarkFontRecordReads(b *testing.B) {
	f, err := os.Open(filepath.Join(os.Getenv("WINDIR"), "Fonts", "msyh.ttc"))
	if err != nil {
		b.Fatal(err)
	}
	defer f.Close()
	for _, cached := range []bool{false, true} {
		name := "file"
		var reader io.ReaderAt = f
		if cached {
			name, reader = "bounded-cache", &fontReader{source: f}
		}
		b.Run(name, func(b *testing.B) {
			var dst [4]byte
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				reader.ReadAt(dst[:], int64(4096+(i%128)*4))
			}
		})
	}
}
