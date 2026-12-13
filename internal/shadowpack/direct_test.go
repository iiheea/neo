package shadowpack

import (
	"bytes"
	"compress/zlib"
	"image"
	"io"
	"testing"
)

func TestDirectDecodeOwnsNoPixelStorage(t *testing.T) {
	bounds := image.Rect(16, 32, 48, 64)
	want := image.NewRGBA(bounds)
	for i := range want.Pix {
		want.Pix[i] = byte(i*29 + 7)
	}
	var pack bytes.Buffer
	if err := Encode(&pack, image.Pt(80, 80), want); err != nil {
		t.Fatal(err)
	}
	d, err := NewDecoder(bytes.NewReader(pack.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if d.Size() != image.Pt(80, 80) || d.Bounds() != bounds {
		t.Fatal("direct decoder changed image geometry")
	}
	if err := d.ReadPixels(make([]byte, len(want.Pix)-1)); err == nil {
		t.Fatal("short destination accepted")
	}
	actual := bytes.Repeat([]byte{0xff}, len(want.Pix))
	if err := d.ReadPixels(actual); err != nil || !bytes.Equal(actual, want.Pix) {
		t.Fatalf("direct pixel output changed: %v", err)
	}
	if err := d.ReadPixels(actual); err == nil {
		t.Fatal("consumed decoder accepted another read")
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	if err := d.ReadPixels(actual); err == nil {
		t.Fatal("closed decoder accepted another read")
	}
}

func TestDirectDecodeRejectsCorruptOrExtraPixels(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	var pack bytes.Buffer
	if err := Encode(&pack, image.Pt(16, 16), img); err != nil {
		t.Fatal(err)
	}
	extra := bytes.NewBuffer(bytes.Clone(pack.Bytes()[:32]))
	z := zlib.NewWriter(extra)
	if _, err := z.Write(append(bytes.Clone(img.Pix), 1)); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	checksum := bytes.Clone(pack.Bytes())
	checksum[len(checksum)-1] ^= 1
	for _, data := range [][]byte{pack.Bytes()[:len(pack.Bytes())-5], checksum, extra.Bytes()} {
		d, err := NewDecoder(bytes.NewReader(data))
		if err != nil {
			continue
		}
		err = d.ReadPixels(make([]byte, len(img.Pix)))
		d.Close()
		if err == nil || err == io.EOF {
			t.Fatalf("invalid payload accepted: %v", err)
		}
	}
}
