package client

import (
	"rain/internal/platform"
	"sync/atomic"
	"testing"
	"time"
)

func waitMemory(t *testing.T, m *memoryMonitor, test func(platform.MemorySample) bool) platform.MemorySample {
	t.Helper()
	limit := time.After(2 * time.Second)
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		s := m.current()
		if test(s) {
			return s
		}
		select {
		case <-limit:
			t.Fatalf("memory condition not reached: %+v", s)
		case <-tick.C:
		}
	}
}

func TestMemoryWorkerCadenceSuspendResumeAndClose(t *testing.T) {
	var calls atomic.Int32
	changed := make(chan struct{})
	m := &memoryMonitor{wake: make(chan struct{}, 1), done: make(chan struct{}), interval: 40 * time.Millisecond,
		changes: func() (uint64, <-chan struct{}) { return 0, changed }, participants: func() (uint64, int, <-chan struct{}) { return 0, 0, changed },
		read: func() platform.MemorySample {
			calls.Add(1)
			return platform.MemorySample{Host: platform.MemoryValue{Bytes: 42, Known: true}, SampledAt: time.Now()}
		},
	}
	closed := make(chan struct{})
	go m.run(closed, func() {})
	defer func() { close(closed); <-m.done }()
	time.Sleep(55 * time.Millisecond)
	if calls.Load() != 0 {
		t.Fatal("hidden worker read memory")
	}
	m.setVisible(true)
	waitMemory(t, m, func(s platform.MemorySample) bool { return s.Host.Known })
	for range 300 {
		m.setVisible(true)
		m.current()
	}
	if calls.Load() != 1 {
		t.Fatal("UI polling triggered additional memory IO")
	}
	time.Sleep(55 * time.Millisecond)
	if n := calls.Load(); n < 2 || n > 3 {
		t.Fatalf("sampling cadence duplicated: %d", n)
	}
	m.setVisible(false)
	// A read already in flight may finish, but must never publish into hidden UI.
	time.Sleep(20 * time.Millisecond)
	count := calls.Load()
	time.Sleep(90 * time.Millisecond)
	if calls.Load() != count || m.current().Host.Known {
		t.Fatal("hidden memory worker remained active")
	}
	m.setVisible(true)
	waitMemory(t, m, func(s platform.MemorySample) bool { return s.Host.Known && calls.Load() > count })
}

func TestMemoryWorkerDiscardsReadAcrossVisibilityGeneration(t *testing.T) {
	started, finish := make(chan struct{}), make(chan struct{})
	changed := make(chan struct{})
	var calls atomic.Int32
	m := &memoryMonitor{wake: make(chan struct{}, 1), done: make(chan struct{}), interval: time.Hour,
		changes: func() (uint64, <-chan struct{}) { return 0, changed }, participants: func() (uint64, int, <-chan struct{}) { return 0, 0, changed },
		read: func() platform.MemorySample {
			n := calls.Add(1)
			if n == 1 {
				close(started)
				<-finish
			}
			return platform.MemorySample{Host: platform.MemoryValue{Bytes: uint64(n), Known: true}, SampledAt: time.Now()}
		},
	}
	closed := make(chan struct{})
	go m.run(closed, func() {})
	defer func() { close(closed); <-m.done }()
	m.setVisible(true)
	<-started
	m.setVisible(false)
	m.setVisible(true)
	close(finish)
	s := waitMemory(t, m, func(s platform.MemorySample) bool { return s.Host.Known })
	if s.Host.Bytes != 2 {
		t.Fatalf("old read overwrote resumed sample: %+v", s)
	}
}

func TestMemoryGenerationHidesOldKernelSample(t *testing.T) {
	changed := make(chan struct{})
	gen := uint64(7)
	m := &memoryMonitor{visible: true, sample: platform.MemorySample{Generation: 7, Host: platform.MemoryValue{Known: true}, Kernel: platform.MemoryValue{Bytes: 55, Known: true}, KernelProcesses: 1, SampledAt: time.Now()},
		participants: func() (uint64, int, <-chan struct{}) { return gen, 1, changed },
	}
	if !m.current().Kernel.Known {
		t.Fatal("current sample missing")
	}
	gen++
	s := m.current()
	if s.Host.Known || s.Kernel.Known || s.KernelProcesses != 1 {
		t.Fatalf("old generation presented: %+v", s)
	}
}
