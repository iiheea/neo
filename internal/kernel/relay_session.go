package kernel

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"time"

	"rain/internal/model"
)

type coreSlot struct {
	core   *Manager
	target *relayTarget
	since  time.Time
}
type relayedSession struct {
	mu                 sync.Mutex
	ctx                context.Context
	hub                *relayHub
	active, retiring   *coreSlot
	prepared           *PreparedSwitch
	preparing, closing bool
	jobs               sync.WaitGroup
	stats              relayCounters
	dir                string
	changed            chan struct{}
}

func freeSlotSettings(s model.Settings) (model.Settings, error) {
	a, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		return s, e
	}
	defer a.Close()
	b, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		return s, e
	}
	defer b.Close()
	s.SOCKSPort = a.Addr().(*net.TCPAddr).Port
	s.HTTPPort = b.Addr().(*net.TCPAddr).Port
	return s, nil
}
func (m *Manager) newSlot(r *relayedSession, n model.Node, s model.Settings, o Options) (*coreSlot, error) {
	s, e := freeSlotSettings(s)
	if e != nil {
		return nil, e
	}
	dir, e := os.MkdirTemp(r.dir, "slot-")
	if e != nil {
		return nil, e
	}
	child := New(dir, func() {
		select {
		case r.changed <- struct{}{}:
		default:
		}
		m.wake()
	})
	child.direct, child.statsOnly, child.forwardLog = true, m.telemetryEnabled, m.Log
	if e = child.StartWithOptions(n, s, o); e != nil {
		os.RemoveAll(dir)
		return nil, e
	}
	return &coreSlot{core: child, target: &relayTarget{socks: s.SOCKSPort, http: s.HTTPPort}}, nil
}
func awaitSlot(ctx context.Context, slot *coreSlot) error {
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		s, _, _ := slot.core.SnapshotSince(0, nil)
		if s.Phase == Running {
			return nil
		}
		if s.Phase == Idle {
			return fmt.Errorf("候选内核未就绪：%s", s.Error)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
}
func closeSlot(slot *coreSlot) {
	if slot != nil {
		slot.core.Close()
		os.RemoveAll(slot.core.dir)
	}
}

func (m *Manager) runRelayed(ctx context.Context, n model.Node, s model.Settings, o Options) {
	var result error
	defer func() {
		m.mu.Lock()
		m.relay = nil
		m.status = Status{}
		if result != nil && ctx.Err() == nil {
			m.status.Error = result.Error()
		}
		m.cancel = nil
		done := m.done
		m.mu.Unlock()
		if result != nil && ctx.Err() == nil {
			m.Log(result.Error())
		} else {
			m.Log("连接已断开；内核已停止")
		}
		close(done)
	}()
	hub, e := newRelayHub(s.SOCKSPort, s.HTTPPort)
	if e != nil {
		result = fmt.Errorf("本地代理端口不可用：%w", e)
		return
	}
	defer hub.close()
	if e = os.MkdirAll(m.dir, 0700); e != nil {
		result = e
		return
	}
	dir, e := os.MkdirTemp(m.dir, "relay-session-")
	if e != nil {
		result = e
		return
	}
	defer os.RemoveAll(dir)
	sessionCtx, cancelSession := context.WithCancel(ctx)
	r := &relayedSession{ctx: sessionCtx, hub: hub, dir: dir, changed: make(chan struct{}, 1)}
	defer func() {
		cancelSession()
		r.mu.Lock()
		r.closing = true
		r.mu.Unlock()
		r.jobs.Wait()
		r.mu.Lock()
		p, a, old := r.prepared, r.active, r.retiring
		r.mu.Unlock()
		if p != nil {
			p.Close()
		}
		hub.close()
		for _, slot := range []*coreSlot{a, old} {
			if slot != nil {
				r.stats.remove(slot.core)
				closeSlot(slot)
			}
		}
	}()
	slot, e := m.newSlot(r, n, s, o)
	if e != nil {
		result = e
		return
	}
	r.active = slot
	if e = awaitSlot(ctx, slot); e != nil {
		result = e
		return
	}
	hub.set(slot.target)
	r.stats.add(slot.core)
	sampleCtx, cancel := context.WithCancel(ctx)
	var sampleDone chan struct{}
	if m.telemetryEnabled {
		sampleDone = make(chan struct{})
		go m.sampleSourceLoop(sampleCtx, &r.stats, sampleDone)
	}
	defer func() {
		cancel()
		if sampleDone != nil {
			<-sampleDone
		}
		if m.telemetryEnabled {
			if e := m.usage.save(m.dir, true); e != nil {
				m.Log("用量保存失败，原文件保留：" + e.Error())
			}
			m.mu.Lock()
			m.telemetry.Traffic = Traffic{Version: m.telemetry.Traffic.Version + 1}
			m.mu.Unlock()
		}
	}()
	m.mu.Lock()
	if ctx.Err() == nil {
		m.relay = r
		m.status = Status{Phase: Running, NodeID: n.ID, Since: time.Now()}
	}
	m.mu.Unlock()
	m.wake()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-r.changed:
		}
		r.mu.Lock()
		active, old := r.active, r.retiring
		r.mu.Unlock()
		status, _, _ := active.core.SnapshotSince(0, nil)
		if status.Phase == Idle {
			result = fmt.Errorf("内核意外退出：%s", status.Error)
			return
		}
		if old != nil && time.Since(old.since) >= 2*time.Second && hub.active(old.target) == 0 {
			r.stats.remove(old.core)
			closeSlot(old)
			r.mu.Lock()
			if r.retiring == old {
				r.retiring = nil
			}
			r.mu.Unlock()
		}
	}
}

// PreparedSwitch is an uncommitted second slot. The caller owns Close until
// Activate succeeds; failed/cancelled candidates cannot alter the current slot.
type PreparedSwitch struct {
	mu      sync.Mutex
	manager *Manager
	session *relayedSession
	slot    *coreSlot
	node    model.Node
	used    bool
}

func (m *Manager) CanSwitchFast() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.status.Phase == Running && m.relay != nil
}
func (m *Manager) PrepareSwitch(ctx context.Context, n model.Node, s model.Settings, o Options, check func(context.Context, int) error) (*PreparedSwitch, error) {
	m.mu.Lock()
	r := m.relay
	running := m.status.Phase == Running
	m.mu.Unlock()
	if !running || r == nil || s.TUN {
		return nil, errors.New("当前会话需要普通重连")
	}
	r.mu.Lock()
	if r.closing || r.preparing || r.prepared != nil || r.retiring != nil {
		r.mu.Unlock()
		return nil, errors.New("旧连接仍在使用备用槽位，请稍后切换")
	}
	r.preparing = true
	r.jobs.Add(1)
	r.mu.Unlock()
	defer r.jobs.Done()
	defer func() { r.mu.Lock(); r.preparing = false; r.mu.Unlock() }()
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	stop := context.AfterFunc(r.ctx, cancel)
	defer stop()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	slot, e := m.newSlot(r, n, s, o)
	if e != nil {
		return nil, e
	}
	success := false
	defer func() {
		if !success {
			closeSlot(slot)
		}
	}()
	if e = awaitSlot(ctx, slot); e != nil {
		return nil, e
	}
	if e = check(ctx, slot.target.http); e != nil {
		return nil, e
	}
	p := &PreparedSwitch{manager: m, session: r, slot: slot, node: n}
	r.mu.Lock()
	defer r.mu.Unlock()
	if ctx.Err() != nil || r.ctx.Err() != nil || r.closing {
		return nil, context.Canceled
	}
	r.prepared = p
	success = true
	return p, nil
}
func (p *PreparedSwitch) Activate() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.used {
		return errors.New("候选连接已取消")
	}
	m, r := p.manager, p.session
	m.mu.Lock()
	defer m.mu.Unlock()
	r.mu.Lock()
	defer r.mu.Unlock()
	if m.relay != r || m.status.Phase != Running || r.ctx.Err() != nil || r.closing || r.prepared != p {
		return errors.New("连接会话已变化")
	}
	status, _, _ := p.slot.core.SnapshotSince(0, nil)
	if status.Phase != Running {
		return errors.New("候选连接已退出")
	}
	r.stats.add(p.slot.core)
	r.retiring, r.active = r.active, p.slot
	r.retiring.since = time.Now()
	r.prepared = nil
	r.hub.set(p.slot.target)
	m.status = Status{Phase: Running, NodeID: p.node.ID, Since: time.Now()}
	p.used = true
	m.wake()
	return nil
}
func (p *PreparedSwitch) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.used {
		return
	}
	p.used = true
	r := p.session
	r.mu.Lock()
	if r.prepared == p {
		r.prepared = nil
	}
	r.mu.Unlock()
	closeSlot(p.slot)
}
