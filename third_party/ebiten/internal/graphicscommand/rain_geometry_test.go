package graphicscommand

import (
	"errors"
	"testing"

	"github.com/hajimehoshi/ebiten/v2/internal/debug"
	"github.com/hajimehoshi/ebiten/v2/internal/graphicsdriver"
)

type batchFixture struct {
	graphicsdriver.Graphics
	ends       []graphicsdriver.FlushMode
	fault      error
	beginFault error
}

func (f *batchFixture) SetVsyncEnabled(bool) {}
func (f *batchFixture) Begin() error         { return f.beginFault }
func (f *batchFixture) End(m graphicsdriver.FlushMode) error {
	f.ends = append(f.ends, m)
	return f.fault
}

type batchCommand struct {
	command
	count *int
}

func (b batchCommand) Exec(q *commandQueue, d graphicsdriver.Graphics, offset int) error {
	*b.count++
	return nil
}
func (b batchCommand) String() string { return "test geometry" }
func TestRainIntermediateGeometryLifecycle(t *testing.T) {
	old := vsyncState.Load()
	defer vsyncState.Store(old)
	for _, fail := range []bool{false, true} {
		driver := &batchFixture{}
		if fail {
			driver.fault = errors.New("GPU submission failed")
		}
		q := &commandQueue{}
		m := &commandQueueManager{driver: driver, current: q}
		draws, fin := 0, 0
		q.addFinalizer(func() { fin++ })
		q.Enqueue(batchCommand{count: &draws})
		q.vertices = make([]float32, geometryBatchWords-1)
		if q.needsGeometryFlush(1, 3) || !q.needsGeometryFlush(2, 3) {
			t.Fatal("batch boundary")
		}
		m.flushGeometry()
		if draws != 1 || (!fail && fin != 0) || len(driver.ends) != 1 || driver.ends[0] != graphicsdriver.FlushModeIntermediate || len(q.vertices) != 0 || cap(q.vertices) == 0 {
			t.Fatal("batch presented, lost its storage or released a frame owner early")
		}
		if fail {
			if fin != 1 {
				t.Fatal("failed submission retained frame owners")
			}
			q.addFinalizer(func() { fin++ })
			q.Enqueue(batchCommand{count: &draws})
			if !errors.Is(m.flush(driver, graphicsdriver.FlushModePresent), driver.fault) || len(driver.ends) != 1 {
				t.Fatal("lost failure or presented after error")
			}
			if !errors.Is(m.flush(driver, graphicsdriver.FlushModePresent), driver.fault) || fin != 2 || draws != 1 || len(q.commands) != 0 || len(q.finalizers) != 0 {
				t.Fatal("late frame owners leaked, repeated or executed")
			}
			continue
		}
		if q.needsGeometryFlush(geometryBatchWords+1, 3) {
			t.Fatal("single draw must remain intact")
		}
		if err := q.flush(driver, graphicsdriver.FlushModeEndFrame, debug.SwitchFrameLogger()); err != nil || fin != 1 || len(driver.ends) != 2 {
			t.Fatalf("finalization: %v %d", err, fin)
		}
	}
}

func TestRainGeometryFailedBeginReleasesOwners(t *testing.T) {
	d := &batchFixture{beginFault: errors.New("device unavailable")}
	q := &commandQueue{}
	draws, fin := 0, 0
	q.Enqueue(batchCommand{count: &draws})
	q.vertices = make([]float32, 16)
	q.uint32sBuffer.alloc(8)
	q.addFinalizer(func() { fin++ })
	err := q.flush(d, graphicsdriver.FlushModeIntermediate, debug.SwitchFrameLogger())
	if !errors.Is(err, d.beginFault) || draws != 0 || len(d.ends) != 0 || fin != 1 || len(q.commands)+len(q.vertices)+len(q.uint32sBuffer.buf)+len(q.finalizers) != 0 {
		t.Fatal("invalid failed begin cleanup")
	}
}
