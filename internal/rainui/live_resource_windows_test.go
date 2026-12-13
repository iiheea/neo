//go:build windows && amd64

package rainui

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os"
	"path/filepath"
	"runtime/debug"
	"runtime/pprof"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"rain/internal/client"
	"rain/internal/kernel"
	"rain/internal/network"
	"rain/internal/platform"
	"rain/internal/store"

	"github.com/hajimehoshi/ebiten/v2"
)

func TestMain(m *testing.M) {
	if network.HandleAdapterInventory(os.Args[1:]) {
		return
	}
	os.Exit(m.Run())
}

// An explicit, isolated live-controller test. This measures UI and its owned
// cores at the same instant, with Controller.Tick and shared presentation.
// Service diagnostics are explicitly opt-in because StabilityCheck suppresses
// their automatic launch. It never activates a visible desktop window.
func TestLiveUIAndOwnedCoreResources(t *testing.T) {
	if os.Getenv("RAIN_LIVE_UI_RESOURCE") != "1" {
		t.Skip("explicit isolated live-resource run required")
	}
	formal, work := os.Getenv("RAIN_DATA_DIR"), os.Getenv("RAIN_UI_RESOURCE_WORK")
	rel, err := filepath.Rel(filepath.Join(formal, "checks"), work)
	if err != nil || formal == "" || work == "" || rel == "." || rel == ".." || filepath.IsAbs(rel) || len(rel) < 3 || rel[:3] == "..\\" {
		t.Fatal("isolated checks directory required")
	}
	original, err := os.ReadFile(filepath.Join(formal, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(original)
	state, err := store.Load(formal)
	if err != nil {
		t.Fatal(err)
	}
	state.Settings = state.Settings.Copy()
	state.Settings.KernelPath = filepath.Join(filepath.Dir(work), "runtime", "xray.exe")
	state.Settings.SystemProxy = os.Getenv("RAIN_RESOURCE_SYSTEM") == "1"
	state.Settings.TUN = os.Getenv("RAIN_UI_RESOURCE_TUN") == "1"
	if state.Settings.SystemProxy && state.Settings.TUN {
		t.Fatal("choose one test ingress at a time")
	}
	seconds := 90
	if raw := os.Getenv("RAIN_RESOURCE_DURATION"); raw != "" {
		seconds, err = strconv.Atoi(raw)
		if err != nil || seconds < 90 || seconds > 1800 {
			t.Fatal("invalid observation duration")
		}
	}
	state.Settings.AutoStart, state.Settings.AutoUpdate = false, false
	for _, port := range []*int{&state.Settings.HTTPPort, &state.Settings.SOCKSPort} {
		l, e := net.Listen("tcp4", "127.0.0.1:0")
		if e != nil {
			t.Fatal(e)
		}
		*port = l.Addr().(*net.TCPAddr).Port
		l.Close()
	}
	if err = store.Save(work, state); err != nil {
		t.Fatal(err)
	}
	oldGC := debug.SetGCPercent(50) // Same startup policy as cmd/rain; no forced GC.
	defer debug.SetGCPercent(oldGC)
	report := map[string]any{"passed": false, "tun": state.Settings.TUN, "system_proxy": state.Settings.SystemProxy, "requested_seconds": seconds, "scope": "same process UI plus owned cores; permanently hidden shared presentation; not visible compositor acceptance", "forced_gc": false, "network_actions": true}
	report["heap_profiles_enabled"] = os.Getenv("RAIN_UI_RESOURCE_HEAP") == "1"
	report["service_diagnostics_enabled"] = os.Getenv("RAIN_UI_RESOURCE_DIAGNOSTICS") == "1"
	defer func() {
		current, e := os.ReadFile(filepath.Join(formal, "state.json"))
		same := e == nil && sha256.Sum256(current) == digest
		report["formal_account_unchanged"] = same
		if !same {
			t.Error("formal account changed")
		}
		report["passed"] = !t.Failed()
		b, e := json.MarshalIndent(report, "", "  ")
		if e != nil {
			t.Error(e)
			return
		}
		if e = os.WriteFile(filepath.Join(work, "live-ui-resources.json"), b, 0600); e != nil {
			t.Error(e)
		}
	}()
	stop := captureLiveUIResources()
	defer stop()
	width, height := 1280, 800
	if os.Getenv("RAIN_UI_RESOURCE_LARGE") == "1" {
		width, height = 1920, 1080
	}
	report["requested_window"] = []int{width, height}
	ebiten.SetVulkanHiddenPresentationForTesting(true)
	ebiten.SetWindowTitle("Rain resource check")
	ebiten.SetWindowSize(width, height)
	ebiten.SetWindowDecorated(false)
	ebiten.SetWindowVisible(false)
	ebiten.SetWindowClosingHandled(true)
	ebiten.SetRunnableOnUnfocused(true)
	ebiten.SetScreenClearedEveryFrame(false)
	ebiten.SetTPS(60)
	g, err := New(work, Options{StabilityCheck: true, StabilitySeconds: seconds})
	if err != nil {
		t.Fatal("isolated UI initialization failed; inspect protected account")
	}
	// Replace only the test's read-only controller with the real implementation.
	// No production flag is added and the source account is never passed to it.
	g.controller.Close()
	g.controller = client.New(work, false)
	g.controller.Poll()
	g.view = g.controller.View()
	if g.controller.LoadError() != nil {
		g.Close()
		t.Fatal("isolated controller did not load")
	}
	// Reuse the animated page interval recorder. The isolated wrapper, not
	// runtimeCheck.update, controls the duration and actual connected state.
	collector := &runtimeCheck{start: time.Now(), scene: "saved-stability", externallyDriven: true}
	g.measure = collector
	wrapper := &liveResourceGame{Game: g, t: t, started: time.Now(), collector: collector, httpPort: state.Settings.HTTPPort, tun: state.Settings.TUN, report: report}
	var diagnosticsOnce sync.Once
	wrapper.recordDiagnostics = func() {
		diagnosticsOnce.Do(func() {
			if d := g.diagnostic; d != nil {
				rows := make([]map[string]any, 0, len(g.diagnosticRows))
				for _, row := range g.diagnosticRows {
					rows = append(rows, map[string]any{"name": row.name, "status": row.status, "label": row.label, "detail": row.detail, "response": row.response, "ms": row.ms})
				}
				report["service_diagnostics"] = map[string]any{"triggered": wrapper.diagnosticsStarted, "completed": d.finished, "passed": d.passed, "total": len(rows), "active_before_close": d.active, "rows": rows}
				if wrapper.diagnosticsStarted && (d.active || d.finished != len(rows) || d.passed != len(rows) || len(rows) < 10) {
					t.Error("service diagnostics did not complete within the observation")
				}
			}
			if os.Getenv("RAIN_UI_RESOURCE_DIAGNOSTICS") == "1" && (!wrapper.diagnosticsStarted || g.diagnostic == nil) {
				t.Error("requested service checks missing")
			}
		})
	}
	defer func() {
		if wrapper.probeCancel != nil {
			wrapper.probeCancel()
		}
		wrapper.probeJobs.Wait()
		wrapper.recordDiagnostics()
		owned := wrapper.owned
		closedAt := time.Now()
		g.Close()
		report["close_ms"] = float64(time.Since(closedAt)) / float64(time.Millisecond)
		if owned.Name != "" && owned.GUID != "" {
			check := func() bool {
				present, err := network.TUNAdapterPresent(owned.Name, owned.GUID)
				if err != nil {
					t.Error("cannot check interfaces")
					return true
				}
				return present
			}
			present := check()
			report["interface_visible_after_close"] = present
			if present {
				t.Error("owned TUN interface remains after Close")
			}
			if _, e := os.Stat(filepath.Join(work, "tun-lease.json")); e == nil {
				report["recovery_record_after_close"] = true
				for i := 0; i < 40; i++ {
					if !check() {
						break
					}
					time.Sleep(100 * time.Millisecond)
				}
				report["interface_recheck_ms"] = time.Since(closedAt).Milliseconds()
				report["interface_visible_recheck"] = check()
			}
		}
		capture := stop()
		report["resource_samples"] = capture.Rows
		report["resident_budget"] = capture.Budget
		if !capture.Budget.Passed {
			t.Errorf("private resident budget failed: peak=%d bytes, unknown=%d, max gap=%s, cores observed=%t", capture.Budget.Peak, capture.Budget.Unknown, capture.Budget.MaxGap, capture.Budget.SawCore)
		}
		var reader platform.MemoryReader
		after := reader.Read()
		report["resources_after_close"] = after
		report["render_samples"] = collector.samples
		report["drawn_frames"] = g.frames
		report["actual_layout"] = []float64{g.w, g.h}
		report["animation_pacing"] = collector.pacingReport()
		for i := range pageNames {
			p := collector.pacing[fmt.Sprintf("saved-page-%d", i)]
			if p == nil || len(p.intervals) == 0 {
				t.Errorf("page %d has no frame intervals", i)
			}
		}
		if wrapper.observedUntil.IsZero() {
			t.Error("observation stopped early")
		} else if !wrapper.finished {
			t.Error("observation complete but shutdown failed")
		}
		report["long_frame_events"] = collector.longFrameEvents
		report["page_transitions"] = collector.navigation.report()
		if err := collector.navigation.validateVisits(len(pageNames)); err != nil {
			t.Error(err)
		}
		if !wrapper.ready.IsZero() {
			end := wrapper.observedUntil
			if end.IsZero() {
				end = wrapper.lastConnected
			}
			elapsed := end.Sub(wrapper.ready)
			report["connected_seconds"] = elapsed.Seconds()
			if elapsed < time.Duration(seconds)*time.Second {
				t.Error("connected observation shorter than requested")
			}
		}
		if after.KernelProcesses != 0 {
			t.Error("owned cores remain after Close")
		}
		for _, name := range []string{"tun-lease.json", "system-proxy-lease.json"} {
			if _, e := os.Stat(filepath.Join(work, name)); !os.IsNotExist(e) {
				t.Errorf("%s remains after Close", name)
			}
		}
		if dirs, e := filepath.Glob(filepath.Join(work, "tun-session-*")); e != nil || len(dirs) != 0 {
			t.Error("TUN temporary session still present after Close")
		}
	}()
	g.controller.Connect()
	err = ebiten.RunGameWithOptions(wrapper, &ebiten.RunGameOptions{ScreenTransparent: true, GraphicsLibrary: ebiten.GraphicsLibraryVulkan, InitUnfocused: true, SkipTaskbar: true})
	if err != nil {
		t.Error("isolated UI loop failed", err)
	}
	if wrapper.ready.IsZero() {
		t.Error("live controller never became ready")
	}
	if !wrapper.probed {
		t.Error("bounded live request did not complete")
	}
}

// Test-only linker option: also exercise the normal user disconnect path.
var resourceDisconnect string

type liveResourceGame struct {
	*Game
	disconnectAt                 time.Time
	lastConnected, observedUntil time.Time
	owned                        struct {
		Name string `json:"adapterName"`
		GUID string `json:"adapterGuid"`
	}
	t                  *testing.T
	started, ready     time.Time
	collector          *runtimeCheck
	sampled            int
	httpPort           int
	tun                bool
	probe              chan map[string]any
	probeCancel        context.CancelFunc
	probeJobs          sync.WaitGroup
	probed             bool
	finished           bool
	lastDrawDeadline   time.Time
	diagnosticsStarted bool
	recordDiagnostics  func()
	report             map[string]any
}

// The last update can both request a page and reach the end of observation.
// Stop issuing inputs, let the real Draw finish, then terminate. Catch-up
// updates must not create a new navigation while this one is pending.
func (g *liveResourceGame) finishAfterDraw(now time.Time) error {
	if g.collector.navigation.started.IsZero() {
		if !g.lastDrawDeadline.IsZero() && (g.collector.lastDrawComplete.IsZero() || !g.collector.lastDrawComplete.Before(g.lastDrawDeadline)) {
			return fmt.Errorf("last page draw missed exit deadline")
		}
		g.finished = true
		return ebiten.Termination
	}
	if g.lastDrawDeadline.IsZero() {
		g.lastDrawDeadline = now.Add(time.Second)
	}
	if !now.Before(g.lastDrawDeadline) {
		return fmt.Errorf("last requested page was not drawn before exit")
	}
	return nil
}

func (g *liveResourceGame) Update() error {
	if !g.lastDrawDeadline.IsZero() {
		return g.finishAfterDraw(time.Now())
	}
	if err := g.Game.Update(); err != nil {
		return err
	}
	now := time.Now()
	g.controller.Tick(now) // Automated checks normally skip real background jobs.
	if !g.disconnectAt.IsZero() {
		g.report["disconnect_ms"] = now.Sub(g.disconnectAt).Milliseconds()
		if g.view.Network.Error != "" || now.Sub(g.disconnectAt) > 15*time.Second {
			g.report["disconnect_error"] = disconnectErrorCategory(g.view.Network.Error)
			g.t.Error("explicit disconnect failed or timed out")
			return ebiten.Termination
		}
		if g.view.Status.Phase == kernel.Idle && !g.view.Network.Busy && !g.view.Network.SystemProxy && !g.view.Network.TUN {
			g.report["explicit_disconnect"] = true
			return g.finishAfterDraw(now)
		}
		return nil
	}
	if g.view.Network.Error != "" {
		g.report["ingress_failure_stage"] = liveFailureStage(g.view.Network.Error, g.view.Logs)
		g.t.Error("live ingress reported an error; see isolated logs")
		return ebiten.Termination
	}
	if g.ready.IsZero() && now.Sub(g.started) > 30*time.Second {
		g.t.Error("live startup exceeded 30 seconds")
		return ebiten.Termination
	}
	ingressReady := (!g.tun || g.view.Network.TUN) && (g.report["system_proxy"] != true || g.view.Network.SystemProxy)
	if g.ready.IsZero() && g.view.Status.Phase == kernel.Running && !g.view.Network.Busy && ingressReady {
		if g.report["system_proxy"] == true {
			actual, e := network.NewProxyLease(g.dir, g.httpPort).State(g.httpPort)
			if e != nil || !actual.Effective {
				g.t.Error("system proxy not effective")
				return ebiten.Termination
			}
			g.report["system_proxy_verified"] = true
		}
		g.ready = now
		if g.tun {
			b, e := os.ReadFile(filepath.Join(g.dir, "tun-lease.json"))
			if e != nil || json.Unmarshal(b, &g.owned) != nil || g.owned.Name == "" || g.owned.GUID == "" {
				g.t.Error("TUN identity missing at connection")
				return ebiten.Termination
			}
		}
		g.report["startup_ms"] = now.Sub(g.started).Milliseconds()
		g.probe = make(chan map[string]any, 1)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		g.probeCancel = cancel
		g.probeJobs.Add(1)
		go func() { defer g.probeJobs.Done(); g.probe <- liveUIRequest(ctx, g.httpPort, g.tun) }()
	}
	if !g.ready.IsZero() && (g.view.Status.Phase != kernel.Running || !ingressReady) {
		g.t.Error("live connection stopped during observation")
		return ebiten.Termination
	}
	if !g.ready.IsZero() {
		g.lastConnected = now
	}
	if !g.ready.IsZero() && !g.diagnosticsStarted && now.Sub(g.ready) >= 2*time.Second && os.Getenv("RAIN_UI_RESOURCE_DIAGNOSTICS") == "1" {
		g.diagnosticsStarted = true
		if g.diagnostic != nil {
			g.diagnostic.autoPending = false
		}
		g.diagnosticMode = 1
		g.startDiagnostics()
	}
	select {
	case result := <-g.probe:
		g.probed = true
		g.report["request"] = result
		if result["passed"] != true {
			g.t.Error("bounded live request failed; original evidence retained")
		}
	default:
	}
	if int(now.Sub(g.started).Seconds())/10 > g.sampled {
		g.sampled++
		g.collector.sample(g.Game, fmt.Sprintf("live-%ds", g.sampled*10))
		if os.Getenv("RAIN_UI_RESOURCE_HEAP") == "1" && (g.sampled == 3 || g.sampled == 6 || g.sampled == 8) {
			// Existing sampled heap only: never request GC. These files stay in
			// the encrypted isolated account and are not copied into evidence.
			path := filepath.Join(g.dir, fmt.Sprintf("heap-%ds.pprof", g.sampled*10))
			f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if err == nil {
				err = pprof.WriteHeapProfile(f)
				if closeErr := f.Close(); err == nil {
					err = closeErr
				}
			}
			if err != nil {
				g.t.Error("protected heap capture failed")
			}
		}
	}
	if g.page == 2 && g.updateTick%60 == 1 && len(g.view.State.Subscriptions) > 0 {
		g.toggleSubscription(g.view.State.Subscriptions[(g.updateTick/300)%uint64(len(g.view.State.Subscriptions))].ID)
	}
	// Neither startup nor teardown counts towards the connected interval.
	if !g.ready.IsZero() && now.Sub(g.ready) >= time.Duration(g.options.StabilitySeconds)*time.Second {
		g.observedUntil = now
		g.collector.sample(g.Game, "live-end")
		if g.probeCancel != nil {
			g.probeCancel()
		}
		g.probeJobs.Wait()
		if resourceDisconnect == "1" {
			g.recordDiagnostics()
			g.disconnectAt = time.Now()
			g.controller.Connect()
			return nil
		}
		return g.finishAfterDraw(now)
	}
	return nil
}

func TestLiveFinalNavigationDraw(t *testing.T) {
	start := time.Unix(1710000000, 0)
	g := liveResourceGame{collector: &runtimeCheck{}}
	g.collector.navigation.request(4, 0, start)
	for _, delay := range []time.Duration{0, time.Millisecond, 100 * time.Millisecond} {
		if err := g.finishAfterDraw(start.Add(delay)); err != nil || g.finished {
			t.Fatal("stopped before rendering the final page", err)
		}
	}
	stalled := liveResourceGame{collector: &runtimeCheck{}, lastDrawDeadline: start.Add(time.Second)}
	stalled.collector.navigation.request(4, 0, start)
	if err := stalled.finishAfterDraw(start.Add(time.Second)); err == nil || err == ebiten.Termination || stalled.finished {
		t.Fatal("stalled draw accepted")
	}
	stalled.collector.lastDrawComplete = start.Add(time.Second)
	stalled.collector.navigation.complete(0, start, stalled.collector.lastDrawComplete)
	if err := stalled.finishAfterDraw(start.Add(2 * time.Second)); err == nil || err == ebiten.Termination || stalled.finished {
		t.Fatal("late draw accepted")
	}
	g.collector.lastDrawComplete = start.Add(115 * time.Millisecond)
	g.collector.navigation.complete(0, start.Add(100*time.Millisecond), g.collector.lastDrawComplete)
	if err := g.finishAfterDraw(start.Add(116 * time.Millisecond)); err != ebiten.Termination || !g.finished || g.collector.navigation.slow != 1 {
		t.Fatal("final draw missing or late interval suppressed", err)
	}
	ready := liveResourceGame{collector: &runtimeCheck{}}
	if err := ready.finishAfterDraw(start); err != ebiten.Termination || !ready.finished {
		t.Fatal("unneeded exit delay")
	}
}

// Return only a fixed stage name. The underlying error and logs can contain
// private node addresses and must not leave the isolated test account.
func liveFailureStage(message string, logs []kernel.Log) string {
	switch {
	case strings.Contains(message, "代理连通性未通过"):
		return "proxy_preflight"
	case strings.Contains(message, "TUN 接管层启动未完成"):
		return "adapter"
	case strings.Contains(message, "TUN 通路未就绪"):
		for i := len(logs) - 1; i >= 0; i-- {
			line := logs[i].Text
			switch {
			case strings.Contains(line, "系统 IPv4 DNS 就绪"):
				return "https_after_dns"
			case strings.Contains(line, "TUN UDP DNS 就绪"):
				return "system_dns"
			case strings.Contains(line, "开始启用 TUN"):
				return "bridge_dns"
			}
		}
	}
	return "unknown"
}

func disconnectErrorCategory(text string) string {
	if text == "" {
		return "timeout"
	}
	for _, category := range []string{"找不到 Rain TUN 对应设备", "Rain TUN 网卡仍存在", "Rain TUN 网卡清理失败", "TUN 网卡类型无法确认", "TUN 网卡标识已变化", "TUN 接管进程尚未退出"} {
		if strings.Contains(text, category) {
			return category
		}
	}
	return "other"
}

func liveUIRequest(ctx context.Context, port int, tun bool) map[string]any {
	tr := &http.Transport{TLSHandshakeTimeout: 5 * time.Second, MaxResponseHeaderBytes: 8192, DisableKeepAlives: true}
	if !tun {
		tr.Proxy = http.ProxyURL(&url.URL{Scheme: "http", Host: fmt.Sprintf("127.0.0.1:%d", port)})
	}
	defer tr.CloseIdleConnections()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://cp.cloudflare.com/generate_204", nil)
	start := time.Now()
	var stampsMu sync.Mutex
	stamps := make(map[string]int64)
	stamp := func(name string) {
		stampsMu.Lock()
		defer stampsMu.Unlock()
		stamps[name] = time.Since(start).Microseconds()
	}
	req = req.WithContext(httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{
		DNSStart:          func(httptrace.DNSStartInfo) { stamp("dns_start") },
		DNSDone:           func(httptrace.DNSDoneInfo) { stamp("dns_done") },
		ConnectStart:      func(string, string) { stamp("connect_start") },
		ConnectDone:       func(_, _ string, _ error) { stamp("connect_done") },
		TLSHandshakeStart: func() { stamp("tls_start") },
		TLSHandshakeDone: func(_ tls.ConnectionState, err error) {
			if err == nil {
				stamp("tls_ok")
			} else {
				stamp("tls_failed")
			}
		},
		GotFirstResponseByte: func() { stamp("first_byte") },
	}))
	response, err := (&http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
	result := map[string]any{"passed": false, "elapsed_ms": time.Since(start).Milliseconds()}
	stampsMu.Lock()
	times := make(map[string]int64, len(stamps))
	for k, v := range stamps {
		times[k] = v
	}
	stampsMu.Unlock()
	result["trace_us"] = times
	if err != nil {
		result["error"] = err.Error()
		return result
	}
	defer response.Body.Close()
	io.Copy(io.Discard, io.LimitReader(response.Body, 1024))
	result["http"] = response.StatusCode
	result["passed"] = response.StatusCode == 204 && response.TLS != nil && len(response.TLS.VerifiedChains) > 0
	return result
}

const maxResidentBytes = 250 << 20

type residentBudget struct {
	Limit      uint64                `json:"limit_bytes"`
	Peak       uint64                `json:"peak_bytes"`
	PeakSample platform.MemorySample `json:"peak_sample"`
	Unknown    int                   `json:"unknown_samples"`
	Samples    int                   `json:"sample_count"`
	MaxGap     time.Duration         `json:"max_gap_ns"`
	SawCore    bool                  `json:"saw_core"`
	Passed     bool                  `json:"passed"`
	last       time.Time
}

func (b *residentBudget) observe(s platform.MemorySample) {
	b.Samples++
	if s.SampledAt.IsZero() || s.SampledAt.Before(b.last) {
		b.Unknown++
		return
	}
	if !b.last.IsZero() {
		b.MaxGap = max(b.MaxGap, s.SampledAt.Sub(b.last))
	}
	b.last = s.SampledAt
	if !s.Host.Known || !s.Kernel.Known || s.Host.Bytes == 0 || s.KernelProcesses < 0 ||
		(s.KernelProcesses == 0) != (s.Kernel.Bytes == 0) || s.Kernel.Bytes > ^uint64(0)-s.Host.Bytes {
		b.Unknown++
		return
	}
	b.SawCore = b.SawCore || s.KernelProcesses > 0
	if total := s.Host.Bytes + s.Kernel.Bytes; total > b.Peak {
		b.Peak, b.PeakSample = total, s
	}
}

func (b *residentBudget) finish() {
	b.Limit = maxResidentBytes
	b.Passed = b.SawCore && b.Unknown == 0 && b.MaxGap <= 500*time.Millisecond && b.Peak <= b.Limit && b.Samples > 1
}

type liveResourceRow struct {
	Seconds float64               `json:"seconds"`
	Memory  platform.MemorySample `json:"memory"`
	UI      platform.Usage        `json:"ui"`
}
type liveResourceCapture struct {
	Rows   []liveResourceRow
	Budget residentBudget
}

func captureLiveUIResources() func() liveResourceCapture {
	stop, done := make(chan struct{}), make(chan struct{})
	var once sync.Once
	var capture liveResourceCapture
	started := time.Now()
	go func() {
		defer close(done)
		var reader platform.MemoryReader
		tick := time.NewTicker(50 * time.Millisecond)
		defer tick.Stop()
		var lastRow time.Time
		var generation uint64
		stopping := false
		for {
			_, changed := platform.MemoryChanges()
			s := reader.Read()
			capture.Budget.observe(s)
			// Keep periodic evidence and each membership transition, while
			// evaluating every observation, even during long runs.
			if stopping || s.Generation != generation || s.SampledAt.Sub(lastRow) >= 450*time.Millisecond {
				capture.Rows = append(capture.Rows, liveResourceRow{time.Since(started).Seconds(), s, platform.UsageNow()})
				lastRow, generation = s.SampledAt, s.Generation
			}
			if stopping {
				capture.Budget.finish()
				return
			}
			select {
			case <-stop:
				stopping = true
			case <-changed:
			case <-tick.C:
			}
		}
	}()
	return func() liveResourceCapture { once.Do(func() { close(stop) }); <-done; return capture }
}

func TestResidentBudgetRejectsLateSpikeMissingMemberAndGap(t *testing.T) {
	for _, problem := range []string{"boundary", "late", "unknown", "gap", "never-connected", "untimed", "backwards", "overflow", "ownerless", "negative-count", "empty-core"} {
		var b residentBudget
		s := platform.MemorySample{Host: platform.MemoryValue{Known: true, Bytes: 175 << 20}, Kernel: platform.MemoryValue{Known: true, Bytes: 75 << 20}, KernelProcesses: 1, SampledAt: time.Now()}
		if problem == "never-connected" {
			s.KernelProcesses, s.Kernel.Bytes = 0, 0
		}
		for i := 0; i < 5000; i++ {
			b.observe(s)
			s.SampledAt = s.SampledAt.Add(50 * time.Millisecond)
		}
		switch problem {
		case "late":
			s.Kernel.Bytes++
		case "unknown":
			s.Kernel.Known = false
		case "gap":
			s.SampledAt = s.SampledAt.Add(time.Second)
		case "untimed":
			s.SampledAt = time.Time{}
		case "backwards":
			s.SampledAt = s.SampledAt.Add(-100 * time.Millisecond)
		case "overflow":
			s.Kernel.Bytes = ^uint64(0)
		case "ownerless":
			s.KernelProcesses = 0
		case "negative-count":
			s.KernelProcesses = -1
		case "empty-core":
			s.Kernel.Bytes = 0
		}
		b.observe(s)
		b.finish()
		if b.Passed != (problem == "boundary") {
			t.Errorf("%s: %+v", problem, b)
		}
	}
}
