package client

import (
	"context"
	"fmt"
	"rain/internal/probe"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCloseWaitsForAllExitWorkerCleanup(t *testing.T) {
	for _, count := range []int{1, 2} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			c := New(t.TempDir(), true)
			c.check = false
			started, cleaning, finished := make(chan struct{}, count), make(chan struct{}, count), make(chan struct{}, count)
			releases := make([]chan struct{}, count)
			ones := make([]sync.Once, count)
			for i := range releases {
				releases[i] = make(chan struct{})
			}
			release := func(i int) { ones[i].Do(func() { close(releases[i]) }) }
			defer func() {
				for i := range releases {
					release(i)
				}
			}()
			var sequence atomic.Int32
			c.exitProbe = func(ctx context.Context, _ int) (probe.Exit, error) {
				index := int(sequence.Add(1)) - 1
				started <- struct{}{}
				<-ctx.Done()
				cleaning <- struct{}{}
				<-releases[index]
				finished <- struct{}{}
				return probe.Exit{}, ctx.Err()
			}
			for range count {
				c.startExitCheck()
				awaitExitSignal(t, started)
			}
			returned := make(chan struct{})
			go func() { c.Close(); close(returned) }()
			for range count {
				awaitExitSignal(t, cleaning)
			}
			select {
			case <-returned:
				t.Error("Close returned while owned exit cleanup was still active")
			case <-time.After(50 * time.Millisecond):
			}
			if count == 2 {
				release(1)
				awaitExitSignal(t, finished)
				select {
				case <-returned:
					t.Error("Close waited only for the newest session")
				case <-time.After(50 * time.Millisecond):
				}
			}
			release(0)
			awaitExitSignal(t, finished)
			awaitExitSignal(t, returned)
		})
	}
}
