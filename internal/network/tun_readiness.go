package network

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"
)

const tunDNSProbeHost = "cp.cloudflare.com"

var errTUNExitedDuringReadiness = errors.New("TUN process exited during DNS readiness")

type tunDNSResolver interface {
	LookupIP(context.Context, string, string) ([]net.IP, error)
}

// tunStartupFailure keeps the user feedback short while retaining a cause for
// cancellation checks. The caller records the detailed cause in bounded logs.
type tunStartupFailure struct {
	message string
	cause   error
}

func (e *tunStartupFailure) Error() string { return e.message }
func (e *tunStartupFailure) Unwrap() error { return e.cause }

func tunUDPResolver(address string) *net.Resolver {
	return &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		// Resolver requests TCP when a UDP answer is truncated. Keep both
		// transports on the same IPv4 bridge and caller-owned deadline.
		transport := "udp4"
		if network == "tcp" {
			transport = "tcp4"
		}
		return (&net.Dialer{}).DialContext(ctx, transport, address)
	}}
}

// waitTUNDNSReadiness runs only at startup, inside the adapter's existing total
// deadline. There is one lookup per path, no application retry loop or polling.
// Both the bridge DNS and the actual Windows resolver must return IPv4 answers.
func waitTUNDNSReadiness(ctx context.Context, processDone <-chan struct{}, explicit, system tunDNSResolver, log func(string)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	queryCtx, cancel := context.WithCancel(ctx)
	result := make(chan error, 1)
	workerDone := make(chan struct{})
	go func() {
		defer close(workerDone)
		result <- probeTUNDNSPaths(queryCtx, explicit, system, log)
	}()
	defer func() {
		cancel()
		// All owned query/log work must finish before rollback closes TUN.
		<-workerDone
	}()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-processDone:
		return errTUNExitedDuringReadiness
	case err := <-result:
		if err != nil {
			return err
		}
		// Do not publish success if cancellation or bridge death raced the last
		// DNS response. An already successful DNS result cannot resurrect it.
		if err = ctx.Err(); err != nil {
			return err
		}
		select {
		case <-processDone:
			return errTUNExitedDuringReadiness
		default:
			return nil
		}
	}
}

func probeTUNDNSPaths(ctx context.Context, explicit, system tunDNSResolver, log func(string)) error {
	for _, path := range []struct {
		name     string
		resolver tunDNSResolver
	}{{"TUN UDP DNS", explicit}, {"系统 IPv4 DNS", system}} {
		if err := ctx.Err(); err != nil {
			return err
		}
		started := time.Now()
		ips, err := path.resolver.LookupIP(ctx, "ip4", tunDNSProbeHost)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return fmt.Errorf("%s 查询失败（%dms）：%w", path.name, time.Since(started).Milliseconds(), err)
		}
		count := 0
		for _, ip := range ips {
			if ip.To4() != nil && !ip.IsUnspecified() && !ip.IsLoopback() && !ip.IsMulticast() {
				count++
			}
		}
		if count == 0 {
			return fmt.Errorf("%s 未返回可用 IPv4 地址（%dms）", path.name, time.Since(started).Milliseconds())
		}
		if log != nil {
			log(fmt.Sprintf("[TUN] %s 就绪：%d 个 IPv4 答案，%dms", path.name, count, time.Since(started).Milliseconds()))
		}
	}
	return nil
}
