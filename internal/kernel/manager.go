package kernel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"rain/internal/logstream"
	"rain/internal/model"
	"rain/internal/platform"
)

type Phase int

const (
	Idle Phase = iota
	Starting
	Running
	Stopping
)

type Status struct {
	Phase         Phase
	NodeID, Error string
	Since         time.Time
}
type Log struct {
	ID      uint64
	At      time.Time
	Text    string
	Count   uint64
	FirstAt time.Time
}

func (l Log) DisplayText() string {
	if l.Count > 1 {
		return fmt.Sprintf("%s（累计 %d 次）", l.Text, l.Count)
	}
	return l.Text
}

const maxLogRecords = 120
const maxLogRunes = 600

type Manager struct {
	mu               sync.Mutex
	status           Status
	logRing          [maxLogRecords]Log
	logRepeatable    [maxLogRecords]bool
	logQueuedCounts  [maxLogRecords]uint64
	logStart, logLen int
	logSnapshot      []Log
	snapshotVersion  uint64
	cancel           context.CancelFunc
	done             chan struct{}
	wake             func()
	dir              string
	logVersion       uint64
	telemetryEnabled bool
	telemetry        Telemetry
	usage            usageLedger
	persistence      *logPersistence
	logSecrets       atomic.Pointer[strings.Replacer]
	direct           bool
	statsOnly        bool
	statsPort        int
	diagnosticRoute  *DiagnosticRouteContext
	forwardLog       func(string)
	relay            *relayedSession
}

func New(dir string, wake func()) *Manager { return &Manager{dir: dir, wake: wake} }
func (m *Manager) Snapshot() (Status, []Log) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.status, append([]Log(nil), m.logsLocked()...)
}
func (m *Manager) Log(text string) {
	if m.forwardLog != nil {
		m.forwardLog(text)
		return
	}
	text, repeatable := normalizeKernelLog(text)
	if ignoreRoutineKernelLog(text) {
		return
	}
	m.recordLogMessage(sanitizeLocalLog(text, m.logSecrets.Load()), true, repeatable)
}

// UI records retain ordinary diagnostic addresses; export and disk redaction
// are applied separately, while configured credentials stay hidden everywhere.
// Disk-queue loss reports use persist=false to avoid feeding their own queue.
func (m *Manager) recordLog(text string, persist bool) {
	m.recordLogMessage(text, persist, false)
}

func (m *Manager) recordLogMessage(text string, persist, repeatable bool) {
	m.mu.Lock()
	now := time.Now()
	if repeatable {
		for offset := m.logLen - 1; offset >= 0; offset-- {
			index := (m.logStart + offset) % maxLogRecords
			previous := &m.logRing[index]
			if m.logRepeatable[index] && previous.Text == text && now.Sub(previous.At) < time.Minute {
				previous.Count++
				previous.At = now
				publish := logRepeatMilestone(previous.Count)
				if publish {
					m.logVersion++
				}
				if publish && persist && m.persistence != nil {
					m.persistence.enqueue(*previous)
					m.logQueuedCounts[index] = previous.Count
				}
				m.mu.Unlock()
				if publish {
					m.wake()
				}
				return
			}
		}
	}
	m.logVersion++
	index := (m.logStart + m.logLen) % maxLogRecords
	if m.logLen == maxLogRecords {
		m.flushLogAggregateLocked(index)
		m.logStart = (m.logStart + 1) % maxLogRecords
	} else {
		m.logLen++
	}
	record := Log{ID: m.logVersion, At: now, FirstAt: now, Text: text, Count: 1}
	m.logRing[index] = record
	m.logRepeatable[index] = repeatable
	m.logQueuedCounts[index] = 0
	if persist && m.persistence != nil {
		m.persistence.enqueue(record)
		m.logQueuedCounts[index] = record.Count
	}
	m.mu.Unlock()
	m.wake()
}
func (m *Manager) ClearLogs() {
	m.mu.Lock()
	for offset := range m.logLen {
		m.flushLogAggregateLocked((m.logStart + offset) % maxLogRecords)
	}
	m.logRing = [maxLogRecords]Log{}
	m.logRepeatable = [maxLogRecords]bool{}
	m.logQueuedCounts = [maxLogRecords]uint64{}
	m.logStart, m.logLen = 0, 0
	m.logSnapshot = nil
	m.logVersion++
	m.mu.Unlock()
	m.wake()
}

// One immutable snapshot per consumer poll, rather than per incoming line.
// Published arrays are never reused: a paused UI can safely retain its view.
func (m *Manager) logsLocked() []Log {
	if m.snapshotVersion != m.logVersion {
		m.logSnapshot = make([]Log, m.logLen)
		for i := range m.logLen {
			m.logSnapshot[i] = m.logRing[(m.logStart+i)%maxLogRecords]
		}
		m.snapshotVersion = m.logVersion
	}
	return m.logSnapshot
}

// Published log slices are immutable; telemetry ticks reuse the same snapshot.
func (m *Manager) SnapshotSince(version uint64, previous []Log) (Status, []Log, uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if version != m.logVersion {
		previous = m.logsLocked()
	}
	return m.status, previous, m.logVersion
}

func (m *Manager) Start(n model.Node, s model.Settings) error {
	return m.start(n, s, nil)
}

func (m *Manager) StartWithOptions(n model.Node, s model.Settings, options Options) error {
	return m.start(n, s, &options)
}

func (m *Manager) start(n model.Node, s model.Settings, options *Options) error {
	if err := s.Validate(); err != nil {
		return err
	}
	m.mu.Lock()
	if m.status.Phase != Idle {
		m.mu.Unlock()
		return errors.New("请等待当前连接操作完成")
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	m.done = make(chan struct{})
	m.status = Status{Phase: Starting, NodeID: n.ID}
	m.diagnosticRoute = nil
	m.mu.Unlock()
	m.wake()
	go m.run(ctx, n, s, options)
	return nil
}

func (m *Manager) run(ctx context.Context, n model.Node, s model.Settings, options *Options) {
	if !m.direct && options != nil && !s.TUN {
		m.runRelayed(ctx, n, s, *options)
		return
	}
	m.runDirect(ctx, n, s, options)
}

func (m *Manager) runDirect(ctx context.Context, n model.Node, s model.Settings, options *Options) {
	callerContext := ctx
	var result error
	defer func() {
		m.mu.Lock()
		m.status = Status{}
		m.diagnosticRoute = nil
		if result != nil && callerContext.Err() == nil {
			m.status.Error = result.Error()
		}
		m.cancel = nil
		done := m.done
		m.mu.Unlock()
		if result != nil && callerContext.Err() == nil {
			m.Log(result.Error())
		} else {
			m.Log("本地代理已停止")
		}
		close(done)
	}()
	fail := func(err error) { result = err }
	m.mu.Lock()
	observing := m.telemetryEnabled || m.statsOnly
	m.mu.Unlock()
	ctx, cancelSession := context.WithCancel(ctx)
	var sampleDone chan struct{}
	defer func() {
		cancelSession()
		if sampleDone != nil {
			<-sampleDone
		}
		if m.telemetryEnabled {
			if err := m.usage.save(m.dir, true); err != nil {
				m.Log("用量保存失败，原文件保留：" + err.Error())
			}
			m.mu.Lock()
			m.telemetry.Traffic = Traffic{Version: m.telemetry.Traffic.Version + 1}
			m.mu.Unlock()
		}
	}()
	if strings.TrimSpace(s.KernelPath) == "" {
		fail(errors.New("请先在设置中选择 Xray 内核"))
		return
	}
	info, err := os.Stat(s.KernelPath)
	if err != nil || info.IsDir() {
		fail(errors.New("找不到 Xray 内核，请重新选择文件"))
		return
	}
	statsPort := 0
	if observing {
		// Hold the public ports while choosing the API port so the latter can
		// never collide with an inbound. Xray owns both public listeners directly.
		var reserved []net.Listener
		defer func() {
			for _, l := range reserved {
				l.Close()
			}
		}()
		for _, p := range []int{s.SOCKSPort, s.HTTPPort, 0} {
			l, e := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(p))
			if e != nil {
				fail(fmt.Errorf("本地端口 %d 不可用，请在设置中更换：%w", p, e))
				return
			}
			reserved = append(reserved, l)
		}
		statsPort = reserved[2].Addr().(*net.TCPAddr).Port
		m.mu.Lock()
		m.statsPort = statsPort
		m.mu.Unlock()
		for _, l := range reserved {
			l.Close()
		}
	}
	cfg, err := Config(n, s)
	if options != nil {
		cfg, err = ConfigWithOptions(n, s, *options)
	}
	if err == nil && observing {
		cfg, err = withStats(cfg, statsPort)
	}
	if err != nil {
		fail(err)
		return
	}
	for _, port := range []int{s.SOCKSPort, s.HTTPPort} {
		l, err := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(port))
		if err != nil {
			fail(fmt.Errorf("本地端口 %d 已被占用，请在设置中更换", port))
			return
		}
		l.Close()
	}
	if err := os.MkdirAll(m.dir, 0700); err != nil {
		fail(err)
		return
	}
	dir, err := os.MkdirTemp(m.dir, "session-")
	if err != nil {
		fail(err)
		return
	}
	defer os.RemoveAll(dir) // Always the exact directory just created above.
	configPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(configPath, cfg, 0600); err != nil {
		fail(err)
		return
	}
	// Session cancellation stops sampling first. Keep the process alive
	// for the bounded final stats read, then explicitly terminate and wait.
	processContext, cancelProcess := context.WithCancel(context.Background())
	defer cancelProcess()
	cmd := exec.CommandContext(processContext, s.KernelPath, "run", "-config", configPath)
	cmd.Dir = filepath.Dir(s.KernelPath)
	platform.HideCommand(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		fail(err)
		return
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		fail(errors.New("Xray 启动失败，请检查所选文件"))
		return
	}
	release, err := platform.OwnProcess(cmd.Process.Pid)
	if err != nil {
		cmd.Process.Kill()
		cmd.Wait()
		fail(errors.New("无法建立内核退出保护，已停止启动"))
		return
	}
	defer release()
	var scan sync.WaitGroup
	scan.Add(1)
	go func() {
		defer scan.Done()
		err := logstream.Read(stdout, func(line string) {
			for _, secret := range []string{n.UUID, n.Password, n.Auth, n.CertPin} {
				if len(secret) > 3 {
					line = strings.ReplaceAll(line, secret, "[已隐藏]")
				}
			}
			m.Log(line)
		})
		if err != nil && ctx.Err() == nil {
			m.Log("内核输出读取中断：" + err.Error())
		}
	}()
	exit := make(chan error, 1)
	go func() { scan.Wait(); exit <- cmd.Wait() }()
	ready := false
	deadline := time.NewTimer(6 * time.Second)
	tick := time.NewTicker(80 * time.Millisecond)
	defer deadline.Stop()
	defer tick.Stop()
startup:
	for {
		select {
		case <-ctx.Done():
			cmd.Process.Kill()
			<-exit
			return
		case <-exit:
			fail(errors.New("内核提前退出，请查看运行记录"))
			return
		case <-deadline.C:
			cmd.Process.Kill()
			<-exit
			fail(errors.New("内核启动超时，未建立本地监听"))
			return
		case <-tick.C:
			if socksReady(ctx, s.SOCKSPort) {
				ready = true
				break startup
			}
		}
	}
	if ready {
		if m.telemetryEnabled {
			sampleDone = make(chan struct{})
			go m.sampleLoop(ctx, statsPort, sampleDone)
		}
		m.mu.Lock()
		if ctx.Err() == nil {
			m.status.Phase = Running
			m.status.Since = time.Now()
			m.diagnosticRoute = diagnosticRouteFromConfig(cfg)
		}
		m.mu.Unlock()
		m.Log("本地代理已启动；互联网连通性尚未验证")
	}
	select {
	case <-ctx.Done():
		if sampleDone != nil {
			<-sampleDone
			sampleDone = nil
		}
		cmd.Process.Kill()
		<-exit
	case <-exit:
		fail(errors.New("内核意外退出，请查看运行记录"))
	}
}

func socksReady(ctx context.Context, port int) bool {
	c, err := (&net.Dialer{Timeout: 100 * time.Millisecond}).DialContext(ctx, "tcp4", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		return false
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(150 * time.Millisecond))
	if _, err = c.Write([]byte{5, 1, 0}); err != nil {
		return false
	}
	b := make([]byte, 2)
	_, err = io.ReadFull(c, b)
	return err == nil && b[0] == 5 && b[1] == 0
}

func (m *Manager) Stop() {
	m.mu.Lock()
	if m.cancel != nil {
		m.status.Phase = Stopping
		m.cancel()
	}
	m.mu.Unlock()
	m.wake()
}

func (m *Manager) Close() {
	m.mu.Lock()
	cancel, done := m.cancel, m.done
	if cancel != nil {
		m.status.Phase = Stopping
		cancel()
	}
	m.mu.Unlock()
	if done != nil {
		<-done
	}
	m.mu.Lock()
	persistence := m.persistence
	for offset := range m.logLen {
		m.flushLogAggregateLocked((m.logStart + offset) % maxLogRecords)
	}
	m.mu.Unlock()
	if persistence != nil {
		persistence.close()
	}
}
