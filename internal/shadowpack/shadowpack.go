// Package shadowpack stores original premultiplied shadow pixels for direct
// upload. PNG decoding, transparent-bound scanning and color conversion happen
// at build time, with no change to runtime image bounds or GPU sampling.
package shadowpack

import (
	"compress/zlib"
	"encoding/binary"
	"fmt"
	"image"
	"io"
)

const magic = "RNSH0001"
const maxDimension = 4096

func valid(size image.Point, bounds image.Rectangle) bool {
	return size.X > 0 && size.Y > 0 && size.X <= maxDimension && size.Y <= maxDimension &&
		!bounds.Empty() && bounds.In(image.Rectangle{Max: size})
}

// Encode preserves the logical source origin, including its mipmap alignment.
func Encode(w io.Writer, size image.Point, pixels *image.RGBA) error {
	bounds := pixels.Bounds()
	if !valid(size, bounds) {
		return fmt.Errorf("invalid shadow geometry: %v in %v", bounds, size)
	}
	var header [32]byte
	copy(header[:], magic)
	for i, n := range [...]int{size.X, size.Y, bounds.Min.X, bounds.Min.Y, bounds.Max.X, bounds.Max.Y} {
		binary.LittleEndian.PutUint32(header[8+i*4:], uint32(n))
	}
	if _, err := w.Write(header[:]); err != nil {
		return err
	}
	z, err := zlib.NewWriterLevel(w, zlib.BestCompression)
	if err != nil {
		return err
	}
	for y := range bounds.Dy() {
		if _, err := z.Write(pixels.Pix[y*pixels.Stride : y*pixels.Stride+bounds.Dx()*4]); err != nil {
			_ = z.Close()
			return err
		}
	}
	return z.Close()
}

// Decoder writes exact premultiplied pixels directly into caller-owned storage.
// It retains the compressed reader, not a full decoded image or pixel cache.
type Decoder struct {
	size   image.Point
	bounds image.Rectangle
	z      io.ReadCloser
	read   bool
}

func NewDecoder(r io.Reader) (*Decoder, error) {
	var header [32]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return nil, err
	}
	if string(header[:8]) != magic {
		return nil, fmt.Errorf("invalid shadow pack header")
	}
	var values [6]int
	for i := range values {
		n := binary.LittleEndian.Uint32(header[8+i*4:])
		if n > maxDimension {
			return nil, fmt.Errorf("invalid shadow pack dimension")
		}
		values[i] = int(n)
	}
	size := image.Pt(values[0], values[1])
	bounds := image.Rect(values[2], values[3], values[4], values[5])
	if values[2] >= values[4] || values[3] >= values[5] || !valid(size, bounds) {
		return nil, fmt.Errorf("invalid shadow pack bounds")
	}
	z, err := zlib.NewReader(r)
	if err != nil {
		return nil, err
	}
	return &Decoder{size: size, bounds: bounds, z: z}, nil
}

func (d *Decoder) Size() image.Point       { return d.size }
func (d *Decoder) Bounds() image.Rectangle { return d.bounds }

// ReadPixels fills one complete tight RGBA buffer and verifies the original
// exact payload length and zlib checksum before any GPU command is queued.
func (d *Decoder) ReadPixels(pixels []byte) error {
	if d.z == nil || d.read {
		return fmt.Errorf("shadow pack decoder is closed or consumed")
	}
	if len(pixels) != 4*d.bounds.Dx()*d.bounds.Dy() {
		return fmt.Errorf("invalid shadow pixel destination length")
	}
	d.read = true
	if _, err := io.ReadFull(d.z, pixels); err != nil {
		return err
	}
	var extra [1]byte
	if n, err := d.z.Read(extra[:]); n != 0 || err != io.EOF {
		return fmt.Errorf("invalid shadow pack payload: count=%d error=%v", n, err)
	}
	return nil
}

func (d *Decoder) Close() error {
	if d.z == nil {
		return nil
	}
	err := d.z.Close()
	d.z = nil
	return err
}

// Decode is the allocating form for source verification and independent tools.
// Runtime uploads use Decoder.ReadPixels with their existing upload allocation.
func Decode(r io.Reader) (image.Point, *image.RGBA, error) {
	d, err := NewDecoder(r)
	if err != nil {
		return image.Point{}, nil, err
	}
	defer d.Close()
	pixels := image.NewRGBA(d.Bounds())
	if err := d.ReadPixels(pixels.Pix); err != nil {
		return image.Point{}, nil, err
	}
	return d.Size(), pixels, nil
}
