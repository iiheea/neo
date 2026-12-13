package probe

import (
	"context"
	"net"
	"sync"
	"time"

	"rain/internal/model"
)

type Result struct {
	ID    string
	Delay time.Duration
	Err   error
}

// TCP measures a real TCP handshake, not proxy egress or Internet reachability.
func TCP(ctx context.Context, nodes []model.Node, deliver func(Result)) {
	jobs := make(chan model.Node)
	var wg sync.WaitGroup
	for range min(6, len(nodes)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := range jobs {
				if ctx.Err() != nil {
					return
				}
				start := time.Now()
				c, err := (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "tcp", n.Address())
				elapsed := time.Since(start)
				if c != nil {
					c.Close()
				}
				if ctx.Err() != nil {
					return
				}
				deliver(Result{ID: n.ID, Delay: elapsed, Err: err})
			}
		}()
	}
send:
	for _, n := range nodes {
		select {
		case jobs <- n:
		case <-ctx.Done():
			break send
		}
	}
	close(jobs)
	wg.Wait()
}
