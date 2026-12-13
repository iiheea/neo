package tables

import (
	"encoding/binary"
	"testing"
)

func TestGvarIndexRejectsTruncatedAndOverflowingOffsets(t *testing.T) {
	for n := 0; n < 20; n++ {
		if _, err := ParseGvarIndex(make([]byte, n)); err == nil {
			t.Fatalf("accepted header length %d", n)
		}
	}
	// Two glyphs, 32-bit offsets. Widen before addition: startArray+offset
	// must not wrap to an apparently valid small address.
	valid := make([]byte, 32)
	binary.BigEndian.PutUint16(valid[0:], 1)
	binary.BigEndian.PutUint16(valid[12:], 2)
	binary.BigEndian.PutUint16(valid[14:], 1)
	binary.BigEndian.PutUint32(valid[16:], 32)
	index, err := ParseGvarIndex(valid)
	if err != nil {
		t.Fatal(err)
	}
	if index.GlyphCount() != 2 {
		t.Fatal("wrong indexed glyph count")
	}
	if _, err = index.GlyphVariationData(-1); err == nil {
		t.Fatal("accepted negative glyph")
	}
	if _, err = index.GlyphVariationData(2); err == nil {
		t.Fatal("accepted glyph beyond end")
	}
	for _, at := range []int{8, 16, 20, 24, 28} {
		data := append([]byte(nil), valid...)
		binary.BigEndian.PutUint32(data[at:], 0xfffffff0)
		if _, err = ParseGvarIndex(data); err == nil {
			t.Fatalf("accepted invalid offset at %d", at)
		}
	}
}
