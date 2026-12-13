package maintenance

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	downloadCacheCount = 5
	downloadCacheBytes = 512 << 20
	downloadCacheAge   = 7 * 24 * time.Hour
)

var ErrDownloadStalled = errors.New("下载长时间未收到数据，请检查网络后继续")

// DownloadError preserves cancellation/network identity through Unwrap. Only a
// nonempty, safely closed cache is advertised as resumable. Download can be
// called again with the same Update and directory, including after app restart.
type DownloadError struct {
	Err               error
	Resumable         bool
	Downloaded, Total int64
}

func (e *DownloadError) Error() string {
	message := "更新包下载中断：" + e.Err.Error()
	if errors.Is(e.Err, context.Canceled) {
		message = "下载已暂停"
	} else if errors.Is(e.Err, context.DeadlineExceeded) {
		message = "下载请求超时"
	} else if errors.Is(e.Err, io.ErrUnexpectedEOF) {
		message = "网络连接提前中断，更新包尚未下载完整"
	}
	if e.Resumable {
		message += fmt.Sprintf("，已保存 %d%%，可以继续", e.Downloaded*100/e.Total)
	}
	return message
}
func (e *DownloadError) Unwrap() error { return e.Err }

type downloadIdentity struct {
	URL, SHA256, Kind, Version, Tag string
	Size                            int64
}
type downloadMetadata struct {
	Identity           downloadIdentity
	ETag, LastModified string
}

// This lock protects cache reservation/eviction and rejects simultaneous writes
// to the same package. It is never held while accessing the network.
var downloads = struct {
	sync.Mutex
	active map[string]int64
}{active: make(map[string]int64)}

func downloadBase(update Update, dir string) string {
	identity := downloadID(update)
	b, _ := json.Marshal(identity)
	h := sha256.Sum256(b)
	return filepath.Join(dir, ".download-"+hex.EncodeToString(h[:]))
}
func downloadID(update Update) downloadIdentity {
	return downloadIdentity{URL: update.Asset.URL, SHA256: strings.ToLower(update.SHA256), Kind: update.Kind, Version: update.Version, Tag: update.Tag, Size: update.Asset.Size}
}

// Download uses a persistent partial package, and returns a ZIP only after full
// size and SHA-256 verification. Context cancellation pauses transfer; it never
// installs anything and retains only a bounded, identity-bound partial package.
func (u *Updater) Download(ctx context.Context, update Update, dir string, progress func(string)) (archive string, resultErr error) {
	if digestHex("sha256:"+update.SHA256) == "" || update.Asset.Size <= 0 || update.Asset.Size > maxArchiveBytes {
		return "", errors.New("更新元数据缺少有效大小或校验值")
	}
	v, err := url.Parse(update.Asset.URL)
	if err != nil || !officialURL(v) && u.APIBase == "" {
		return "", errors.New("拒绝访问非官方更新地址")
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	base := downloadBase(update, dir)
	downloads.Lock()
	if downloads.active[base] != 0 {
		downloads.Unlock()
		return "", errors.New("同一更新包正在下载")
	}
	err = cleanDownloadCache(dir, base, update.Asset.Size, time.Now())
	if err == nil {
		downloads.active[base] = update.Asset.Size
	}
	downloads.Unlock()
	if err != nil {
		return "", err
	}
	defer func() { downloads.Lock(); delete(downloads.active, base); downloads.Unlock() }()

	metadata := downloadMetadata{Identity: downloadID(update)}
	part, sidecar, complete := base+".part", base+".json", base+".zip"
	if info, statErr := os.Lstat(complete); statErr == nil {
		if info.Mode().IsRegular() && info.Size() == update.Asset.Size {
			if err = verifyDownload(ctx, complete, update); err == nil {
				if err = errors.Join(removeIfPresent(part), removeIfPresent(sidecar)); err != nil {
					return "", err
				}
				if progress != nil {
					progress("100%")
				}
				return complete, nil
			} else if ctx.Err() != nil {
				return "", &DownloadError{Err: ctx.Err(), Resumable: true, Downloaded: update.Asset.Size, Total: update.Asset.Size}
			}
		}
		if err = removeDownloadFiles(base); err != nil {
			return "", err
		}
	}
	if b, readErr := readDownloadMetadata(sidecar); readErr == nil {
		if b.Identity == metadata.Identity {
			metadata = b
		} else if err = removeDownloadFiles(base); err != nil {
			return "", err
		}
	} else if !errors.Is(readErr, os.ErrNotExist) {
		if err = removeDownloadFiles(base); err != nil {
			return "", err
		}
	} else {
		// A partial file without its identity metadata must never be reused.
		if err = removeIfPresent(part); err != nil {
			return "", err
		}
	}
	if info, statErr := os.Lstat(part); statErr == nil && (!info.Mode().IsRegular() || info.Size() > update.Asset.Size) {
		if err = removeDownloadFiles(base); err != nil {
			return "", err
		}
		metadata = downloadMetadata{Identity: downloadID(update)}
	} else if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return "", statErr
	}
	f, err := os.OpenFile(part, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return "", err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return "", err
	}
	total := info.Size()
	retain := false
	defer func() {
		// Sync and Close before advertising a resumable cache or allowing retry.
		if f != nil {
			closeErr := errors.Join(f.Sync(), f.Close())
			if closeErr != nil {
				retain = false
				resultErr = errors.Join(resultErr, closeErr)
			}
		}
		if !retain && archive == "" {
			resultErr = errors.Join(resultErr, removeDownloadFiles(base))
		}
		var downloadErr *DownloadError
		if errors.As(resultErr, &downloadErr) {
			downloadErr.Resumable = retain && total > 0
		}
	}()
	if err = writeDownloadMetadata(sidecar, metadata); err != nil {
		return "", err
	}
	lastPercent := -1
	report := func() {
		p := int(total * 100 / update.Asset.Size)
		if progress != nil && p != lastPercent {
			progress(fmt.Sprintf("%d%%", p))
			lastPercent = p
		}
	}
	report()
	interrupted := func(cause error) (string, error) {
		retain = total > 0
		return "", &DownloadError{Err: cause, Downloaded: total, Total: update.Asset.Size}
	}
	if err = ctx.Err(); err != nil {
		return interrupted(err)
	}
	if total < update.Asset.Size {
		if total > 0 && u.Log != nil {
			u.Log(fmt.Sprintf("继续下载，已保存 %d/%d 字节", total, update.Asset.Size))
		}
		requestCtx, cancel := context.WithCancelCause(ctx)
		defer cancel(nil)
		idle := u.DownloadIdleTimeout
		if idle <= 0 {
			idle = 30 * time.Second
		}
		watchdog := time.AfterFunc(idle, func() { cancel(ErrDownloadStalled) })
		defer watchdog.Stop()
		resp, requestErr := u.downloadResponse(requestCtx, update.Asset.URL, total, metadata)
		if requestErr != nil {
			return interrupted(downloadCause(requestCtx, requestErr))
		}
		defer resp.Body.Close()
		watchdog.Reset(idle)
		if resp.StatusCode == http.StatusRequestedRangeNotSatisfiable || resp.StatusCode == http.StatusPreconditionFailed {
			if u.Log != nil {
				u.Log("服务器拒绝续传范围，已丢弃旧缓存；请重新下载")
			}
			return "", errors.New("服务器拒绝续传范围，已丢弃旧缓存，请重新下载")
		}
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
			return interrupted(fmt.Errorf("官方更新服务器返回 HTTP %d", resp.StatusCode))
		}
		if resp.Uncompressed || resp.Header.Get("Content-Encoding") != "" && !strings.EqualFold(resp.Header.Get("Content-Encoding"), "identity") {
			return "", errors.New("下载服务器返回了不支持的压缩传输")
		}
		if resp.StatusCode == http.StatusPartialContent {
			if total == 0 || !validDownloadRange(resp.Header.Get("Content-Range"), total, update.Asset.Size) ||
				metadata.ETag != "" && resp.Header.Get("ETag") != metadata.ETag ||
				metadata.ETag == "" && metadata.LastModified != "" && resp.Header.Get("Last-Modified") != metadata.LastModified {
				return "", errors.New("续传范围或文件标识变化，已丢弃旧缓存，请重新下载")
			}
		} else if total > 0 {
			if u.Log != nil {
				u.Log("服务器未接受续传或文件已变化，安全地从头下载")
			}
			if err = f.Truncate(0); err != nil {
				return "", err
			}
			total = 0
			report()
		}
		if resp.ContentLength >= 0 && resp.ContentLength != update.Asset.Size-total {
			return "", errors.New("下载大小与官方发布不符，已丢弃缓存")
		}
		metadata.ETag = strongETag(resp.Header.Get("ETag"))
		metadata.LastModified = resp.Header.Get("Last-Modified")
		if _, timeErr := http.ParseTime(metadata.LastModified); timeErr != nil {
			metadata.LastModified = ""
		}
		if err = writeDownloadMetadata(sidecar, metadata); err != nil {
			return "", err
		}
		if _, err = f.Seek(total, io.SeekStart); err != nil {
			return "", err
		}
		reader := io.LimitReader(resp.Body, update.Asset.Size-total+1)
		buf := make([]byte, 64<<10)
		for {
			if requestCtx.Err() != nil {
				return interrupted(context.Cause(requestCtx))
			}
			n, readErr := reader.Read(buf)
			if n > 0 {
				watchdog.Reset(idle)
				if total+int64(n) > update.Asset.Size {
					return "", errors.New("下载超过声明大小，已丢弃缓存")
				}
				if _, err = f.Write(buf[:n]); err != nil {
					return "", err
				}
				total += int64(n)
				report()
			}
			if readErr == io.EOF {
				break
			}
			if readErr != nil {
				return interrupted(downloadCause(requestCtx, readErr))
			}
		}
		if requestCtx.Err() != nil {
			return interrupted(context.Cause(requestCtx))
		}
		if total != update.Asset.Size {
			return interrupted(io.ErrUnexpectedEOF)
		}
		watchdog.Stop()
	}
	if err = ctx.Err(); err != nil {
		return interrupted(err)
	}
	if err = f.Sync(); err != nil {
		return "", err
	}
	if err = f.Close(); err != nil {
		f = nil
		return "", err
	}
	f = nil
	if err = verifyDownload(ctx, part, update); err != nil {
		if ctx.Err() != nil {
			return interrupted(ctx.Err())
		}
		return "", err
	}
	if err = ctx.Err(); err != nil {
		return interrupted(err)
	}
	if err = os.Rename(part, complete); err != nil {
		return "", err
	}
	if err = removeIfPresent(sidecar); err != nil {
		return "", err
	}
	return complete, nil
}

func (u *Updater) downloadResponse(ctx context.Context, address string, offset int64, metadata downloadMetadata) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Rain-Go/"+Version)
	req.Header.Set("Accept", "application/octet-stream")
	req.Header.Set("Accept-Encoding", "identity")
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
		if metadata.ETag != "" {
			req.Header.Set("If-Range", metadata.ETag)
		} else if metadata.LastModified != "" {
			req.Header.Set("If-Range", metadata.LastModified)
		}
	}
	client := *u.Client
	// A healthy slow transfer may exceed the metadata client's total timeout.
	client.Timeout = 0
	return client.Do(req)
}
func downloadCause(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	var uerr *url.Error
	if errors.As(err, &uerr) {
		return uerr.Err
	} // Avoid signed URL query strings in logs.
	return err
}
func strongETag(value string) string {
	if len(value) >= 2 && strings.HasPrefix(value, "\"") && strings.HasSuffix(value, "\"") {
		return value
	}
	return ""
}
func validDownloadRange(value string, offset, size int64) bool {
	if !strings.HasPrefix(value, "bytes ") {
		return false
	}
	span, total, ok := strings.Cut(strings.TrimPrefix(value, "bytes "), "/")
	if !ok {
		return false
	}
	start, end, ok := strings.Cut(span, "-")
	if !ok {
		return false
	}
	for _, value := range []string{start, end, total} {
		if value == "" {
			return false
		}
		for _, c := range value {
			if c < '0' || c > '9' {
				return false
			}
		}
	}
	a, e1 := strconv.ParseInt(start, 10, 64)
	b, e2 := strconv.ParseInt(end, 10, 64)
	c, e3 := strconv.ParseInt(total, 10, 64)
	return e1 == nil && e2 == nil && e3 == nil && a == offset && b == size-1 && c == size
}
func verifyDownload(ctx context.Context, path string, update Update) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	buf := make([]byte, 64<<10)
	var total int64
	for {
		if err = ctx.Err(); err != nil {
			return err
		}
		n, readErr := f.Read(buf)
		total += int64(n)
		if total > update.Asset.Size {
			return errors.New("下载超过声明大小，未安装")
		}
		h.Write(buf[:n])
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return readErr
		}
	}
	if total != update.Asset.Size || !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), update.SHA256) {
		return errors.New("更新包 SHA-256 或大小校验失败，未安装；已丢弃缓存")
	}
	return nil
}
func readDownloadMetadata(path string) (downloadMetadata, error) {
	var m downloadMetadata
	info, err := os.Lstat(path)
	if err != nil {
		return m, err
	}
	if !info.Mode().IsRegular() || info.Size() > 16<<10 {
		return m, errors.New("下载缓存元数据无效")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return m, err
	}
	err = json.Unmarshal(b, &m)
	return m, err
}
func writeDownloadMetadata(path string, m downloadMetadata) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if len(b) > 16<<10 {
		return errors.New("下载缓存元数据过大")
	}
	f, err := os.CreateTemp(filepath.Dir(path), strings.TrimSuffix(filepath.Base(path), ".json")+".meta-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, writeErr := f.Write(b)
	err = errors.Join(writeErr, f.Sync(), f.Close())
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
func removeIfPresent(path string) error {
	err := os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
func removeDownloadFiles(base string) error {
	return errors.Join(removeIfPresent(base+".part"), removeIfPresent(base+".json"), removeIfPresent(base+".zip"))
}

// Called with downloads locked. Reserve the full declared size, so concurrent
// transfers cannot exceed the bound just because their files are still small.
func cleanDownloadCache(dir, current string, reserve int64, now time.Time) error {
	type entry struct {
		base     string
		bytes    int64
		modified time.Time
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	groups := make(map[string]*entry)
	for _, item := range entries {
		name := item.Name()
		if !strings.HasPrefix(name, ".download-") {
			continue
		}
		stem := strings.TrimSuffix(name, filepath.Ext(name))
		hash := strings.TrimPrefix(stem, ".download-")
		if len(hash) != 64 {
			continue
		}
		if _, err := hex.DecodeString(hash); err != nil {
			continue
		}
		ext := filepath.Ext(name)
		base := filepath.Join(dir, stem)
		if strings.HasPrefix(ext, ".meta-") {
			if downloads.active[base] == 0 {
				if err = removeIfPresent(filepath.Join(dir, name)); err != nil {
					return err
				}
			}
			continue
		}
		if ext != ".part" && ext != ".json" && ext != ".zip" {
			continue
		}
		info, err := item.Info()
		if err != nil {
			return err
		}
		e := groups[base]
		if e == nil {
			e = &entry{base: base}
			groups[base] = e
		}
		e.bytes += info.Size()
		if info.ModTime().After(e.modified) {
			e.modified = info.ModTime()
		}
	}
	var candidates []*entry
	count, total := 1, reserve
	for base, e := range groups {
		if base == current {
			if now.Sub(e.modified) > downloadCacheAge {
				if err = removeDownloadFiles(base); err != nil {
					return err
				}
			}
			continue
		}
		if downloads.active[base] == 0 && now.Sub(e.modified) > downloadCacheAge {
			if err = removeDownloadFiles(base); err != nil {
				return err
			}
			continue
		}
		if m, readErr := readDownloadMetadata(base + ".json"); readErr == nil && m.Identity.Size > e.bytes && m.Identity.Size <= maxArchiveBytes {
			e.bytes = m.Identity.Size
		}
		count++
		total += e.bytes
		if downloads.active[base] == 0 {
			candidates = append(candidates, e)
		}
	}
	for base, size := range downloads.active {
		if base == current || filepath.Dir(base) != dir {
			continue
		}
		if e := groups[base]; e != nil {
			if size > e.bytes {
				total += size - e.bytes
			}
		} else {
			count++
			total += size
		}
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].modified.Before(candidates[j].modified) })
	for _, e := range candidates {
		if count <= downloadCacheCount && total <= downloadCacheBytes {
			break
		}
		if err = removeDownloadFiles(e.base); err != nil {
			return err
		}
		count--
		total -= e.bytes
	}
	if count > downloadCacheCount || total > downloadCacheBytes {
		return errors.New("下载缓存已满，请等待其他下载结束")
	}
	return nil
}
