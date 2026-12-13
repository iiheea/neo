package font

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"

	ot "github.com/go-text/typesetting/font/opentype"
	"github.com/go-text/typesetting/font/opentype/tables"
)

func systemVariableFont(t *testing.T) (*Font, tables.Gvar) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(os.Getenv("WINDIR"), "Fonts", "SegUIVar.ttf"))
	if os.IsNotExist(err) {
		t.Skip("Windows production variable font unavailable")
	}
	if err != nil {
		t.Fatal(err)
	}
	loader, err := ot.NewLoader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	f, err := NewFont(loader)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := loader.RawTable(ot.MustNewTag("gvar"))
	if err != nil {
		t.Fatal(err)
	}
	eager, _, err := tables.ParseGvar(raw)
	if err != nil {
		t.Fatal(err)
	}
	return f, eager
}

func TestLazyGvarMatchesEveryOriginalTupleAndReclaimedGlyph(t *testing.T) {
	f, table := systemVariableFont(t)
	eager, err := newGvar(table, f.glyf)
	if err != nil {
		t.Fatal(err)
	}
	if f.gvar.lazy == nil || len(f.gvar.lazy.entries) != 0 {
		t.Fatal("font construction expanded glyph variations")
	}
	// Two passes exceed both cache limits and force the first glyphs to be
	// decoded again. Compare original tuple headers, point numbers and deltas.
	for pass := 0; pass < 2; pass++ {
		for glyph, want := range eager.variations {
			got := f.gvar.lazy.get(gID(glyph))
			if len(got) != 0 || len(want) != 0 {
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("pass %d glyph %d differs from original parser", pass, glyph)
				}
			}
			if f.gvar.lazy.bytes > gvarCacheBytes || len(f.gvar.lazy.entries) > gvarCacheEntries {
				t.Fatal("glyph cache exceeded limit")
			}
		}
	}
}

func TestLazyGvarSharedFontConcurrentReaders(t *testing.T) {
	f, table := systemVariableFont(t)
	eager, err := newGvar(table, f.glyf)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 700; i++ {
				glyph := (i*17 + worker*29) % len(eager.variations)
				got, want := f.gvar.lazy.get(gID(glyph)), eager.variations[glyph]
				if (len(got) != 0 || len(want) != 0) && !reflect.DeepEqual(got, want) {
					t.Errorf("concurrent glyph %d changed", glyph)
					return
				}
			}
		}(worker)
	}
	wg.Wait()
	if f.gvar.lazy.bytes > gvarCacheBytes || len(f.gvar.lazy.entries) > gvarCacheEntries {
		t.Fatal("concurrent cache exceeded limit")
	}
}
