package maintenance

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func downloadUpdate(address string, content []byte) Update {
	return Update{Kind: "xray", Tag: "v1.2.3", Version: "1.2.3", SHA256: sumBytes(content), Asset: Asset{Name: "fixture.zip", URL: address, Size: int64(len(content))}}
}
func partialDownload(t *testing.T, update Update, dir string, content []byte, etag, modified string) string {
	t.Helper()
	base := downloadBase(update, dir)
	if err := os.WriteFile(base+".part", content, 0600); err != nil {
		t.Fatal(err)
	}
	if err := writeDownloadMetadata(base+".json", downloadMetadata{Identity: downloadID(update), ETag: etag, LastModified: modified}); err != nil {
		t.Fatal(err)
	}
	return base
}
func assertDownloadBytes(t *testing.T, path string, content []byte) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(b, content) {
		t.Fatalf("download differs: %v, %d bytes", err, len(b))
	}
}
func assertNoDownloadFiles(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".download-") {
			t.Fatal("unexpected cached download", entry.Name())
		}
	}
}

func TestDownloadPauseResumeAcrossSession(t *testing.T) {
	content := bytes.Repeat([]byte("rain"), 32<<10)
	half := len(content) / 2
	var calls atomic.Int32
	firstClosed := make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"fixture-v1"`)
		if calls.Add(1) == 1 {
			if r.Header.Get("Range") != "" {
				t.Error("initial request used Range")
			}
			w.Header().Set("Content-Length", fmt.Sprint(len(content)))
			_, _ = w.Write(content[:half])
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			close(firstClosed)
			return
		}
		if r.Header.Get("Range") != fmt.Sprintf("bytes=%d-", half) || r.Header.Get("If-Range") != `"fixture-v1"` {
			t.Errorf("resume headers: %v", r.Header)
			http.Error(w, "bad range", 400)
			return
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", half, len(content)-1, len(content)))
		w.Header().Set("Content-Length", fmt.Sprint(half))
		w.WriteHeader(http.StatusPartialContent)
		w.(http.Flusher).Flush()
		// A normal transfer longer than Client.Timeout must still complete.
		time.Sleep(40 * time.Millisecond)
		_, _ = w.Write(content[half:])
	}))
	defer s.Close()
	dir := t.TempDir()
	oldCore := filepath.Join(dir, "xray.exe")
	if err := os.WriteFile(oldCore, []byte("old untouched core"), 0600); err != nil {
		t.Fatal(err)
	}
	update := downloadUpdate(s.URL, content)
	u := &Updater{Client: s.Client(), APIBase: s.URL, DownloadIdleTimeout: time.Second}
	ctx, cancel := context.WithCancel(context.Background())
	_, err := u.Download(ctx, update, dir, func(p string) {
		if p == "50%" {
			cancel()
		}
	})
	var de *DownloadError
	if !errors.Is(err, context.Canceled) || !errors.As(err, &de) || !de.Resumable || de.Downloaded != int64(half) {
		t.Fatalf("paused result: %#v %v", de, err)
	}
	select {
	case <-firstClosed:
	case <-time.After(time.Second):
		t.Fatal("cancel left request running")
	}
	u.Close()
	assertDownloadBytes(t, downloadBase(update, dir)+".part", content[:half])
	// Rebuild updater, as when exiting the application and opening it again.
	newClient := s.Client()
	newClient.Timeout = 10 * time.Millisecond
	u = &Updater{Client: newClient, APIBase: s.URL, DownloadIdleTimeout: time.Second}
	defer u.Close()
	var progress []string
	archive, err := u.Download(context.Background(), update, dir, func(p string) { progress = append(progress, p) })
	if err != nil {
		t.Fatal(err)
	}
	if len(progress) == 0 || progress[0] != "50%" || progress[len(progress)-1] != "100%" {
		t.Fatal("resume progress", progress)
	}
	assertDownloadBytes(t, archive, content)
	assertDownloadBytes(t, oldCore, []byte("old untouched core"))
	if calls.Load() != 2 {
		t.Fatal("unexpected request count", calls.Load())
	}
	if _, err = os.Stat(downloadBase(update, dir) + ".json"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("success left sidecar", err)
	}
	// A verified completed download is reusable across the pause/install boundary.
	if again, err := u.Download(context.Background(), update, dir, nil); err != nil || again != archive || calls.Load() != 2 {
		t.Fatalf("verified cache reuse: %s %v", again, err)
	}
}

func TestDownloadNetworkInterruptionAndStallResume(t *testing.T) {
	for _, mode := range []string{"disconnect", "idle", "deadline"} {
		t.Run(mode, func(t *testing.T) {
			content := bytes.Repeat([]byte("network"), 16<<10)
			half := len(content) / 2
			var calls atomic.Int32
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Length", fmt.Sprint(half))
				if calls.Add(1) == 1 {
					w.Header().Set("Content-Length", fmt.Sprint(len(content)))
					_, _ = w.Write(content[:half])
					w.(http.Flusher).Flush()
					if mode != "disconnect" {
						<-r.Context().Done()
					}
					return
				}
				if r.Header.Get("Range") != fmt.Sprintf("bytes=%d-", half) {
					t.Error("resume offset missing")
				}
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", half, len(content)-1, len(content)))
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(content[half:])
			}))
			defer s.Close()
			u := &Updater{Client: s.Client(), APIBase: s.URL, DownloadIdleTimeout: 150 * time.Millisecond}
			defer u.Close()
			ctx := context.Background()
			if mode == "deadline" {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, 80*time.Millisecond)
				defer cancel()
			}
			dir := t.TempDir()
			update := downloadUpdate(s.URL, content)
			start := time.Now()
			_, err := u.Download(ctx, update, dir, nil)
			var de *DownloadError
			if !errors.As(err, &de) || !de.Resumable || de.Downloaded != int64(half) {
				t.Fatalf("interruption: %#v %v", de, err)
			}
			if mode == "idle" && !errors.Is(err, ErrDownloadStalled) {
				t.Fatal("lost stall identity", err)
			}
			if mode == "deadline" && !errors.Is(err, context.DeadlineExceeded) {
				t.Fatal("lost deadline identity", err)
			}
			if mode == "disconnect" && !errors.Is(err, io.ErrUnexpectedEOF) {
				t.Fatal("lost disconnect identity", err)
			}
			if time.Since(start) > 2*time.Second {
				t.Fatal("interrupted request did not stop")
			}
			path, err := u.Download(context.Background(), update, dir, nil)
			if err != nil {
				t.Fatal("resume failed", err)
			}
			assertDownloadBytes(t, path, content)
		})
	}
}

func TestDownloadRangeValidationAndSafeRestart(t *testing.T) {
	content := bytes.Repeat([]byte("range"), 4096)
	half := len(content) / 2
	for _, mode := range []string{"valid", "ignored", "wrong-start", "wrong-end", "wrong-total", "unknown-total", "changed-etag", "missing-etag", "changed-file", "range-rejected", "encoded", "wrong-length"} {
		t.Run(mode, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Range") != fmt.Sprintf("bytes=%d-", half) || r.Header.Get("If-Range") != `"v1"` {
					t.Error("missing resume headers")
				}
				w.Header().Set("ETag", `"v1"`)
				start, end, total := half, len(content)-1, len(content)
				switch mode {
				case "ignored":
					_, _ = w.Write(content)
					return
				case "changed-file":
					_, _ = w.Write(bytes.Repeat([]byte("x"), len(content)))
					return
				case "range-rejected":
					w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
					return
				case "wrong-start":
					start--
				case "wrong-end":
					end--
				case "wrong-total":
					total++
				case "changed-etag":
					w.Header().Set("ETag", `"v2"`)
				case "missing-etag":
					w.Header().Del("ETag")
				case "encoded":
					w.Header().Set("Content-Encoding", "gzip")
				case "wrong-length":
					w.Header().Set("Content-Length", fmt.Sprint(half-1))
				}
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, total))
				if mode == "unknown-total" {
					w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/*", start, end))
				}
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(content[half:])
			}))
			defer s.Close()
			var messages []string
			u := &Updater{Client: s.Client(), APIBase: s.URL, Log: func(m string) { messages = append(messages, m) }}
			defer u.Close()
			update := downloadUpdate(s.URL, content)
			dir := t.TempDir()
			partialDownload(t, update, dir, content[:half], `"v1"`, "")
			path, err := u.Download(context.Background(), update, dir, nil)
			if mode == "valid" || mode == "ignored" {
				if err != nil {
					t.Fatal(err)
				}
				assertDownloadBytes(t, path, content)
				if mode == "ignored" && len(messages) != 2 {
					t.Fatal("missing safe restart lifecycle log", messages)
				}
			} else {
				if err == nil {
					t.Fatal("invalid response accepted")
				}
				var de *DownloadError
				if errors.As(err, &de) && de.Resumable {
					t.Fatal("corrupt response retained", err)
				}
				assertNoDownloadFiles(t, dir)
			}
		})
	}
}

func TestDownloadMetadataIdentityAndLastModified(t *testing.T) {
	content := bytes.Repeat([]byte("identity"), 1024)
	for _, mode := range []string{"last-modified", "changed-last-modified", "bad-metadata", "missing-metadata", "new-version", "new-digest"} {
		t.Run(mode, func(t *testing.T) {
			const modified = "Mon, 02 Jan 2006 15:04:05 GMT"
			wantRange := mode == "last-modified" || mode == "changed-last-modified"
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if wantRange {
					if r.Header.Get("Range") != fmt.Sprintf("bytes=%d-", len(content)/2) || r.Header.Get("If-Range") != modified {
						t.Error("Last-Modified resume header missing")
					}
					w.Header().Set("Last-Modified", modified)
					if mode == "changed-last-modified" {
						w.Header().Set("Last-Modified", "Tue, 03 Jan 2006 15:04:05 GMT")
					}
					w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", len(content)/2, len(content)-1, len(content)))
					w.WriteHeader(http.StatusPartialContent)
					_, _ = w.Write(content[len(content)/2:])
					return
				}
				if r.Header.Get("Range") != "" {
					t.Error("unbound partial reused")
				}
				_, _ = w.Write(content)
			}))
			defer s.Close()
			u := &Updater{Client: s.Client(), APIBase: s.URL}
			defer u.Close()
			update := downloadUpdate(s.URL, content)
			dir := t.TempDir()
			base := partialDownload(t, update, dir, content[:len(content)/2], "", modified)
			switch mode {
			case "bad-metadata":
				m := downloadMetadata{Identity: downloadID(update)}
				m.Identity.URL += "/different"
				if err := writeDownloadMetadata(base+".json", m); err != nil {
					t.Fatal(err)
				}
			case "missing-metadata":
				if err := os.Remove(base + ".json"); err != nil {
					t.Fatal(err)
				}
			case "new-version":
				update.Version = "2.0.0"
				update.Tag = "v2.0.0"
			case "new-digest":
				update.SHA256 = strings.Repeat("0", 64)
			}
			path, err := u.Download(context.Background(), update, dir, nil)
			if mode == "changed-last-modified" || mode == "new-digest" {
				if err == nil {
					t.Fatal("changed response accepted")
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				assertDownloadBytes(t, path, content)
			}
		})
	}
}

func TestDownloadCacheBoundsAndActiveReservations(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	for i := 0; i < 8; i++ {
		u := downloadUpdate(fmt.Sprintf("https://github.com/fixture/%d", i), []byte("data"))
		u.Asset.Size = maxArchiveBytes / 2
		base := partialDownload(t, u, dir, []byte("da"), "", "")
		modified := now.Add(-time.Duration(8-i) * time.Hour)
		if i == 0 {
			modified = now.Add(-downloadCacheAge - time.Hour)
		}
		for _, ext := range []string{".part", ".json"} {
			if err := os.Chtimes(base+ext, modified, modified); err != nil {
				t.Fatal(err)
			}
		}
	}
	// A crash between metadata temp creation and rename must not accumulate files.
	orphan := filepath.Join(dir, ".download-"+strings.Repeat("a", 64)+".meta-orphan")
	if err := os.WriteFile(orphan, []byte("temporary"), 0600); err != nil {
		t.Fatal(err)
	}
	current := downloadBase(downloadUpdate("https://github.com/current", []byte("data")), dir)
	downloads.Lock()
	err := cleanDownloadCache(dir, current, maxArchiveBytes/2, now)
	downloads.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 6 {
		t.Fatal("expected three retained packages reserving 384 MiB plus current 128 MiB", len(entries))
	}
	if _, err := os.Stat(orphan); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("orphan metadata survived")
	}
	// Reservations must count even before an active request has created files.
	empty := t.TempDir()
	a := filepath.Join(empty, ".download-a")
	b := filepath.Join(empty, ".download-b")
	downloads.Lock()
	downloads.active[a] = maxArchiveBytes
	downloads.active[b] = maxArchiveBytes
	err = cleanDownloadCache(empty, filepath.Join(empty, ".download-current"), 1, now)
	delete(downloads.active, a)
	delete(downloads.active, b)
	downloads.Unlock()
	if err == nil {
		t.Fatal("active reservations exceeded global cache budget")
	}
}

func TestDownloadCanceledBeforeStartAndCompletedPart(t *testing.T) {
	content := []byte("complete previously paused package")
	var calls atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); _, _ = w.Write(content) }))
	defer s.Close()
	u := &Updater{Client: s.Client(), APIBase: s.URL}
	defer u.Close()
	update := downloadUpdate(s.URL, content)
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := u.Download(ctx, update, dir, nil); !errors.Is(err, context.Canceled) {
		t.Fatal("lost initial cancel", err)
	}
	assertNoDownloadFiles(t, dir)
	partialDownload(t, update, dir, content, "", "")
	path, err := u.Download(context.Background(), update, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	assertDownloadBytes(t, path, content)
	if calls.Load() != 0 {
		t.Fatal("complete partial unnecessarily downloaded again")
	}
}

func TestDownloadActiveCacheCannotBeEvictedOrOverwritten(t *testing.T) {
	content := bytes.Repeat([]byte("active"), 8<<10)
	half := len(content) / 2
	var calls atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Content-Length", fmt.Sprint(len(content)))
			_, _ = w.Write(content[:half])
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", half, len(content)-1, len(content)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(content[half:])
	}))
	defer s.Close()
	dir := t.TempDir()
	update := downloadUpdate(s.URL, content)
	u := &Updater{Client: s.Client(), APIBase: s.URL}
	defer u.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready, done := make(chan struct{}), make(chan error, 1)
	go func() {
		_, err := u.Download(ctx, update, dir, func(p string) {
			if p == "50%" {
				close(ready)
			}
		})
		done <- err
	}()
	select {
	case <-ready:
	case <-time.After(time.Second):
		t.Fatal("download did not reach half")
	}
	if _, err := u.Download(context.Background(), update, dir, nil); err == nil || !strings.Contains(err.Error(), "正在下载") {
		t.Fatal("simultaneous write accepted", err)
	}
	base := downloadBase(update, dir)
	// Seed enough old downloads to force eviction, while one real request is active.
	for i := 0; i < 7; i++ {
		older := downloadUpdate(fmt.Sprintf("https://github.com/old/%d", i), []byte("old"))
		partialDownload(t, older, dir, []byte("o"), "", "")
	}
	downloads.Lock()
	err := cleanDownloadCache(dir, filepath.Join(dir, ".download-next"), 10, time.Now())
	downloads.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	assertDownloadBytes(t, base+".part", content[:half])
	cancel()
	select {
	case err = <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("worker did not finish cancellation")
	}
	path, err := u.Download(context.Background(), update, dir, nil)
	if err != nil {
		t.Fatal("active reservation not released", err)
	}
	assertDownloadBytes(t, path, content)
}

func TestDownloadCacheCountAndExpiry(t *testing.T) {
	for _, mode := range []string{"count", "expiry"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			now := time.Now()
			var bases []string
			count := 7
			if mode == "expiry" {
				count = 2
			}
			for i := 0; i < count; i++ {
				update := downloadUpdate(fmt.Sprintf("https://github.com/count/%d", i), []byte("tiny"))
				base := partialDownload(t, update, dir, []byte("ti"), "", "")
				bases = append(bases, base)
				modified := now.Add(-time.Duration(count-i) * time.Hour)
				if mode == "expiry" && i == 0 {
					modified = now.Add(-downloadCacheAge - time.Minute)
				}
				for _, ext := range []string{".part", ".json"} {
					if err := os.Chtimes(base+ext, modified, modified); err != nil {
						t.Fatal(err)
					}
				}
			}
			downloads.Lock()
			err := cleanDownloadCache(dir, filepath.Join(dir, ".download-new"), 4, now)
			downloads.Unlock()
			if err != nil {
				t.Fatal(err)
			}
			entries, _ := os.ReadDir(dir)
			want := 8
			if mode == "expiry" {
				want = 2
			}
			if len(entries) != want {
				t.Fatalf("cache count = %d, want %d", len(entries), want)
			}
			if _, err := os.Stat(bases[0] + ".part"); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("oldest entry survived")
			}
		})
	}
}

func TestDownloadCorruptPartialIsNotInstalled(t *testing.T) {
	content := bytes.Repeat([]byte("checked"), 2048)
	half := len(content) / 2
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"same"`)
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", half, len(content)-1, len(content)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(content[half:])
	}))
	defer s.Close()
	u := &Updater{Client: s.Client(), APIBase: s.URL}
	defer u.Close()
	dir := t.TempDir()
	update := downloadUpdate(s.URL, content)
	partialDownload(t, update, dir, bytes.Repeat([]byte("x"), half), `"same"`, "")
	if _, err := u.Download(context.Background(), update, dir, nil); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatal("corrupt prefix accepted", err)
	}
	assertNoDownloadFiles(t, dir)
}
