package shadowpack

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"testing"
)

func TestRoundTripAndRejectCorruptPayload(t *testing.T) {
	img := image.NewRGBA(image.Rect(16, 32, 48, 64))
	img.SetRGBA(20, 40, color.RGBA{R: 31, G: 23, B: 15, A: 63})
	var out bytes.Buffer
	if err := Encode(&out, image.Pt(80, 80), img); err != nil {
		t.Fatal(err)
	}
	data := out.Bytes()
	size, actual, err := Decode(bytes.NewReader(data))
	if err != nil || size != image.Pt(80, 80) || actual.Bounds() != img.Bounds() || !bytes.Equal(img.Pix, actual.Pix) {
		t.Fatalf("roundtrip: %v", err)
	}
	for _, tc := range []struct {
		name string
		edit func([]byte) []byte
	}{
		{"truncated header", func(d []byte) []byte { return d[:12] }},
		{"truncated pixels", func(d []byte) []byte { return d[:len(d)-6] }},
		{"invalid magic", func(d []byte) []byte { d[0] = '?'; return d }},
		{"oversized image", func(d []byte) []byte { binary.LittleEndian.PutUint32(d[8:], 0xffffffff); return d }},
		{"reversed bounds", func(d []byte) []byte { binary.LittleEndian.PutUint32(d[16:], 64); return d }},
		{"checksum", func(d []byte) []byte { d[len(d)-1] ^= 1; return d }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := Decode(bytes.NewReader(tc.edit(bytes.Clone(data)))); err == nil {
				t.Fatal("invalid pack accepted")
			}
		})
	}
}
