# Local typesetting correction

Source: github.com/go-text/typesetting v0.3.5, module checksum
`h1:XZPUooClHY0Vf/rFyUyuPRNEkawARaFzLMQcXLSEyPk=`.

The runtime Go sources and upstream LICENSE are retained here. Upstream
test fixtures/fonts are omitted. This does not distribute Windows fonts.

Local change: `shaping/shaping.go` assigns `font.XScale` from the original
26.6 `input.Size`, instead of rounding the pixel size upward first. The
scale already uses 6 fractional bits; the existing output conversion is
retained. This preserves 10.5px, 11.5px and 12.5px CSS sizes for the same
native glyph cache and rendering path. No rasterization quality reduction,
additional renderer, animation change, or frame-rate limit is introduced.

Verify through Rain's independently measured original DOM fixtures and
fractional font size tests, then run the full geometry/GPU checks. This
file is not a claim that all native typography matches Chromium.
# 2026-12-05: bounded variable-glyph decoding

`font.NewFont` reads a validated `gvar` index with `tables.ParseGvarIndex`.
It retains the original compressed bytes, shared tuples and glyph offset
array, rather than eagerly expanding every tuple and delta for every glyph.
`gvarCache` shares decoded immutable glyph records across faces, guarded by
a mutex. The same generated glyph-header parser, packed delta decoder and
outline interpolation are used. The cache keeps at most 256 glyph records
and 512 KiB of accounted tuple/slice payload per font; map/runtime overhead
is separate. A single larger glyph still renders, without being retained.

`gvar_lazy_test.go` compares every tuple/header/point/delta with the original
eager parser over two full glyph passes, exercising eviction and concurrent
readers. `gvar_index_test.go` checks truncated headers, invalid offsets and
addition overflow. From the parent Rain Go module, run:

```
go test github.com/go-text/typesetting/font github.com/go-text/typesetting/font/opentype/tables
```

The parent `cmd/fontcheck` also checks all glyph outline/advance fingerprints
for the exact installed Segoe UI Variable/Cascadia Mono font hashes at nine
weights against pre-change output. Fonts themselves are not redistributed.
