package probe

import (
	"context"
	"net"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"rain/internal/model"
)

func TestRealTCPAndCancelledBatch(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	_, p, _ := net.SplitHostPort(l.Addr().String())
	port, _ := strconv.Atoi(p)
	nodes := []model.Node{{ID: "a", Server: "127.0.0.1", Port: port}, {ID: "b", Server: "127.0.0.1", Port: port}}
	var count atomic.Int32
	TCP(context.Background(), nodes, func(r Result) {
		if r.Err != nil {
			t.Error(r.Err)
		}
		count.Add(1)
	})
	if count.Load() != 2 {
		t.Fatalf("expected two results, got %d", count.Load())
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	TCP(ctx, nodes, func(r Result) { t.Error("result delivered after cancellation") })
	if time.Since(start) > 200*time.Millisecond {
		t.Fatal("cancelled batch blocked")
	}
}
