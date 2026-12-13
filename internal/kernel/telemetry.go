package kernel

import (
	"context"
	"rain/internal/model"
	"time"
)

type Telemetry struct {
	Traffic      Traffic
	Days         []model.DailyUsage
	UsageVersion uint64
}

// Opt-in only on the user's session Manager. Probe cores retain Config's small
// direct inbounds without a sampler.
func (m *Manager) EnableTelemetry(fallback []model.DailyUsage) {
	m.mu.Lock()
	m.telemetryEnabled = true
	m.usage = loadUsage(m.dir, fallback)
	m.telemetry.Days = append([]model.DailyUsage(nil), m.usage.days...)
	err := m.usage.readError
	m.mu.Unlock()
	if err != nil {
		m.Log("用量读取失败，原文件保留：" + err.Error())
	}
}
func (m *Manager) Telemetry() Telemetry { m.mu.Lock(); defer m.mu.Unlock(); return m.telemetry }

func (m *Manager) sampleLoop(ctx context.Context, port int, done chan<- struct{}) {
	client := newStatsClient(port)
	defer client.Close()
	m.sampleSourceLoop(ctx, client, done)
}

type counterSource interface {
	Query(context.Context) (Counters, error)
}

func (m *Manager) sampleSourceLoop(ctx context.Context, client counterSource, done chan<- struct{}) {
	defer close(done)
	var buffer trafficBuffer
	defer func() {
		// A bounded final read precedes process shutdown. Don't lose the last
		// fraction of a second of a short request; it updates only the ledger.
		final, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
		defer cancel()
		if c, err := client.Query(final); err == nil {
			up, down, ok := buffer.sample(time.Now(), c)
			if ok {
				m.mu.Lock()
				if m.usage.add(time.Now(), up, down) {
					m.telemetry.Days = m.usage.days
					m.telemetry.UsageVersion++
				}
				m.mu.Unlock()
			}
		}
	}()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	lastError := time.Time{}
	lastStatsError := time.Time{}
	sample := func() {
		c, err := client.Query(ctx)
		if ctx.Err() != nil {
			return
		}
		now := time.Now()
		changed := false
		m.mu.Lock()
		// Context is session-owned. Stop waits for this loop before a new Start.
		if ctx.Err() != nil {
			m.mu.Unlock()
			return
		}
		if err == nil {
			up, down, ok := buffer.sample(now, c)
			if ok {
				buffer.view.Version = m.telemetry.Traffic.Version + 1
				m.telemetry.Traffic = buffer.view
				changed = true
				if m.usage.add(now, up, down) {
					m.telemetry.Days = m.usage.days
					m.telemetry.UsageVersion++
				}
			}
		} else if !m.telemetry.Traffic.Stale {
			m.telemetry.Traffic.Stale = true
			m.telemetry.Traffic.Version++
			changed = true
		}
		m.mu.Unlock()
		if err != nil && time.Since(lastStatsError) >= time.Minute {
			m.Log("流量采样暂不可用，保留上次记录：" + err.Error())
			lastStatsError = now
		}
		if e := m.usage.save(m.dir, false); e != nil && time.Since(lastError) >= time.Minute {
			m.Log("用量保存失败，原文件保留：" + e.Error())
			lastError = now
		}
		if changed {
			m.wake()
		}
	}
	sample()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			sample()
		}
	}
}
