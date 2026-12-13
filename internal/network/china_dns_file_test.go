package network

import (
	"bytes"
	"io"
	"os"
	"reflect"
	"testing"
)

func FuzzChinaRuleFileMatchesBytes(f *testing.F) {
	seeds := [][]byte{nil, chinaFixture(), geoCountry("US", geoDomain(2, "foreign.test")), {10, 255}, {15}, {0, 0}}
	seeds = append(seeds, append(geoCountry("US"), chinaFixture()...))
	seeds = append(seeds, geoBytes(1, append(geoDomain(2, "example.cn"), geoBytes(1, []byte("cN"))...)))
	for _, data := range seeds {
		f.Add(data)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 1<<20 {
			t.Skip()
		}
		want, oldErr := chinaDNSRuleBytes(data)
		got, newErr := chinaDNSRuleAt(bytes.NewReader(data), int64(len(data)))
		if (oldErr == nil) != (newErr == nil) || !reflect.DeepEqual(got, want) {
			t.Fatalf("disk parser changed rules: old=%v/%v new=%v/%v", want, oldErr, got, newErr)
		}
	})
}

type countedGeoReader struct {
	r     io.ReaderAt
	bytes int
}

func (r *countedGeoReader) ReadAt(p []byte, off int64) (int, error) {
	n, e := r.r.ReadAt(p, off)
	r.bytes += n
	return n, e
}

func TestChinaRuleFileDoesNotReadForeignPayloads(t *testing.T) {
	foreign := geoCountry("US", geoDomain(2, string(bytes.Repeat([]byte("x"), 4<<20))))
	data := append(foreign, chinaFixture()...)
	r := &countedGeoReader{r: bytes.NewReader(data)}
	got, err := chinaDNSRuleAt(r, int64(len(data)))
	want, _ := chinaDNSRuleBytes(data)
	if err != nil || !reflect.DeepEqual(got, want) || r.bytes > 16<<10 {
		t.Fatalf("foreign payload read or rules changed: bytes=%d err=%v", r.bytes, err)
	}
	if _, err = chinaDNSRuleAt(bytes.NewReader(data[:len(data)-1]), int64(len(data))); err == nil {
		t.Fatal("truncated file accepted")
	}
	if _, err = chinaDNSRuleAt(bytes.NewReader(nil), maxGeoSiteBytes+1); err == nil {
		t.Fatal("oversized file accepted")
	}
}

func TestInstalledChinaRuleFileExactlyMatchesBytes(t *testing.T) {
	path := os.Getenv("RAIN_GEOSITE_COMPARE")
	if path == "" {
		t.Skip("explicit asset comparison required")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want, err := chinaDNSRuleBytes(data)
	if err != nil {
		t.Fatal(err)
	}
	got, err := chinaDNSRule(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatal("installed CN rule semantics changed")
	}
	r := &countedGeoReader{r: bytes.NewReader(data)}
	if _, err = chinaDNSRuleAt(r, int64(len(data))); err != nil {
		t.Fatal(err)
	}
	t.Logf("asset=%d bytes, bounded reads=%d bytes, complete rules exactly equal", len(data), r.bytes)
}

func BenchmarkChinaRuleFile(b *testing.B) {
	path := os.Getenv("RAIN_GEOSITE_COMPARE")
	if path == "" {
		b.Skip("explicit asset benchmark required")
	}
	for _, name := range []string{"whole-file", "selected-country"} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				var err error
				if name == "whole-file" {
					var data []byte
					data, err = os.ReadFile(path)
					if err == nil {
						_, err = chinaDNSRuleBytes(data)
					}
				} else {
					_, err = chinaDNSRule(path)
				}
				if err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
