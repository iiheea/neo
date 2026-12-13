package kernel

// Match the original LocalProxyRelay: stable public ports, existing TCP
// streams stay bound to their chosen core, new streams use the committed slot.
import (
	"context"
	"io"
	"net"
	"strconv"
	"sync"
	"time"
)

type relayTarget struct{ socks, http, open int }
type relayPair struct{ in, out net.Conn }
type relayHub struct {
	mu          sync.Mutex
	listeners   []net.Listener
	target      *relayTarget
	connections map[*relayPair]bool
	ctx         context.Context
	cancel      context.CancelFunc
	wg          sync.WaitGroup
	closed      bool
}

func newRelayHub(socks, http int) (*relayHub, error) {
	ctx, cancel := context.WithCancel(context.Background())
	h := &relayHub{ctx: ctx, cancel: cancel, connections: map[*relayPair]bool{}}
	for _, port := range []int{socks, http} {
		l, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if err != nil {
			h.close()
			return nil, err
		}
		h.listeners = append(h.listeners, l)
	}
	for i, l := range h.listeners {
		h.wg.Add(1)
		go h.accept(l, i == 0)
	}
	return h, nil
}

func (h *relayHub) set(t *relayTarget)        { h.mu.Lock(); h.target = t; h.mu.Unlock() }
func (h *relayHub) active(t *relayTarget) int { h.mu.Lock(); defer h.mu.Unlock(); return t.open }
func (h *relayHub) accept(l net.Listener, socks bool) {
	defer h.wg.Done()
	for {
		in, err := l.Accept()
		if err != nil {
			return
		}
		h.mu.Lock()
		t := h.target
		if h.closed || t == nil {
			h.mu.Unlock()
			in.Close()
			continue
		}
		port := t.http
		if socks {
			port = t.socks
		}
		pair := &relayPair{in: in}
		h.connections[pair] = true
		t.open++ // Reserve before dispatch, so retirement cannot miss in-flight accepts.
		h.wg.Add(1)
		h.mu.Unlock()
		go h.pipe(pair, t, port)
	}
}
func (h *relayHub) pipe(p *relayPair, t *relayTarget, port int) {
	defer h.wg.Done()
	defer func() {
		p.in.Close()
		if p.out != nil {
			p.out.Close()
		}
		h.mu.Lock()
		delete(h.connections, p)
		t.open--
		h.mu.Unlock()
	}()
	out, err := (&net.Dialer{Timeout: 3 * time.Second}).DialContext(h.ctx, "tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return
	}
	h.mu.Lock()
	p.out = out
	closed := h.closed
	h.mu.Unlock()
	if closed {
		return
	}
	done := make(chan struct{})
	copyHalf := func(dst, src net.Conn) {
		_, err := io.Copy(dst, src)
		if err != nil {
			dst.Close()
			src.Close()
			return
		}
		if tcp, ok := dst.(*net.TCPConn); ok {
			tcp.CloseWrite()
		}
	}
	go func() { defer close(done); copyHalf(out, p.in) }()
	copyHalf(p.in, out)
	<-done
}
func (h *relayHub) close() {
	h.mu.Lock()
	h.closed = true
	h.cancel()
	for _, l := range h.listeners {
		l.Close()
	}
	for p := range h.connections {
		p.in.Close()
		if p.out != nil {
			p.out.Close()
		}
	}
	h.mu.Unlock()
	h.wg.Wait()
}
