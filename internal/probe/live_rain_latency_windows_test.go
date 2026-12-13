//go:build windows

package probe

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"rain/internal/model"
	"rain/internal/store"
)

// Opt-in, one-node latency comparison. It reports only timings and never logs
// node names, credentials, server addresses, pins or core output.
func TestLiveSelectedRainNodeUsesWarmedLatency(t *testing.T) {
	dataDir := os.Getenv("RAIN_LIVE_RAIN_DATA")
	testDir := os.Getenv("RAIN_LIVE_EFS_TEST_DIR")
	xray := os.Getenv("RAIN_XRAY_TEST")
	if dataDir == "" || testDir == "" || xray == "" {
		t.Skip("requires saved Rain data, an EFS test directory and the independent Xray executable")
	}
	liveRainDataPathIsSeparate(t, dataDir, testDir)
	if err := requireEncryptedDirectory(testDir); err != nil {
		t.Fatal("isolated latency test directory is not EFS encrypted")
	}
	state, err := store.Load(dataDir)
	if err != nil {
		t.Fatal("saved Rain data could not be read")
	}
	var node model.Node
	if selected, ok := state.Selected(); ok && selected.Protocol == "vless" && state.NodeEnabled(selected) {
		node = selected
	} else {
		for _, candidate := range state.Nodes {
			if candidate.Protocol == "vless" && state.NodeEnabled(candidate) {
				node = candidate
				break
			}
		}
	}
	if node.ID == "" {
		t.Skip("saved Rain data has no enabled VLESS node for this comparison")
	}
	settings := state.Settings
	settings.KernelPath = xray
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var cold time.Duration
	var warmed []int64
	err = isolatedProxy(ctx, node, settings, testDir, func(port int) error {
		proxy := &url.URL{Scheme: "http", Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(port))}
		coldTransport := &http.Transport{Proxy: http.ProxyURL(proxy), DisableKeepAlives: true, TLSHandshakeTimeout: 4 * time.Second, ResponseHeaderTimeout: 4 * time.Second}
		coldClient := &http.Client{Transport: coldTransport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		defer coldTransport.CloseIdleConnections()
		var target string
		var requestErr error
		for _, candidate := range delayTargets {
			cold, requestErr = coldLatencySample(ctx, coldClient, candidate)
			if requestErr == nil {
				target = candidate
				break
			}
		}
		if requestErr != nil || target == "" {
			return errors.New("isolated cold HTTPS sample failed")
		}

		warmTransport := &http.Transport{
			Proxy: http.ProxyURL(proxy), TLSHandshakeTimeout: 4 * time.Second,
			ResponseHeaderTimeout: 4 * time.Second, MaxIdleConnsPerHost: 2, MaxConnsPerHost: 2,
		}
		warmClient := &http.Client{Transport: warmTransport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		defer warmTransport.CloseIdleConnections()
		for range 3 {
			delay, sampleErr := measureWarmedTarget(ctx, warmClient, target)
			if sampleErr != nil {
				return errors.New("isolated warmed HTTPS sample failed")
			}
			warmed = append(warmed, delay.Milliseconds())
		}
		return nil
	})
	if err != nil {
		t.Fatal("selected node latency comparison failed")
	}
	if err := assertProbeCleanup(testDir); err != nil {
		t.Fatal("latency comparison left an isolated probe process or directory")
	}
	t.Logf("selected VLESS node latency (ms): cold HTTPS request=%d; warmed HTTPS samples=%v", cold.Milliseconds(), warmed)
}

func coldLatencySample(ctx context.Context, client *http.Client, target string) (time.Duration, error) {
	requestCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(requestCtx, http.MethodGet, target, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Cache-Control", "no-cache, no-store")
	started := time.Now()
	response, err := client.Do(req)
	elapsed := time.Since(started)
	if err != nil {
		return 0, err
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 1024))
	if response.StatusCode != http.StatusNoContent {
		return 0, errors.New("connectivity endpoint returned a non-204 status")
	}
	return max(time.Millisecond, elapsed), nil
}

// Ensure the test cannot accidentally target the formal app directory.
func liveRainDataPathIsSeparate(t *testing.T, dataDir, testDir string) {
	t.Helper()
	data, err := filepath.Abs(dataDir)
	if err != nil {
		t.Fatal("saved Rain data path is invalid")
	}
	work, err := filepath.Abs(testDir)
	if err != nil {
		t.Fatal("isolated EFS directory path is invalid")
	}
	rel, err := filepath.Rel(data, work)
	if err != nil || rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))) {
		t.Fatal("isolated EFS directory must be separate from saved Rain data")
	}
}
