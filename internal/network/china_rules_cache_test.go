package network

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestChinaRuleCacheExactContentInvalidationAndIndependentSessionCopy(t *testing.T) {
	root := t.TempDir()
	compiler, asset := filepath.Join(root, "sing-box.exe"), filepath.Join(root, "geosite.dat")
	for _, path := range []string{compiler, asset} {
		if err := os.WriteFile(path, []byte("first-version"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	calls := 0
	get := func() []byte {
		dir := t.TempDir()
		path, err := cachedChinaDNSRuleSet(context.Background(), root, dir, compiler, filepath.Join(root, "xray.exe"), func() (string, error) {
			calls++
			a, _ := os.ReadFile(asset)
			b, _ := os.ReadFile(compiler)
			output := filepath.Join(dir, "china-dns.srs")
			return output, os.WriteFile(output, append(a, b...), 0600)
		})
		if err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(path, []byte("active-session-only"), 0600); err != nil {
			t.Fatal(err)
		}
		return data
	}
	first := get()
	if !bytes.Equal(first, get()) || calls != 1 {
		t.Fatal("unchanged inputs recompiled or active session corrupted cache")
	}
	for _, path := range []string{asset, compiler} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(path, []byte("other-version"), 0600); err != nil {
			t.Fatal(err)
		}
		if err = os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
			t.Fatal(err)
		}
		before := calls
		if bytes.Equal(get(), first) || calls != before+1 {
			t.Fatal("same-size same-timestamp content change did not invalidate")
		}
		if !bytes.Equal(get(), get()) || calls != before+1 {
			t.Fatal("refreshed result was not reused")
		}
	}
	files, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 3 {
		t.Fatalf("expected two inputs and one bounded cache, got %d files", len(files))
	}
}

func TestChinaRuleCacheCorruptionCancellationAndWriteFailure(t *testing.T) {
	for _, mode := range []string{"checksum", "truncated", "header", "write-failure", "compile-failure", "cancel-before", "cancel-compile", "input-mutates"} {
		t.Run(mode, func(t *testing.T) {
			root, dir := t.TempDir(), t.TempDir()
			compiler, asset := filepath.Join(root, "sing-box.exe"), filepath.Join(root, "geosite.dat")
			for _, p := range []string{compiler, asset} {
				if err := os.WriteFile(p, []byte("input-v1"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			calls := 0
			wantError := errors.New("compiler failed")
			compile := func() (string, error) {
				calls++
				if mode == "compile-failure" {
					return "", wantError
				}
				if mode == "cancel-compile" {
					cancel()
				}
				if mode == "input-mutates" {
					if err := os.WriteFile(asset, []byte("input-v2"), 0600); err != nil {
						t.Fatal(err)
					}
				}
				p := filepath.Join(dir, "china-dns.srs")
				return p, os.WriteFile(p, []byte("compiled-rules"), 0600)
			}
			cache := filepath.Join(root, chinaRulesCacheName)
			if mode == "checksum" || mode == "truncated" || mode == "header" {
				if _, err := cachedChinaDNSRuleSet(ctx, root, dir, compiler, filepath.Join(root, "xray.exe"), compile); err != nil {
					t.Fatal(err)
				}
				b, err := os.ReadFile(cache)
				if err != nil {
					t.Fatal(err)
				}
				switch mode {
				case "checksum":
					b[len(b)-1] ^= 0xff
				case "truncated":
					b = b[:10]
				case "header":
					b[0] ^= 0xff
				}
				if err = os.WriteFile(cache, b, 0600); err != nil {
					t.Fatal(err)
				}
				calls = 0
			}
			if mode == "write-failure" {
				if err := os.Mkdir(cache, 0700); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "cancel-before" {
				cancel()
			}
			path, err := cachedChinaDNSRuleSet(ctx, root, dir, compiler, filepath.Join(root, "xray.exe"), compile)
			switch mode {
			case "cancel-before", "cancel-compile":
				if !errors.Is(err, context.Canceled) || path != "" {
					t.Fatal("cancellation lost", err)
				}
				if mode == "cancel-before" && calls != 0 {
					t.Fatal("cancelled operation compiled")
				}
			case "compile-failure":
				if !errors.Is(err, wantError) {
					t.Fatal("compiler failure lost", err)
				}
			default:
				if err != nil || calls != 1 {
					t.Fatal("valid fresh result not used", calls, err)
				}
				b, e := os.ReadFile(path)
				if e != nil || string(b) != "compiled-rules" {
					t.Fatal("wrong output", e)
				}
			}
			if mode == "input-mutates" || mode == "cancel-compile" || mode == "compile-failure" {
				if _, err := os.Stat(cache); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("invalid result was published")
				}
			}
			leftovers, err := filepath.Glob(filepath.Join(root, ".china-rules-*"))
			if err != nil || len(leftovers) != 0 {
				t.Fatal("temporary cache retained", err)
			}
		})
	}
}

func TestActualChinaRuleCacheColdWarmEquivalence(t *testing.T) {
	compiler := os.Getenv("RAIN_SINGBOX_TEST")
	if compiler == "" {
		t.Skip("explicit installed compiler and complete public CN asset required")
	}
	root := t.TempDir()
	kernelPath := filepath.Join(filepath.Dir(compiler), "xray.exe")
	var first []byte
	var timings []int64
	calls := 0
	for i := range 4 {
		dir := t.TempDir()
		started := time.Now()
		path, err := cachedChinaDNSRuleSet(context.Background(), root, dir, compiler, kernelPath, func() (string, error) {
			calls++
			return prepareChinaDNSRuleSet(context.Background(), dir, compiler, kernelPath)
		})
		if err != nil {
			t.Fatal(err)
		}
		timings = append(timings, time.Since(started).Milliseconds())
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = b
		} else if !bytes.Equal(first, b) {
			t.Fatal("cached binary differs from original compiler output")
		}
	}
	if calls != 1 {
		t.Fatal("unchanged inputs recompiled", calls)
	}
	t.Logf("cold_ms=%d warm_ms=%v compiled_bytes=%d compiler_calls=%d", timings[0], timings[1:], len(first), calls)
}

// Includes the real installed compiler and complete CN input. B/op measures
// only this Go process's preparation allocations, not the child core or RAM.
func BenchmarkActualChinaRulesPreparation(b *testing.B) {
	compiler := os.Getenv("RAIN_SINGBOX_TEST")
	if compiler == "" {
		b.Skip("explicit installed compiler required")
	}
	kernelPath := filepath.Join(filepath.Dir(compiler), "xray.exe")
	for _, cached := range []bool{false, true} {
		name := "original-compile"
		if cached {
			name = "verified-disk-reuse"
		}
		b.Run(name, func(b *testing.B) {
			root, dir := b.TempDir(), b.TempDir()
			prepare := func() (string, error) { return prepareChinaDNSRuleSet(context.Background(), dir, compiler, kernelPath) }
			if cached {
				if _, err := cachedChinaDNSRuleSet(context.Background(), root, dir, compiler, kernelPath, prepare); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				var err error
				if cached {
					_, err = cachedChinaDNSRuleSet(context.Background(), root, dir, compiler, kernelPath, prepare)
				} else {
					_, err = prepare()
				}
				if err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
