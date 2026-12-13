package network

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// Ephemeral TCP and UDP ports are assigned independently. Hold the TCP
// listener until both protocols are bound, retrying only a UDP collision.
func listenTUNDNSPair(packet func(string, string) (net.PacketConn, error)) (net.Listener, net.PacketConn, error) {
	var last error
	for range 16 {
		tcp, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			return nil, nil, err
		}
		udp, err := packet("udp4", tcp.Addr().String())
		if err == nil {
			return tcp, udp, nil
		}
		tcp.Close()
		// Windows reports WSAEADDRINUSE rather than the portable errno.
		if !errors.Is(err, syscall.EADDRINUSE) && !(runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(10048))) {
			return nil, nil, err
		}
		last = err
	}
	return nil, nil, last
}

func TestTUNDNSSharedPortCollision(t *testing.T) {
	var occupied net.PacketConn
	var first string
	tcp, udp, err := listenTUNDNSPair(func(network, addr string) (net.PacketConn, error) {
		if occupied == nil {
			block, e := net.ListenPacket(network, addr)
			if e != nil {
				return nil, e
			}
			occupied, first = block, addr
			t.Cleanup(func() { block.Close() })
		}
		return net.ListenPacket(network, addr)
	})
	if err != nil {
		t.Fatal(err)
	}
	defer tcp.Close()
	defer udp.Close()
	if first == "" || tcp.Addr().String() == first || tcp.Addr().String() != udp.LocalAddr().String() {
		t.Fatal("failed to reserve a fresh TCP/UDP pair")
	}
	free, err := net.Listen("tcp4", first)
	if err != nil {
		t.Fatalf("first TCP socket not released: %v", err)
	}
	free.Close()
	calls := 0
	_, _, err = listenTUNDNSPair(func(string, string) (net.PacketConn, error) { calls++; return nil, net.ErrClosed })
	if calls != 1 || !errors.Is(err, net.ErrClosed) {
		t.Fatal("unexpected retry on a non-collision error")
	}
}

// The UDP answer is genuinely truncated. Only the TCP listener can return an
// A record, so silently repeating a UDP query cannot pass this fixture.
func localTruncatedTUNDNS(t *testing.T, tcpReply byte) (string, *atomic.Int32, *atomic.Int32) {
	t.Helper()
	tcp, udp, err := listenTUNDNSPair(net.ListenPacket)
	if err != nil {
		t.Fatal(err)
	}
	var jobs sync.WaitGroup
	var mu sync.Mutex
	var clients []net.Conn
	acceptDone := make(chan struct{})
	uq, tq := &atomic.Int32{}, &atomic.Int32{}
	answer := func(query []byte, truncated bool) []byte {
		if len(query) < 12 {
			return nil
		}
		end := 12
		for end < len(query) && query[end] != 0 {
			end += int(query[end]) + 1
		}
		if end+5 > len(query) {
			return nil
		}
		out := append([]byte(nil), query[:end+5]...)
		clear(out[6:12])
		out[2], out[3] = 0x81, 0x80
		if truncated {
			out[2] |= 2
			return out
		}
		if tcpReply != 0 {
			out[3] |= tcpReply
			return out
		}
		out[7] = 1
		return append(out, 0xc0, 0x0c, 0, 1, 0, 1, 0, 0, 0, 0, 0, 4, 192, 0, 2, 19)
	}
	jobs.Add(2)
	go func() {
		defer jobs.Done()
		b := make([]byte, 4096)
		for {
			n, from, e := udp.ReadFrom(b)
			if e != nil {
				return
			}
			uq.Add(1)
			udp.WriteTo(answer(b[:n], true), from)
		}
	}()
	go func() {
		defer jobs.Done()
		defer close(acceptDone)
		for {
			c, e := tcp.Accept()
			if e != nil {
				return
			}
			mu.Lock()
			clients = append(clients, c)
			mu.Unlock()
			jobs.Add(1)
			go func(c net.Conn) {
				defer jobs.Done()
				defer c.Close()
				c.SetDeadline(time.Now().Add(3 * time.Second))
				size := [2]byte{}
				if _, e := io.ReadFull(c, size[:]); e != nil {
					return
				}
				query := make([]byte, binary.BigEndian.Uint16(size[:]))
				if _, e := io.ReadFull(c, query); e != nil {
					return
				}
				tq.Add(1)
				if tcpReply == 255 {
					io.Copy(io.Discard, c)
					return
				}
				reply := answer(query, false)
				binary.BigEndian.PutUint16(size[:], uint16(len(reply)))
				c.Write(append(size[:], reply...))
			}(c)
		}
	}()
	t.Cleanup(func() {
		tcp.Close()
		udp.Close()
		<-acceptDone // No accepted connection can be added after this point.
		mu.Lock()
		for _, c := range clients {
			c.Close()
		}
		mu.Unlock()
		jobs.Wait()
	})
	return tcp.Addr().String(), uq, tq
}

func TestTUNDNSReadinessTCPFallbackCancellationAndExit(t *testing.T) {
	for _, exit := range []bool{false, true} {
		name := "cancelled"
		if exit {
			name = "bridge-exited"
		}
		t.Run(name, func(t *testing.T) {
			address, _, tcp := localTruncatedTUNDNS(t, 255)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			processDone := make(chan struct{})
			result := make(chan error, 1)
			go func() {
				resolver := tunUDPResolver(address)
				result <- waitTUNDNSReadiness(ctx, processDone, resolver, resolver, nil)
			}()
			deadline := time.Now().Add(time.Second)
			for tcp.Load() == 0 {
				if time.Now().After(deadline) {
					cancel()
					<-result
					t.Fatal("TCP fallback was never reached")
				}
				time.Sleep(time.Millisecond)
			}
			want := error(context.Canceled)
			if exit {
				want = errTUNExitedDuringReadiness
				close(processDone)
			} else {
				cancel()
			}
			select {
			case err := <-result:
				if !errors.Is(err, want) {
					t.Fatalf("wrong shutdown error: got %v, want %v", err, want)
				}
			case <-time.After(time.Second):
				t.Fatal("TCP fallback prevented readiness shutdown")
			}
		})
	}
}

func TestTUNDNSResolverFallsBackToTCPAfterTruncatedUDP(t *testing.T) {
	address, udp, tcp := localTruncatedTUNDNS(t, 0)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	ips, err := tunUDPResolver(address).LookupIP(ctx, "ip4", "fallback.rain.test")
	if err != nil || len(ips) != 1 || !ips[0].Equal(net.ParseIP("192.0.2.19")) || udp.Load() == 0 || tcp.Load() != 1 {
		t.Fatalf("TCP fallback must complete: err=%v answers=%v UDP=%d TCP=%d", err, ips, udp.Load(), tcp.Load())
	}
}

func TestTUNDNSResolverTCPFallbackHonorsDeadlineAndRefusal(t *testing.T) {
	for _, reply := range []byte{5, 255} {
		t.Run(map[byte]string{5: "refused", 255: "stalled"}[reply], func(t *testing.T) {
			address, _, tcp := localTruncatedTUNDNS(t, reply)
			ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			defer cancel()
			began := time.Now()
			ips, err := tunUDPResolver(address).LookupIP(ctx, "ip4", "fallback.rain.test")
			if err == nil || len(ips) != 0 || tcp.Load() == 0 {
				t.Fatalf("invalid TCP fallback accepted or not exercised: %v/%v TCP=%d", ips, err, tcp.Load())
			}
			if time.Since(began) > time.Second {
				t.Fatal("fallback ignored lookup deadline")
			}
			if reply == 255 && !errors.Is(ctx.Err(), context.DeadlineExceeded) {
				t.Fatal("stalled fallback did not expire under caller deadline")
			}
		})
	}
}
