package kernel

import (
	"context"
	"sync"
	"time"
)

type slotCounter struct {
	client *statsClient
	last   Counters
}
type relayCounters struct {
	mu      sync.Mutex
	queries sync.Mutex
	slots   map[*Manager]*slotCounter
	retired Counters
}

func (s *relayCounters) add(m *Manager) {
	m.mu.Lock()
	port := m.statsPort
	m.mu.Unlock()
	if port == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.slots == nil {
		s.slots = map[*Manager]*slotCounter{}
	}
	s.slots[m] = &slotCounter{client: newStatsClient(port)}
}
func (s *relayCounters) remove(m *Manager) {
	s.queries.Lock()
	defer s.queries.Unlock()
	s.mu.Lock()
	slot := s.slots[m]
	s.mu.Unlock()
	if slot != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
		if c, e := slot.client.Query(ctx); e == nil {
			slot.last = c
		}
		cancel()
		s.mu.Lock()
		s.retired.Upload = satAdd(s.retired.Upload, slot.last.Upload)
		s.retired.Download = satAdd(s.retired.Download, slot.last.Download)
		slot.client.Close()
		delete(s.slots, m)
		s.mu.Unlock()
	}
}
func (s *relayCounters) Query(ctx context.Context) (Counters, error) {
	s.queries.Lock()
	defer s.queries.Unlock()
	s.mu.Lock()
	total := s.retired
	slots := make([]*slotCounter, 0, len(s.slots))
	for _, slot := range s.slots {
		slots = append(slots, slot)
	}
	s.mu.Unlock()
	var failure error
	// Network reads never hold the publication mutex. Slot activation runs on
	// the UI owner and must not wait for a stalled three-second stats request.
	for _, slot := range slots {
		c, e := slot.client.Query(ctx)
		if e != nil {
			failure = e
		} else {
			slot.last = c
		}
		total.Upload = satAdd(total.Upload, slot.last.Upload)
		total.Download = satAdd(total.Download, slot.last.Download)
	}
	return total, failure
}
