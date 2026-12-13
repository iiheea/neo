package kernel

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const logFileLimit = 1 << 20
const logDiskLimit = 5 << 20
const logFileCount = 5

type persistentLog struct {
	At      time.Time `json:"at"`
	Text    string    `json:"text"`
	Count   uint64    `json:"count,omitempty"`
	FirstAt time.Time `json:"first_at,omitempty"`
}
type logFailure struct{ err error }
type logPersistence struct {
	dir         string
	queue       chan persistentLog
	maintenance chan struct{}
	stop, done  chan struct{}
	closing     sync.Once
	retention   atomic.Int32
	dropped     atomic.Uint64
	failure     atomic.Pointer[logFailure]
	secrets     *atomic.Pointer[strings.Replacer]
	onError     func(error)
	onRecover   func()
	onDrop      func(string)
}

var persistedURLs = regexp.MustCompile(`(?i)\b(?:https?|socks5?|vless|vmess|trojan|ss|hysteria2?|hy2)://[^\s<>"']+`)
var persistedUUID = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
var persistedIPv4 = regexp.MustCompile(`\b(?:[0-9]{1,3}\.){3}[0-9]{1,3}\b`)
var persistedIPv6 = regexp.MustCompile(`(?:\[(?:[0-9A-Fa-f]*:){2,}[0-9A-Fa-f:.]*(?:%[0-9A-Za-z_.-]+)?\]|(?:[0-9A-Fa-f]*:){2,}[0-9A-Fa-f:.]*(?:%[0-9A-Za-z_.-]+)?)`)
var persistedCredentials = regexp.MustCompile(`(?i)("?(?:password|passwd|token|auth|authorization|uuid|privatekey|publickey|shortid|secret|密码|密钥)"?\s*[:=]\s*)(?:"[^"\r\n]*"|'[^'\r\n]*'|[^\s,;}]+)`)
var persistedBearer = regexp.MustCompile(`(?i)\b(?:Bearer|Basic)\s+[A-Za-z0-9+/_.=-]+`)

func sanitizePersistentLog(text string, secrets *strings.Replacer) string {
	text = sanitizeLocalLog(text, secrets)
	text = persistedIPv6.ReplaceAllStringFunc(text, func(candidate string) string {
		if address, err := netip.ParseAddr(strings.Trim(candidate, "[]")); err == nil && address.Is6() {
			return "[地址已隐藏]"
		}
		return candidate
	})
	text = persistedIPv4.ReplaceAllStringFunc(text, func(candidate string) string {
		if address, err := netip.ParseAddr(candidate); err == nil && address.Is4() {
			return "[地址已隐藏]"
		}
		return candidate
	})
	return text
}

// Source: Neo.Core/Diagnostics/LogRedactor.cs. Local troubleshooting keeps
// addresses and timestamps; apply address redaction at the export boundary.
// Authentication and configured secrets remain protected in every view.
func sanitizeLocalLog(text string, secrets *strings.Replacer) string {
	if secrets != nil {
		text = secrets.Replace(text)
	}
	text = persistedURLs.ReplaceAllString(text, "[链接已隐藏]")
	text = persistedUUID.ReplaceAllString(text, "[标识已隐藏]")
	text = persistedBearer.ReplaceAllString(text, "[认证已隐藏]")
	text = persistedCredentials.ReplaceAllString(text, "${1}[已隐藏]")
	return truncateLog(text)
}

func RedactLogForExport(text string) string { return sanitizePersistentLog(text, nil) }

func truncateLog(text string) string {
	count := 0
	for i := range text {
		if count == maxLogRunes {
			return text[:i] + "…"
		}
		count++
	}
	return text
}

func (m *Manager) SetLogSecrets(values []string) {
	seen := make(map[string]bool, len(values))
	pairs := make([]string, 0, len(values)*2)
	values = append([]string(nil), values...)
	sort.SliceStable(values, func(i, j int) bool { return len(values[i]) > len(values[j]) })
	for _, v := range values {
		if v != "" && !seen[v] {
			seen[v] = true
			pairs = append(pairs, v, "[已隐藏]")
		}
	}
	if len(pairs) == 0 {
		m.logSecrets.Store(nil)
		return
	}
	m.logSecrets.Store(strings.NewReplacer(pairs...))
}

// EnableLogPersistence is called once by the normal controller before any
// networking starts. Preview/read-only/probe controllers never call it.
func (m *Manager) EnableLogPersistence(days int) error {
	if days != 7 && days != 15 && days != 30 {
		return fmt.Errorf("日志保留天数无效")
	}
	p := &logPersistence{dir: filepath.Join(m.dir, "kernel-logs"), queue: make(chan persistentLog, 256), maintenance: make(chan struct{}, 1), stop: make(chan struct{}), done: make(chan struct{}), secrets: &m.logSecrets}
	p.retention.Store(int32(days))
	if err := os.MkdirAll(p.dir, 0700); err != nil {
		return err
	}
	if err := p.prune(time.Now()); err != nil {
		return err
	}
	if err := p.repairCrashTails(); err != nil {
		return err
	}
	m.mu.Lock()
	if m.persistence != nil {
		m.mu.Unlock()
		return fmt.Errorf("日志持久化已启用")
	}
	// The in-memory ring belongs to this process session only. Historical
	// files remain bounded on disk, but are never replayed as current events.
	m.persistence = p
	m.mu.Unlock()
	p.onError = func(err error) { m.Log("本地日志保存失败，现有文件已保留：" + err.Error()) }
	p.onRecover = func() { m.Log("本地日志写盘已恢复") }
	p.onDrop = func(message string) { m.recordLog(message, false) }
	go p.run()
	return nil
}

func (m *Manager) UpdateLogRetention(days int) {
	if days != 7 && days != 15 && days != 30 {
		return
	}
	m.mu.Lock()
	p := m.persistence
	m.mu.Unlock()
	if p != nil {
		p.retention.Store(int32(days))
		select {
		case p.maintenance <- struct{}{}:
		default:
		}
	}
}

func (m *Manager) PruneLogHistory() {
	m.mu.Lock()
	p := m.persistence
	m.mu.Unlock()
	if p != nil {
		select {
		case p.maintenance <- struct{}{}:
		default:
		}
	}
}

func (p *logPersistence) enqueue(log Log) {
	select {
	case <-p.stop:
		return
	default:
	}
	// Keep the existing stricter on-disk privacy policy. Do not redact the
	// live UI in order to prepare this separate persistence record.
	var secrets *strings.Replacer
	if p.secrets != nil {
		secrets = p.secrets.Load()
	}
	r := persistentLog{At: log.At, Text: sanitizePersistentLog(log.Text, secrets), Count: log.Count, FirstAt: log.FirstAt}
	select {
	case p.queue <- r:
	case <-p.stop:
	default:
		p.dropped.Add(1)
	}
}

func (p *logPersistence) close() { p.closing.Do(func() { close(p.stop) }); <-p.done }

func (p *logPersistence) run() {
	defer close(p.done)
	for {
		var batch []persistentLog
		select {
		case r := <-p.queue:
			batch = append(batch, r)
		case <-p.stop:
			p.drainAndWrite(nil)
			return
		case <-p.maintenance:
			if err := p.prune(time.Now()); err != nil {
				if p.failure.CompareAndSwap(nil, &logFailure{err: err}) && p.onError != nil {
					p.onError(err)
				}
			}
			continue
		}
		timer := time.NewTimer(100 * time.Millisecond)
	collect:
		for len(batch) < 64 {
			select {
			case r := <-p.queue:
				batch = append(batch, r)
			case <-timer.C:
				break collect
			case <-p.stop:
				timer.Stop()
				p.drainAndWrite(batch)
				return
			}
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		p.write(batch)
	}
}

func (p *logPersistence) drainAndWrite(batch []persistentLog) {
	for {
		select {
		case r := <-p.queue:
			batch = append(batch, r)
			if len(batch) >= 64 {
				p.write(batch)
				batch = nil
			}
		default:
			if len(batch) > 0 || p.dropped.Load() > 0 {
				p.write(batch)
			}
			return
		}
	}
}

func (p *logPersistence) write(batch []persistentLog) {
	if count := p.dropped.Swap(0); count > 0 {
		message := fmt.Sprintf("日志写盘队列已满，有 %d 条记录未能保存", count)
		batch = append(batch, persistentLog{At: time.Now(), Text: message})
		if p.onDrop != nil {
			p.onDrop(message)
		}
	}
	if err := p.append(batch, time.Now()); err != nil {
		if p.failure.CompareAndSwap(nil, &logFailure{err: err}) && p.onError != nil {
			p.onError(err)
		}
	} else if p.failure.Swap(nil) != nil && p.onRecover != nil {
		p.onRecover()
	}
}

type diskLogFile struct {
	name     string
	size     int64
	modified time.Time
}

func (p *logPersistence) files() ([]diskLogFile, error) {
	entries, err := os.ReadDir(p.dir)
	if err != nil {
		return nil, err
	}
	files := make([]diskLogFile, 0, logFileCount+1)
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), "kernel-") || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			return nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		files = append(files, diskLogFile{e.Name(), info.Size(), info.ModTime()})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].name < files[j].name })
	return files, nil
}

func (p *logPersistence) prune(now time.Time) error {
	files, err := p.files()
	if err != nil {
		return err
	}
	cutoff := now.Add(-time.Duration(p.retention.Load()) * 24 * time.Hour)
	kept := files[:0]
	var total int64
	for _, f := range files {
		if f.modified.Before(cutoff) || f.size > logFileLimit {
			if err := os.Remove(filepath.Join(p.dir, f.name)); err != nil {
				return err
			}
			continue
		}
		kept = append(kept, f)
		total += f.size
	}
	for len(kept) > logFileCount || total > logDiskLimit {
		f := kept[0]
		if err := os.Remove(filepath.Join(p.dir, f.name)); err != nil {
			return err
		}
		total -= f.size
		kept = kept[1:]
	}
	return nil
}

func (p *logPersistence) append(batch []persistentLog, now time.Time) error {
	if len(batch) == 0 {
		return nil
	}
	var buffer bytes.Buffer
	for _, r := range batch {
		b, err := json.Marshal(r)
		if err != nil {
			return err
		}
		buffer.Write(b)
		buffer.WriteByte('\n')
	}
	if buffer.Len() > logFileLimit {
		return fmt.Errorf("日志批次超过文件上限")
	}
	files, err := p.files()
	if err != nil {
		return err
	}
	prefix := "kernel-" + now.Format("20060102") + "-"
	name := prefix + "000001.jsonl"
	index := 1
	if len(files) > 0 {
		last := files[len(files)-1]
		if strings.HasPrefix(last.name, prefix) {
			name = last.name
			fmt.Sscanf(strings.TrimSuffix(strings.TrimPrefix(name, prefix), ".jsonl"), "%d", &index)
			if last.size+int64(buffer.Len()) > logFileLimit {
				index++
				name = fmt.Sprintf("%s%06d.jsonl", prefix, index)
			}
		}
	}
	f, err := os.OpenFile(filepath.Join(p.dir, name), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, writeErr := f.Write(buffer.Bytes())
	if writeErr == nil {
		writeErr = f.Sync()
	}
	closeErr := f.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	return p.prune(now)
}

// Preserve all complete lines before an interrupted write. Appending without
// this repair would join the first new record to a broken final JSON object.
func (p *logPersistence) repairCrashTails() error {
	files, err := p.files()
	if err != nil {
		return err
	}
	for _, entry := range files {
		if entry.size == 0 {
			continue
		}
		f, err := os.OpenFile(filepath.Join(p.dir, entry.name), os.O_RDWR, 0600)
		if err != nil {
			return err
		}
		var final [1]byte
		_, err = f.ReadAt(final[:], entry.size-1)
		if err != nil {
			f.Close()
			return err
		}
		if final[0] == '\n' {
			f.Close()
			continue
		}
		end := entry.size
		complete := int64(0)
		chunk := make([]byte, 8192)
		for end > 0 {
			start := max(int64(0), end-int64(len(chunk)))
			count := int(end - start)
			if _, err = f.ReadAt(chunk[:count], start); err != nil {
				f.Close()
				return err
			}
			if index := bytes.LastIndexByte(chunk[:count], '\n'); index >= 0 {
				complete = start + int64(index) + 1
				break
			}
			end = start
		}
		if err = f.Truncate(complete); err == nil {
			err = f.Sync()
		}
		closeErr := f.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return nil
}
