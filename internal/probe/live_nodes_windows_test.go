//go:build windows

package probe

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"rain/internal/kernel"
	"rain/internal/model"
	"rain/internal/neoimport"
	"rain/internal/platform"
)

// TestLiveSnapshotProtocolStability is an opt-in test against the existing Neo
// snapshot. It reports only protocol counts and timings; credentials, names,
// addresses, pins and Xray output stay inside memory or the EFS test directory.
func TestLiveSnapshotProtocolStability(t *testing.T) {
	source := os.Getenv("RAIN_LIVE_NEO_DATA")
	testDir := os.Getenv("RAIN_LIVE_EFS_TEST_DIR")
	xray := os.Getenv("RAIN_XRAY_TEST")
	if source == "" || testDir == "" || xray == "" {
		t.Skip("requires explicit live snapshot, EFS test directory and Xray paths")
	}
	if err := requireEncryptedDirectory(testDir); err != nil {
		t.Fatal("isolated test directory is not EFS encrypted")
	}
	state, report, err := neoimport.Read(source)
	if err != nil {
		t.Fatal("Neo snapshot could not be read")
	}
	if report.SkippedNodes != 0 || report.UnsupportedSubscriptions != 0 {
		t.Fatalf("snapshot contains unsupported records: skipped=%d subscriptions=%d", report.SkippedNodes, report.UnsupportedSubscriptions)
	}
	settings := state.Settings
	settings.KernelPath = xray
	counts := map[string]int{}
	var vlessNodes, allHysteria, enabledHysteria []model.Node
	for _, node := range state.Nodes {
		counts[node.Protocol]++
		if node.Protocol == "vless" && state.NodeEnabled(node) {
			vlessNodes = append(vlessNodes, node)
		}
		if node.Protocol == "hysteria2" {
			allHysteria = append(allHysteria, node)
			if state.NodeEnabled(node) {
				enabledHysteria = append(enabledHysteria, node)
			}
		}
	}
	if len(vlessNodes) == 0 || len(allHysteria) == 0 {
		t.Fatalf("expected enabled VLESS and Hysteria2 nodes; counts=%v", counts)
	}
	withPortRange, basePortInRange := 0, 0
	for _, node := range allHysteria {
		if node.PortRange != "" {
			withPortRange++
			if portInsideRanges(node.Port, node.PortRange) {
				basePortInRange++
			}
		}
	}
	t.Logf("snapshot protocol counts: VLESS=%d Hysteria2=%d; enabled Hysteria2=%d; mport ranges=%d/%d; initial port in advertised range=%d/%d", counts["vless"], counts["hysteria2"], len(enabledHysteria), withPortRange, len(allHysteria), basePortInRange, len(allHysteria))

	// Run every imported profile through the exact bundled Xray parser without
	// opening a socket. Temporary configs are created only under the EFS folder.
	for i, node := range state.Nodes {
		config, configErr := kernel.Config(node, settings)
		if configErr != nil {
			t.Fatalf("Rain config generation failed: protocol=%s item=%d", node.Protocol, i+1)
		}
		dir, createErr := os.MkdirTemp(testDir, "config-check-")
		if createErr != nil {
			t.Fatal("isolated Xray check directory could not be created")
		}
		configPath := filepath.Join(dir, "config.json")
		writeErr := os.WriteFile(configPath, config, 0600)
		if writeErr == nil {
			writeErr = requireEncryptedFile(configPath)
		}
		if writeErr == nil {
			cmd := exec.Command(xray, "run", "-test", "-config", configPath)
			output, runErr := cmd.CombinedOutput()
			if runErr != nil {
				writeErr = runErr
				_ = output // Xray diagnostics can contain node details; never print them.
			}
		}
		_ = os.RemoveAll(dir)
		if writeErr != nil {
			t.Fatalf("bundled Xray config check failed: protocol=%s item=%d", node.Protocol, i+1)
		}
	}
	t.Logf("bundled Xray configuration checks passed for %d imported nodes", len(state.Nodes))

	if len(enabledHysteria) == 0 {
		t.Fatal("no enabled Hysteria2 node is available for a real request")
	}
	resultPath := filepath.Join(testDir, "available-hysteria2.json")
	if err := os.Remove(resultPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal("old isolated test result could not be cleared")
	}
	hysteriaResults := make(chan Result, len(enabledHysteria))
	hysteriaCtx, cancelHysteria := context.WithTimeout(context.Background(), 4*time.Minute)
	Real(hysteriaCtx, enabledHysteria, settings, testDir, func(result Result) { hysteriaResults <- result })
	cancelHysteria()
	close(hysteriaResults)
	var available []model.Node
	var onePassMS []int64
	resultsSeen := 0
	failureCategories := make(map[string]int)
	for result := range hysteriaResults {
		resultsSeen++
		if result.Err == nil {
			onePassMS = append(onePassMS, result.Delay.Milliseconds())
			for _, node := range enabledHysteria {
				if node.ID == result.ID {
					available = append(available, node)
					break
				}
			}
		} else {
			failureCategories[classifyProbeError(result.Err)]++
		}
	}
	if resultsSeen < len(enabledHysteria) {
		failureCategories["未完成"] += len(enabledHysteria) - resultsSeen
	}
	t.Logf("small HTTPS 204 requests: Hysteria2=%d/%d successful; successful latency ms=%v; failure categories=%v", len(available), len(enabledHysteria), onePassMS, failureCategories)
	if len(available) == 0 {
		t.Fatal("no enabled Hysteria2 node passed the real HTTPS request")
	}
	firstPassCount := len(available)
	passed := make(map[string]bool, len(available))
	for _, node := range available {
		passed[node.ID] = true
	}
	var retryNodes []model.Node
	for _, node := range enabledHysteria {
		if !passed[node.ID] {
			retryNodes = append(retryNodes, node)
		}
	}
	if len(retryNodes) > 0 {
		retryResults := make(chan Result, len(retryNodes))
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		Real(ctx, retryNodes, settings, testDir, func(result Result) { retryResults <- result })
		cancel()
		close(retryResults)
		for result := range retryResults {
			if result.Err == nil && !passed[result.ID] {
				passed[result.ID] = true
				for _, node := range retryNodes {
					if node.ID == result.ID {
						available = append(available, node)
						break
					}
				}
			}
		}
	}
	t.Logf("Hysteria2 retry result: first pass=%d/%d; after one bounded retry=%d/%d", firstPassCount, len(enabledHysteria), len(available), len(enabledHysteria))
	if err := assertProbeCleanup(testDir); err != nil {
		t.Fatal("Hysteria2 test left a worker or temporary config")
	}
	resourceStats := newLiveResourceTracker()
	resourceStop := make(chan struct{})
	resourceDone := make(chan struct{})
	go resourceStats.run(resourceStop, resourceDone)
	var stopResourceOnce sync.Once
	stopResource := func() { stopResourceOnce.Do(func() { close(resourceStop); <-resourceDone }) }
	defer stopResource()

	// Three complete start/request/stop cycles establish a stable Hysteria2
	// candidate while keeping the total data volume small.
	hysteriaStable := false
	var hysteriaStableNode model.Node
	var hysteriaRepeatMS []int64
	for _, node := range available[:min(3, len(available))] {
		stable := true
		cycleMS := make([]int64, 0, 3)
		for round := 1; round <= 3; round++ {
			result := runSingleLiveRequest(node, settings, testDir)
			if result.Err != nil {
				stable = false
				break
			}
			cycleMS = append(cycleMS, result.Delay.Milliseconds())
		}
		if stable {
			hysteriaStable = true
			hysteriaStableNode = node
			hysteriaRepeatMS = cycleMS
			break
		}
	}
	if !hysteriaStable {
		t.Fatal("no Hysteria2 candidate passed three consecutive start/request/stop cycles")
	}
	t.Logf("Hysteria2 repeated cycle latency (ms): %v", hysteriaRepeatMS)
	hopNode := hysteriaStableNode
	if result := runHysteriaHopContinuity(hopNode, settings, testDir); result.Err != nil {
		t.Fatal("Hysteria2 connection did not recover after the advertised port-hop interval")
	}
	t.Log("Hysteria2 two HTTPS requests succeeded across one 30-second UDP port-hop interval")
	wrongPinNode := hysteriaStableNode
	wrongPinNode.CertPin = strings.Repeat("0", 64)
	if err := wrongPinNode.Normalize(); err != nil {
		t.Fatal("wrong-pin negative check could not be prepared")
	}
	wrongPinResult := runSingleLiveRequest(wrongPinNode, settings, testDir)
	if wrongPinResult.Err == nil {
		t.Fatal("Hysteria2 accepted a deliberately incorrect certificate pin")
	}
	t.Log("Hysteria2 incorrect certificate pin was rejected")

	// Prefer the currently selected VLESS node, then use enabled primary-feed
	// nodes as fallbacks. Disabled subscriptions are never contacted.
	vlessCandidates := orderVLESSCandidates(state, vlessNodes)
	vlessStable := false
	var vlessRepeatMS []int64
	for _, node := range vlessCandidates[:min(3, len(vlessCandidates))] {
		stable := true
		cycleMS := make([]int64, 0, 3)
		for round := 1; round <= 3; round++ {
			result := runSingleLiveRequest(node, settings, testDir)
			if result.Err != nil {
				stable = false
				break
			}
			cycleMS = append(cycleMS, result.Delay.Milliseconds())
		}
		if stable {
			vlessStable = true
			vlessRepeatMS = cycleMS
			break
		}
	}
	if !vlessStable {
		t.Fatal("no enabled VLESS candidate passed three consecutive start/request/stop cycles")
	}
	t.Logf("VLESS repeated cycle latency (ms): %v", vlessRepeatMS)
	if err := assertProbeCleanup(testDir); err != nil {
		t.Fatal("repeated protocol checks left a worker or temporary config")
	}
	stopResource()
	peakMB, cpuSeconds, averageCPU, peakProcesses, samples := resourceStats.summary()
	t.Logf("Xray active-proxy resource sample: peak private resident=%.1f MiB; CPU=%.2f s; average CPU=%.1f%%; peak processes=%d; samples=%d at 100 ms", peakMB, cpuSeconds, averageCPU, peakProcesses, samples)

	ids := make([]string, 0, len(available))
	for _, node := range available {
		ids = append(ids, node.ID)
	}
	b, err := json.Marshal(ids)
	if err != nil {
		t.Fatal("verified node ID list could not be encoded")
	}
	if err := os.WriteFile(resultPath, b, 0600); err != nil || requireEncryptedFile(resultPath) != nil {
		t.Fatal("verified node list could not be stored in EFS")
	}
	t.Logf("stability result: Hysteria2 and VLESS each passed three repeated cycles; available Hysteria2=%d; temporary processes/configs cleaned", len(ids))
}

func runSingleLiveRequest(node model.Node, settings model.Settings, testDir string) Result {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	results := make(chan Result, 1)
	Real(ctx, []model.Node{node}, settings, testDir, func(result Result) { results <- result })
	select {
	case result := <-results:
		return result
	default:
		return Result{ID: node.ID, Err: context.DeadlineExceeded}
	}
}

func runHysteriaHopContinuity(node model.Node, settings model.Settings, testDir string) Result {
	ports, err := temporaryPorts()
	if err != nil {
		return Result{ID: node.ID, Err: errors.New("temporary proxy ports unavailable")}
	}
	settings.SOCKSPort, settings.HTTPPort = ports[0], ports[1]
	work, err := os.MkdirTemp(testDir, "hop-check-")
	if err != nil {
		return Result{ID: node.ID, Err: errors.New("isolated proxy directory unavailable")}
	}
	defer os.RemoveAll(work)
	wake := make(chan struct{}, 1)
	core := kernel.New(work, func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	})
	defer core.Close()
	if err := core.Start(node, settings); err != nil {
		return Result{ID: node.ID, Err: errors.New("proxy start failed")}
	}
	startup := time.NewTimer(8 * time.Second)
	defer startup.Stop()
	readyTick := time.NewTicker(50 * time.Millisecond)
	defer readyTick.Stop()
	for {
		status, _ := core.Snapshot()
		if status.Phase == kernel.Running {
			break
		}
		if status.Phase == kernel.Idle {
			return Result{ID: node.ID, Err: errors.New("proxy stopped before ready")}
		}
		select {
		case <-wake:
		case <-readyTick.C:
		case <-startup.C:
			return Result{ID: node.ID, Err: errors.New("proxy startup timeout")}
		}
	}
	proxy := &url.URL{Scheme: "http", Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(settings.HTTPPort))}
	transport := &http.Transport{Proxy: http.ProxyURL(proxy), DisableKeepAlives: true}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
	defer cancel()
	first, err := delayThroughProxy(ctx, client, delayTargets[:1])
	if err != nil {
		return Result{ID: node.ID, Err: err}
	}
	interval := time.NewTimer(31 * time.Second)
	defer interval.Stop()
	select {
	case <-ctx.Done():
		return Result{ID: node.ID, Err: ctx.Err()}
	case <-interval.C:
	}
	second, err := delayThroughProxy(ctx, client, delayTargets[:1])
	if err != nil {
		return Result{ID: node.ID, Delay: first, Err: err}
	}
	core.Stop()
	stopDeadline := time.NewTimer(6 * time.Second)
	defer stopDeadline.Stop()
	stopTick := time.NewTicker(50 * time.Millisecond)
	defer stopTick.Stop()
	for {
		status, _ := core.Snapshot()
		if status.Phase == kernel.Idle {
			break
		}
		select {
		case <-wake:
		case <-stopTick.C:
		case <-stopDeadline.C:
			return Result{ID: node.ID, Err: errors.New("proxy stop timeout")}
		}
	}
	return Result{ID: node.ID, Delay: first + second}
}

func orderVLESSCandidates(state model.State, nodes []model.Node) []model.Node {
	ordered := make([]model.Node, 0, len(nodes))
	seen := make(map[string]bool, len(nodes))
	appendNode := func(node model.Node) {
		if node.Protocol == "vless" && state.NodeEnabled(node) && !seen[node.ID] {
			ordered = append(ordered, node)
			seen[node.ID] = true
		}
	}
	if selected, ok := state.Selected(); ok {
		appendNode(selected)
	}
	for _, node := range nodes {
		if node.SubscriptionID == state.PrimarySubscriptionID {
			appendNode(node)
		}
	}
	for _, node := range nodes {
		appendNode(node)
	}
	return ordered
}

func assertProbeCleanup(testDir string) error {
	_, participants, _ := platform.MemoryParticipants()
	if participants != 0 {
		return os.ErrInvalid
	}
	left, err := filepath.Glob(filepath.Join(testDir, "probe-*"))
	if err != nil || len(left) != 0 {
		return os.ErrInvalid
	}
	return nil
}

func requireEncryptedDirectory(path string) error {
	attrs, err := windows.GetFileAttributes(windows.StringToUTF16Ptr(path))
	if err != nil || attrs&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || attrs&windows.FILE_ATTRIBUTE_ENCRYPTED == 0 {
		return os.ErrPermission
	}
	return nil
}

func requireEncryptedFile(path string) error {
	attrs, err := windows.GetFileAttributes(windows.StringToUTF16Ptr(path))
	if err != nil || attrs&windows.FILE_ATTRIBUTE_ENCRYPTED == 0 {
		return os.ErrPermission
	}
	return nil
}

func classifyProbeError(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "超时"
	}
	message := strings.ToLower(err.Error())
	if strings.Contains(message, "x509") || strings.Contains(message, "certificate") || strings.Contains(message, "pin") || strings.Contains(message, "证书") {
		return "TLS/证书"
	}
	if strings.Contains(message, "timeout") || strings.Contains(message, "超时") {
		return "超时"
	}
	if strings.Contains(message, "http") {
		return "请求目标"
	}
	return "连接失败"
}

func portInsideRanges(port int, ranges string) bool {
	for _, part := range strings.Split(ranges, ",") {
		first, last, ranged := strings.Cut(strings.TrimSpace(part), "-")
		start, startErr := strconv.Atoi(first)
		if !ranged {
			last = first
		}
		end, endErr := strconv.Atoi(last)
		if startErr == nil && endErr == nil && port >= start && port <= end {
			return true
		}
	}
	return false
}

type liveResourceTracker struct {
	mu             sync.Mutex
	peakPrivate    uint64
	peakProcesses  int
	samples        int
	cpuByProcessID map[uint32]float64
	firstSeen      time.Time
	lastSeen       time.Time
}

func newLiveResourceTracker() *liveResourceTracker {
	return &liveResourceTracker{cpuByProcessID: make(map[uint32]float64)}
}

func (r *liveResourceTracker) run(stop <-chan struct{}, done chan<- struct{}) {
	defer close(done)
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	reader := &platform.MemoryReader{}
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			memory := reader.Read()
			cpu, processCount := snapshotXrayCPU()
			r.mu.Lock()
			r.samples++
			if memory.Kernel.Known && memory.Kernel.Bytes > r.peakPrivate {
				r.peakPrivate = memory.Kernel.Bytes
			}
			if memory.KernelProcesses > r.peakProcesses {
				r.peakProcesses = memory.KernelProcesses
			}
			if processCount > r.peakProcesses {
				r.peakProcesses = processCount
			}
			if processCount > 0 {
				now := time.Now()
				if r.firstSeen.IsZero() {
					r.firstSeen = now
				}
				r.lastSeen = now
			}
			for pid, seconds := range cpu {
				if seconds > r.cpuByProcessID[pid] {
					r.cpuByProcessID[pid] = seconds
				}
			}
			r.mu.Unlock()
		}
	}
}

func (r *liveResourceTracker) summary() (peakMiB, cpuSeconds, averageCPU float64, peakProcesses, samples int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	peakMiB = float64(r.peakPrivate) / (1 << 20)
	peakProcesses, samples = r.peakProcesses, r.samples
	for _, seconds := range r.cpuByProcessID {
		cpuSeconds += seconds
	}
	if duration := r.lastSeen.Sub(r.firstSeen).Seconds(); duration > 0 {
		averageCPU = cpuSeconds / duration * 100
	}
	return
}

func snapshotXrayCPU() (map[uint32]float64, int) {
	result := make(map[uint32]float64)
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return result, 0
	}
	defer windows.CloseHandle(snapshot)
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snapshot, &entry); err != nil {
		return result, 0
	}
	for {
		if strings.EqualFold(windows.UTF16ToString(entry.ExeFile[:]), "xray.exe") {
			handle, openErr := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, entry.ProcessID)
			if openErr == nil {
				var created, exited, kernel, user windows.Filetime
				if windows.GetProcessTimes(handle, &created, &exited, &kernel, &user) == nil {
					kernelTicks := uint64(kernel.HighDateTime)<<32 | uint64(kernel.LowDateTime)
					userTicks := uint64(user.HighDateTime)<<32 | uint64(user.LowDateTime)
					result[entry.ProcessID] = float64(kernelTicks+userTicks) / 1e7
				}
				windows.CloseHandle(handle)
			}
		}
		if windows.Process32Next(snapshot, &entry) != nil {
			break
		}
	}
	return result, len(result)
}
