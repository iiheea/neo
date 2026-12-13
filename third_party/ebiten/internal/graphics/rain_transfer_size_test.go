package graphics

import "testing"

// Tiny font uploads between page visits must not take ownership of the two
// multi-megabyte shadow buffers and force their next upload to allocate again.
func TestRainShadowTransfersRemainReusableAfterTinyGlyphUploads(t *testing.T) {
	var pool bytesPool
	parent := pool.get(1024 * 1024 * 4)
	card := pool.get(992 * 992 * 4)
	parentBytes, cardBytes := &parent.bytes[0], &card.bytes[0]
	parent.Release()
	card.Release()
	for range 50 {
		glyph := pool.get(1024)
		if cap(glyph.bytes) > 8192 {
			glyph.Release()
			t.Fatal("a 1 KiB glyph checked out a multi-megabyte upload buffer")
		}
		parent, card = pool.get(1024*1024*4), pool.get(992*992*4)
		if &parent.bytes[0] != parentBytes || &card.bytes[0] != cardBytes {
			t.Fatal("navigation recreated a shadow transfer while a tiny glyph was alive")
		}
		glyph.Release()
		parent.Release()
		card.Release()
	}
}

func BenchmarkRainInterleavedShadowAndGlyphTransfers(b *testing.B) {
	var pool bytesPool
	parent, card := pool.get(1024*1024*4), pool.get(992*992*4)
	parent.Release()
	card.Release()
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		glyph := pool.get(1024)
		parent, card = pool.get(1024*1024*4), pool.get(992*992*4)
		glyph.Release()
		parent.Release()
		card.Release()
	}
}
