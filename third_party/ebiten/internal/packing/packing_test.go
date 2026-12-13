package packing

import "testing"

func TestAllocatedAreaTracksLiveNodes(t *testing.T) {
	p := NewPage(16, 16, 64, 1)
	if got := p.AllocatedArea(); got != 0 {
		t.Fatalf("empty page area = %d, want 0", got)
	}
	first := p.Alloc(5, 6)
	second := p.Alloc(4, 3)
	if got, want := p.AllocatedArea(), int64(5*6+4*3); got != want {
		t.Fatalf("allocated area = %d, want %d", got, want)
	}
	p.Free(first)
	if got, want := p.AllocatedArea(), int64(4*3); got != want {
		t.Fatalf("area after freeing first node = %d, want %d", got, want)
	}
	p.Free(second)
	if got := p.AllocatedArea(); got != 0 || !p.IsEmpty() {
		t.Fatalf("freed page area = %d, empty = %t; want 0 and true", got, p.IsEmpty())
	}
}
