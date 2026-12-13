package client

import (
	"rain/internal/platform"
	"sync"
	"time"
)

const memorySampleInterval = 2 * time.Second

// One worker, one latest sample, no growing history and no work on draw ticks.
// Visibility generations also reject reads that completed after suspend/resume.
type memoryMonitor struct {
	mu           sync.Mutex
	visible      bool
	epoch        uint64
	sample       platform.MemorySample
	wake         chan struct{}
	done         chan struct{}
	read         func() platform.MemorySample
	changes      func() (uint64, <-chan struct{})
	participants func() (uint64, int, <-chan struct{})
	interval     time.Duration
}

func newMemoryMonitor(closed <-chan struct{}, dirty func()) *memoryMonitor {
	reader := &platform.MemoryReader{}
	m := &memoryMonitor{wake: make(chan struct{}, 1), done: make(chan struct{}), read: reader.Read, changes: platform.MemoryChanges, participants: platform.MemoryParticipants, interval: memorySampleInterval}
	go m.run(closed, dirty)
	return m
}

func (c *Controller) SetMemoryVisible(visible bool) {
	if c.memory.setVisible(visible) {
		c.dirty.Store(true)
	}
}

func (m *memoryMonitor) setVisible(visible bool) bool {
	m.mu.Lock()
	changed := visible != m.visible
	if changed {
		m.visible = visible
		m.epoch++
		m.sample = platform.MemorySample{}
	}
	m.mu.Unlock()
	if changed {
		select {
		case m.wake <- struct{}{}:
		default:
		}
	}
	return changed
}

func (m *memoryMonitor) current() platform.MemorySample {
	m.mu.Lock()
	s, visible := m.sample, m.visible
	m.mu.Unlock()
	gen, count, _ := m.participants()
	if !visible || s.Generation != gen || s.SampledAt.IsZero() {
		return platform.MemorySample{KernelProcesses: count}
	}
	return s
}

func (m *memoryMonitor) run(closed <-chan struct{}, dirty func()) {
	defer close(m.done)
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	defer timer.Stop()
	for {
		select {
		case <-closed:
			return
		default:
		}
		select {
		case <-m.wake:
		default:
		}
		m.mu.Lock()
		visible, epoch := m.visible, m.epoch
		m.mu.Unlock()
		if !visible {
			select {
			case <-closed:
				return
			case <-m.wake:
			}
			continue
		}
		_, changed := m.changes()
		sample := m.read()
		gen, _ := m.changes()
		m.mu.Lock()
		valid := m.visible && m.epoch == epoch && sample.Generation == gen
		if valid {
			m.sample = sample
		}
		m.mu.Unlock()
		if valid {
			dirty()
		}
		timer.Reset(m.interval)
		select {
		case <-closed:
			return
		case <-timer.C:
		case <-m.wake:
		case <-changed:
		}
		timer.Stop()
	}
}
