// SPDX-License-Identifier: Unlicense OR BSD-3-Clause

package tables

import (
	"encoding/binary"
	"fmt"
)

// GvarIndex keeps compressed glyph records separate from the generated eager
// table structure. Regenerating xvar_gen.go does not erase this storage path.
type GvarIndex struct {
	axisCount        uint16
	sharedTupleCount uint16
	SharedTuples
	glyphCount                    uint16
	flags                         uint16
	glyphVariationDataArrayOffset Offset32
	glyphVariationDataOffsets     []uint32
	lazyData                      []byte
}

func (gv *GvarIndex) parseOffsets(src []byte) error {
	var err error
	gv.glyphVariationDataOffsets, err = ParseLoca(src, int(gv.glyphCount), gv.flags&1 != 0)
	return err
}

// ParseGvarIndex validates the same table envelope as ParseGvar, but retains
// compressed glyph records instead of expanding every glyph at font startup.
// Individual records use the existing generated parser when first requested.
func ParseGvarIndex(src []byte) (GvarIndex, error) {
	var gv GvarIndex
	if len(src) < 20 {
		return gv, fmt.Errorf("reading Gvar: EOF in header")
	}
	gv.axisCount = binary.BigEndian.Uint16(src[4:])
	gv.sharedTupleCount = binary.BigEndian.Uint16(src[6:])
	sharedOffset := uint64(binary.BigEndian.Uint32(src[8:]))
	gv.glyphCount = binary.BigEndian.Uint16(src[12:])
	gv.flags = binary.BigEndian.Uint16(src[14:])
	gv.glyphVariationDataArrayOffset = Offset32(binary.BigEndian.Uint32(src[16:]))
	if sharedOffset != 0 {
		if sharedOffset > uint64(len(src)) {
			return gv, fmt.Errorf("reading Gvar: invalid shared tuple offset")
		}
		var err error
		gv.SharedTuples, _, err = ParseSharedTuples(src[sharedOffset:], int(gv.sharedTupleCount), int(gv.axisCount))
		if err != nil {
			return gv, err
		}
	}
	if err := gv.parseOffsets(src[20:]); err != nil {
		return gv, err
	}
	var previous uint32
	for _, offset := range gv.glyphVariationDataOffsets {
		if offset < previous || uint64(gv.glyphVariationDataArrayOffset)+uint64(offset) > uint64(len(src)) {
			return gv, fmt.Errorf("reading Gvar: invalid glyph variation offset")
		}
		previous = offset
	}
	gv.lazyData = src
	return gv, nil
}

// GlyphCount reports the number of compressed glyph records in the index.
func (gv *GvarIndex) GlyphCount() int { return int(gv.glyphCount) }

// GlyphVariationData decodes one record with the original generated parser.
func (gv *GvarIndex) GlyphVariationData(glyph int) (GlyphVariationData, error) {
	if glyph < 0 || glyph >= int(gv.glyphCount) {
		return GlyphVariationData{}, fmt.Errorf("Gvar glyph out of bounds")
	}
	start := uint64(gv.glyphVariationDataArrayOffset) + uint64(gv.glyphVariationDataOffsets[glyph])
	end := uint64(gv.glyphVariationDataArrayOffset) + uint64(gv.glyphVariationDataOffsets[glyph+1])
	if start == end {
		return GlyphVariationData{}, nil
	}
	if start > end || end > uint64(len(gv.lazyData)) {
		return GlyphVariationData{}, fmt.Errorf("Gvar glyph data out of bounds")
	}
	vs, _, err := ParseGlyphVariationData(gv.lazyData[start:end], int(gv.axisCount))
	return vs, err
}
