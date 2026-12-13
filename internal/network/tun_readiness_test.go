package network

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type tunDNSResolverFunc func(context.Context, string, string) ([]net.IP, error)

func (f tunDNSResolverFunc) LookupIP(ctx context.Context, network, host string) ([]net.IP, error) {
	return f(ctx, network, host)
}

// A real localhost UDP DNS server exercises net.Resolver's packet path. It
// never forwards traffic, changes machine DNS or requires a public resolver.
func localTUNDNS(t *testing.T, answer bool, rcode byte) (string, *atomic.Int32) {
	t.Helper()
	conn, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	queries := &atomic.Int32{}
	go func() {
		defer close(done)
		buffer := make([]byte, 4096)
		for {
			n, addr, err := conn.ReadFrom(buffer)
			if err != nil {
				return
			}
			if n < 12 {
				continue
			}
			// Copy only the first question, omitting any client EDNS record.
			end := 12
			for end < n && buffer[end] != 0 {
				end += int(buffer[end]) + 1
			}
			if end+5 > n || binary.BigEndian.Uint16(buffer[end+1:end+3]) != 1 {
				continue
			}
			queries.Add(1)
			response := append([]byte(nil), buffer[:end+5]...)
			response[2], response[3] = 0x81, 0x80|rcode
			for i := 6; i < 12; i++ {
				response[i] = 0
			}
			if answer && rcode == 0 {
				response[7] = 1
				response = append(response, 0xc0, 0x0c, 0, 1, 0, 1, 0, 0, 0, 0, 0, 4, 192, 0, 2, 9)
			}
			conn.WriteTo(response, addr)
		}
	}()
	t.Cleanup(func() { conn.Close(); <-done })
	return conn.LocalAddr().String(), queries
}

func readyTUNTestResolver() tunDNSResolver {
	return tunDNSResolverFunc(func(context.Context, string, string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("192.0.2.10")}, nil
	})
}

func TestTUNDNSReadinessRequiresUDPAndActualSystemPath(t *testing.T) {
	address, queries := localTUNDNS(t, true, 0)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	systemCalls := 0
	system := tunDNSResolverFunc(func(ctx context.Context, family, host string) ([]net.IP, error) {
		systemCalls++
		if queries.Load() == 0 || family != "ip4" || host != tunDNSProbeHost {
			return nil, errors.New("system path ran before an actual IPv4 UDP answer")
		}
		return []net.IP{net.ParseIP("192.0.2.11")}, ctx.Err()
	})
	logs := []string{}
	err := waitTUNDNSReadiness(ctx, nil, tunUDPResolver(address), system, func(s string) { logs = append(logs, s) })
	if err != nil || systemCalls != 1 || len(logs) != 2 {
		t.Fatalf("both distinct paths must succeed exactly once: err=%v calls=%d logs=%d", err, systemCalls, len(logs))
	}
	for _, line := range logs {
		if strings.Contains(line, "192.0.2.") {
			t.Fatal("readiness logs leaked DNS answers")
		}
	}
}

func TestTUNDNSReadinessRejectsEmptyAndRefusedUDPAnswers(t *testing.T) {
	for _, tc := range []struct {
		name  string
		rcode byte
	}{{"empty", 0}, {"refused", 5}} {
		t.Run(tc.name, func(t *testing.T) {
			address, queries := localTUNDNS(t, false, tc.rcode)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			systemCalls := 0
			system := tunDNSResolverFunc(func(context.Context, string, string) ([]net.IP, error) {
				systemCalls++
				return nil, nil
			})
			err := waitTUNDNSReadiness(ctx, nil, tunUDPResolver(address), system, nil)
			if err == nil || queries.Load() == 0 || systemCalls != 0 {
				t.Fatalf("invalid bridge answer must fail before system path: err=%v calls=%d", err, systemCalls)
			}
		})
	}
}

func TestTUNDNSReadinessRejectsSystemFailureAfterUDPReady(t *testing.T) {
	address, queries := localTUNDNS(t, true, 0)
	want := errors.New("Windows DNS path failed")
	system := tunDNSResolverFunc(func(context.Context, string, string) ([]net.IP, error) { return nil, want })
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err := waitTUNDNSReadiness(ctx, nil, tunUDPResolver(address), system, nil)
	if !errors.Is(err, want) || queries.Load() == 0 || !strings.Contains(err.Error(), "系统") {
		t.Fatal("bridge-only success must not hide system DNS failure", err)
	}
}

func TestTUNDNSReadinessRejectsMissingIPv4(t *testing.T) {
	for _, ips := range [][]net.IP{nil, {net.IPv4zero}, {net.ParseIP("127.0.0.1")}, {net.ParseIP("224.0.0.1")}, {net.ParseIP("2001:db8::1")}} {
		resolver := tunDNSResolverFunc(func(context.Context, string, string) ([]net.IP, error) { return ips, nil })
		if err := waitTUNDNSReadiness(context.Background(), nil, resolver, readyTUNTestResolver(), nil); err == nil {
			t.Fatal("empty, unspecified, loopback, multicast or IPv6-only answer counted as public target readiness")
		}
	}
}

func TestTUNDNSReadinessCancellationAndExitJoinQueryWorker(t *testing.T) {
	for _, reason := range []string{"cancel", "deadline", "process_exit"} {
		t.Run(reason, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			if reason == "deadline" {
				cancel()
				ctx, cancel = context.WithTimeout(context.Background(), 40*time.Millisecond)
			}
			defer cancel()
			processDone := make(chan struct{})
			entered, left := make(chan struct{}), make(chan struct{})
			resolver := tunDNSResolverFunc(func(ctx context.Context, _, _ string) ([]net.IP, error) {
				close(entered)
				<-ctx.Done()
				defer close(left)
				return nil, ctx.Err()
			})
			done := make(chan error, 1)
			go func() { done <- waitTUNDNSReadiness(ctx, processDone, resolver, readyTUNTestResolver(), nil) }()
			select {
			case <-entered:
			case <-time.After(time.Second):
				t.Fatal("query worker never started")
			}
			want := context.Canceled
			switch reason {
			case "cancel":
				cancel()
			case "deadline":
				want = context.DeadlineExceeded
			case "process_exit":
				want = errTUNExitedDuringReadiness
				close(processDone)
			}
			select {
			case err := <-done:
				if !errors.Is(err, want) {
					t.Fatal("wrong cancellation/exit reason", err)
				}
				select {
				case <-left:
				default:
					t.Fatal("readiness returned with its query worker still running")
				}
			case <-time.After(time.Second):
				t.Fatal("readiness did not stop its query worker")
			}
		})
	}
}

func TestTUNDNSReadinessDoesNotProbeAfterAlreadyCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	resolver := tunDNSResolverFunc(func(context.Context, string, string) ([]net.IP, error) {
		t.Error("already-cancelled startup performed DNS work")
		return nil, nil
	})
	if err := waitTUNDNSReadiness(ctx, nil, resolver, resolver, nil); !errors.Is(err, context.Canceled) {
		t.Fatal("already-cancelled startup lost its cancellation reason", err)
	}
}

func TestTUNStartupFailureKeepsCauseOutOfUserText(t *testing.T) {
	err := &tunStartupFailure{message: "TUN DNS 未就绪，请查看日志", cause: context.DeadlineExceeded}
	if !errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "deadline") {
		t.Fatal("short user feedback must preserve the detailed cancellation cause")
	}
}
