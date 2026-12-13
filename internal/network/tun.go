package network

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"rain/internal/logstream"
	"rain/internal/platform"
)

type tunSession struct {
	cmd             *exec.Cmd
	done            chan struct{}
	release         func()
	dir             string
	err             error
	lease           tunLease
	guidWriteFailed bool
	removeAdapter   func(context.Context, string, string) error
}

// TUN owns only the bridge process and the exact Rain-TUN adapter created by
// that process. It never scans for, disables or deletes another client's TUN.
type TUN struct {
	mu        sync.Mutex
	dir       string
	log       func(string)
	session   *tunSession
	lastError error
	// Set only by explicit, same-package startup diagnostics. No polling,
	// extra logs or network requests are added to ordinary sessions.
	startupTrace func(string, time.Duration)
}

func NewTUN(dir string, log func(string)) *TUN {
	if log == nil {
		log = func(string) {}
	}
	return &TUN{dir: dir, log: log}
}

func (t *TUN) Running() bool { t.mu.Lock(); defer t.mu.Unlock(); return t.runningLocked() }
func (t *TUN) runningLocked() bool {
	if t.session == nil {
		return false
	}
	select {
	case <-t.session.done:
		return false
	default:
		return true
	}
}
func (t *TUN) Done() <-chan struct{} {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.session != nil {
		return t.session.done
	}
	ch := make(chan struct{})
	close(ch)
	return ch
}
func (t *TUN) LastError() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.session != nil {
		select {
		case <-t.session.done:
			return t.session.err
		default:
		}
	}
	return t.lastError
}

func adapterExists(name string) (bool, error) {
	id, err := adapterGUID(name)
	return id != "", err
}

// Recover retries a stopped session only through the object that actually
// joined its child. A live journal alone is never evidence of ownership.
func (t *TUN) Recover(ctx context.Context) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.runningLocked() {
		return fmt.Errorf("请先断开 TUN")
	}
	return t.recoverLocked(ctx)
}

func (t *TUN) recoverLocked(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if t.session != nil {
		if err := t.stopLocked(ctx); err != nil {
			return err
		}
	}
	return CleanupTUN(ctx, t.dir)
}

func (t *TUN) Start(ctx context.Context, o TUNOptions) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	var lastStage time.Time
	if t.startupTrace != nil {
		lastStage = time.Now()
	}
	stage := func(name string) {
		if t.startupTrace != nil {
			now := time.Now()
			t.startupTrace(name, now.Sub(lastStage))
			lastStage = now
		}
	}
	if t.runningLocked() {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !Elevated() {
		return fmt.Errorf("启用 TUN 需要管理员权限")
	}
	if err := t.recoverLocked(ctx); err != nil {
		return err
	}
	stage("cleanup")
	o.InterfaceName = tunAdapterName(t.dir)
	existing, _, err := lookupStartingTUNAdapter(o.InterfaceName)
	if err != nil {
		return err
	}
	if existing != "" {
		return fmt.Errorf("无法确认 %s 网卡空闲，已保留原网卡", o.InterfaceName)
	}
	stage("adapter_absence")
	if o.NodeServer != "" && net.ParseIP(o.NodeServer) == nil {
		resolveCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		addresses, resolveErr := net.DefaultResolver.LookupIP(resolveCtx, "ip", o.NodeServer)
		cancel()
		if resolveErr != nil {
			return fmt.Errorf("节点服务器地址解析失败，未启用 TUN：%w", resolveErr)
		}
		for _, address := range addresses {
			o.ResolvedServers = append(o.ResolvedServers, address.String())
		}
	}
	stage("node_resolve")
	if info, e := os.Stat(o.Binary); e != nil || info.IsDir() {
		return fmt.Errorf("找不到 TUN 所需的 sing-box 内核")
	}
	if err = os.MkdirAll(t.dir, 0700); err != nil {
		return err
	}
	dir, err := os.MkdirTemp(t.dir, "tun-session-")
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			os.RemoveAll(dir)
		}
	}()
	cfg, err := t.prepareConfig(ctx, dir, o)
	stage("prepare_config")
	if err != nil {
		return err
	}
	path := filepath.Join(dir, "config.json")
	if err = os.WriteFile(path, cfg, 0600); err != nil {
		return err
	}
	checkCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	check := exec.CommandContext(checkCtx, o.Binary, "check", "-c", path)
	check.Dir = filepath.Dir(o.Binary)
	platform.HideCommand(check)
	output, err := platform.OwnedCombinedOutput(check)
	cancel()
	stage("config_check")
	if err != nil {
		return fmt.Errorf("TUN 配置校验失败：%s", boundedOutput(output))
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	started, err := currentProcessStarted()
	if err != nil {
		return err
	}
	lease := tunLease{PID: os.Getpid(), Started: started, AdapterName: o.InterfaceName, SessionDir: dir}
	if err = saveTunLease(t.dir, lease); err != nil {
		return err
	}
	defer func() {
		if !committed {
			if err := removeMatchingTunLease(t.dir, lease); err != nil {
				t.log("TUN 恢复记录清理失败：" + err.Error())
			}
		}
	}()
	cmd := exec.Command(o.Binary, "run", "-c", path)
	cmd.Dir = filepath.Dir(o.Binary)
	configureBridgeCommand(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = cmd.Stdout
	if err = cmd.Start(); err != nil {
		return fmt.Errorf("TUN 接管层启动失败：%w", err)
	}
	// Once a process can have created an adapter, retain its journal until
	// cleanup is verified, including a failure to attach the Job Object.
	committed = true
	release, err := platform.OwnProcess(cmd.Process.Pid)
	if err != nil {
		cmd.Process.Kill()
		cmd.Wait()
		cleanupErr := cleanupOwnedTUN(context.WithoutCancel(ctx), lease.AdapterName, "")
		if cleanupErr == nil {
			if cleanupErr = os.RemoveAll(dir); cleanupErr == nil {
				cleanupErr = removeMatchingTunLease(t.dir, lease)
			}
		}
		return errors.Join(fmt.Errorf("TUN 退出保护建立失败：%w", err), cleanupErr)
	}
	var releaseOnce sync.Once
	s := &tunSession{cmd: cmd, done: make(chan struct{}), release: func() { releaseOnce.Do(release) }, dir: dir, lease: lease, removeAdapter: cleanupOwnedTUN}
	t.session = s
	stage("process_start")
	go func() {
		if err := logstream.Read(stdout, func(line string) { t.log("[TUN] " + line) }); err != nil {
			t.log("TUN 输出读取中断：" + err.Error())
		}
		s.err = cmd.Wait()
		close(s.done)
	}()
	readyCtx, readyCancel := context.WithTimeout(ctx, 8*time.Second)
	defer readyCancel()
	tick := time.NewTicker(60 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-s.done:
			t.lastError = fmt.Errorf("TUN 接管层提前退出，请查看日志")
			cleanErr := t.stopLocked(context.Background())
			return errors.Join(t.lastError, cleanErr)
		case <-readyCtx.Done():
			t.lastError = fmt.Errorf("TUN 接管层启动未完成：%w", readyCtx.Err())
			cleanErr := t.stopLocked(context.Background())
			return errors.Join(t.lastError, cleanErr)
		case <-tick.C:
			guid, ready, e := lookupStartingTUNAdapter(o.InterfaceName)
			if e != nil {
				t.lastError = e
				return errors.Join(e, t.stopLocked(context.Background()))
			}
			if guid != "" {
				if s.lease.AdapterGUID != "" && !sameAdapterID(s.lease.AdapterGUID, guid) {
					t.lastError = fmt.Errorf("TUN 网卡在启动时已更换")
					return errors.Join(t.lastError, t.stopLocked(context.Background()))
				}
				if s.lease.AdapterGUID == "" {
					s.lease.AdapterGUID = guid
					if e = saveTunLease(t.dir, s.lease); e != nil {
						s.guidWriteFailed = true
						t.lastError = e
						return errors.Join(e, t.stopLocked(context.Background()))
					}
				}
				if !ready {
					continue
				}
				// Address and DNS registration alone cannot prove the data path.
				stage("adapter_ready")
				err := waitTUNDNSReadiness(readyCtx, s.done, tunUDPResolver("172.19.8.2:53"), net.DefaultResolver, t.log)
				stage("dns_ready")
				if err == nil {
					err = waitTUNTrafficReadiness(readyCtx, s.done, t.log)
					stage("https_ready")
				}
				if err != nil {
					readyCancel()
					t.log("[TUN] 实际通路就绪检查失败：" + err.Error())
					message := "TUN 通路未就绪，请查看日志"
					if errors.Is(err, context.Canceled) {
						message = "TUN 启动已取消"
					} else if errors.Is(err, errTUNExitedDuringReadiness) {
						message = "TUN 接管层提前退出，请查看日志"
					}
					t.lastError = &tunStartupFailure{message: message, cause: err}
					return errors.Join(t.lastError, t.stopLocked(context.Background()))
				}
				t.lastError = nil
				return nil
			}
		}
	}
}

func boundedOutput(b []byte) string {
	const limit = 1600
	b = bytes.TrimSpace(b)
	// Include enough lookahead to distinguish an incomplete last character
	// from invalid bytes emitted by a child process.
	v := strings.ToValidUTF8(string(b[:min(len(b), limit+utf8.UTFMax-1)]), "\ufffd")
	if len(v) <= limit {
		return v
	}
	end := limit
	for !utf8.RuneStart(v[end]) {
		end--
	}
	return v[:end]
}

func (t *TUN) Stop(ctx context.Context) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.stopLocked(ctx)
}
func (t *TUN) stopLocked(ctx context.Context) error {
	s := t.session
	if s == nil {
		return nil
	}
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	select {
	case <-s.done:
	default:
		if s.lease.AdapterGUID != "" && requestBridgeShutdown(s.cmd) {
			select {
			case <-s.done:
			case <-time.After(750 * time.Millisecond):
				s.cmd.Process.Kill()
			}
		} else {
			s.cmd.Process.Kill()
		}
	}
	// Even when the caller cancels, the owner must join its process before
	// returning. A terminated child cannot leave a route helper running.
	select {
	case <-s.done:
	case <-deadline.C:
		s.release()
		return fmt.Errorf("TUN 接管进程尚未退出，请重试停止")
	}
	s.release()
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 8*time.Second)
	defer cancel()
	journal := s.lease
	if s.guidWriteFailed {
		// Only the initial write committed. Retain the observed GUID when
		// checking the actual adapter, even during this rollback.
		journal.AdapterGUID = ""
	}
	if err := checkTunLease(t.dir, journal); err != nil {
		return err
	}
	if err := s.removeAdapter(cleanupCtx, s.lease.AdapterName, s.lease.AdapterGUID); err != nil {
		t.lastError = err
		return err
	}
	if err := checkTunLease(t.dir, journal); err != nil {
		return err
	}
	if err := os.RemoveAll(s.dir); err != nil {
		return err
	}
	if err := removeMatchingTunLease(t.dir, journal); err != nil {
		return err
	}
	t.session = nil
	return nil
}
