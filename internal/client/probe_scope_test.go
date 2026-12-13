package client

import (
	"fmt"
	"net"
	"rain/internal/model"
	"sync/atomic"
	"testing"
	"time"
)

func tcpProbeFixture(t *testing.T, sub string) (model.Node, *atomic.Int32) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			calls.Add(1)
			conn.Close()
		}
	}()
	t.Cleanup(func() { listener.Close(); <-done })
	n := model.Node{Name: sub, Protocol: "socks", Server: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port, SubscriptionID: sub}
	if err := n.Normalize(); err != nil {
		t.Fatal(err)
	}
	return n, &calls
}

func awaitProbe(t *testing.T, c *Controller) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		c.Poll()
		if c.probeCancel == nil {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("probe did not finish")
}

func TestProbeVisibleResolvesCurrentSourceAndRequestedIDs(t *testing.T) {
	a, aCalls := tcpProbeFixture(t, "a")
	b, _ := tcpProbeFixture(t, "b")
	bOther, otherCalls := tcpProbeFixture(t, "b")
	off, offCalls := tcpProbeFixture(t, "off")
	manual, _ := tcpProbeFixture(t, "")
	c := New(t.TempDir(), false)
	defer c.Close()
	c.state.Settings.TCPOnly = true
	c.state.Subscriptions = []model.Subscription{{ID: "a"}, {ID: "b"}, {ID: "off", Disabled: true}}
	c.state.Nodes = []model.Node{a, b, bOther, off, manual}
	c.Filter("a")
	stale := []string{a.ID, b.ID, off.ID}
	c.Filter("b")
	c.ProbeVisible(stale)
	awaitProbe(t, c)
	if c.probeTotal != 1 || c.probeDone != 1 {
		t.Fatalf("scope total=%d done=%d", c.probeTotal, c.probeDone)
	}
	if _, failed, known := c.Delay(b.ID); !known || failed {
		t.Fatal("current source result absent")
	}
	for _, id := range []string{a.ID, bOther.ID, off.ID, manual.ID} {
		if _, _, known := c.Delay(id); known {
			t.Fatal("tested a stale, unrequested or disabled node")
		}
	}
	c.Filter("")
	c.ProbeVisible([]string{manual.ID, off.ID})
	awaitProbe(t, c)
	if _, failed, known := c.Delay(manual.ID); !known || failed || c.probeTotal != 1 {
		t.Fatal("manual/disabled source handling failed")
	}
	if aCalls.Load() != 0 || otherCalls.Load() != 0 || offCalls.Load() != 0 {
		t.Fatal("out-of-scope local servers were contacted")
	}
}

func TestProbeStopAndSourceSwitchRejectQueuedResults(t *testing.T) {
	for _, changeSource := range []bool{false, true} {
		t.Run(fmt.Sprintf("source-switch-%t", changeSource), func(t *testing.T) {
			n, _ := tcpProbeFixture(t, "a")
			c := New(t.TempDir(), false)
			defer c.Close()
			c.state.Settings.TCPOnly = true
			c.state.Subscriptions = []model.Subscription{{ID: "a"}, {ID: "b"}}
			c.state.Nodes = []model.Node{n}
			c.Filter("a")
			c.ProbeVisible([]string{n.ID})
			// Let the worker enqueue completion, without consuming its old result.
			c.probeJobs.Wait()
			if changeSource {
				c.Filter("b")
			} else {
				c.ProbeVisible([]string{n.ID})
			}
			c.Poll()
			if c.probeCancel != nil || len(c.delays) != 0 {
				t.Fatal("canceled batch published stale results")
			}
			c.Filter("a")
			c.ProbeVisible([]string{n.ID})
			awaitProbe(t, c)
			if _, failed, known := c.Delay(n.ID); !known || failed {
				t.Fatal("new batch did not recover after cancel")
			}
		})
	}
}

func TestProbeVisiblePreviewDoesNotContactLocalServer(t *testing.T) {
	n, _ := tcpProbeFixture(t, "")
	c := New(t.TempDir(), true)
	defer c.Close()
	c.state.Settings.TCPOnly = true
	c.state.Nodes = []model.Node{n}
	c.ProbeVisible([]string{n.ID})
	if c.probeCancel != nil || c.probeTotal != 0 {
		t.Fatal("preview started probe worker")
	}
}
