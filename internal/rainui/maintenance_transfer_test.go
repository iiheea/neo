package rainui

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"rain/internal/client"
	"rain/internal/maintenance"
)

// Uses an actual supplied kernel only in independent temporary directories.
// A local HTTP transfer proves a blocked install retains a verified archive,
// and that the next click installs it without another network download.
func TestMaintenanceDeferredInstallReusesActualVerifiedKernel(t *testing.T) {
	exe := os.Getenv("RAIN_XRAY_TEST")
	if exe == "" {
		t.Skip("requires the actual Xray binary for isolated UI-worker integration")
	}
	version, err := maintenance.BinaryVersion(context.Background(), "xray", exe)
	if err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	z := zip.NewWriter(&archive)
	entry, err := z.Create("xray.exe")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = entry.Write(content); err != nil {
		t.Fatal(err)
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Length", strconv.Itoa(archive.Len()))
		_, _ = w.Write(archive.Bytes())
	}))
	defer server.Close()
	dir := t.TempDir()
	oldKernel := filepath.Join(dir, "runtime", "xray.exe")
	if err = os.MkdirAll(filepath.Dir(oldKernel), 0700); err != nil {
		t.Fatal(err)
	}
	old := []byte("old core must survive deferred installation")
	if err = os.WriteFile(oldKernel, old, 0600); err != nil {
		t.Fatal(err)
	}
	c := client.NewReadOnly(dir)
	defer c.Close()
	g := &Game{dir: dir, controller: c, view: c.View()}
	g.view.State.Settings.KernelPath = oldKernel
	m := g.ensureMaintenance()
	defer g.closeMaintenance()
	m.newUpdater = func(int) *maintenance.Updater {
		return &maintenance.Updater{Client: server.Client(), APIBase: server.URL}
	}
	hash := sha256.Sum256(archive.Bytes())
	m.updates["up-xray"] = maintenance.Update{Kind: "xray", Version: version, New: true, SHA256: fmt.Sprintf("%x", hash), Asset: maintenance.Asset{URL: server.URL + "/xray.zip", Size: int64(archive.Len())}}
	if !c.SetMaintenanceBusy(true) {
		t.Fatal("cannot hold independent installation lock")
	}
	s := g.operation("up-xray")
	s.phase = "available"
	g.beginOperation("up-xray")
	waitMaintenance(t, g, func() bool { return !m.active })
	m.jobs.Wait()
	if s.phase != "ready" || s.label("检查更新") != "安装更新" || m.locked || s.busy() || s.resume {
		t.Fatalf("safe deferral presented as failure: %+v", s)
	}
	got, err := os.ReadFile(oldKernel)
	if err != nil || !bytes.Equal(got, old) {
		t.Fatal("blocked install replaced old core", err)
	}
	if c.CanMaintain() {
		t.Fatal("UI completion unlocked someone else's installation")
	}
	cached, err := filepath.Glob(filepath.Join(dir, "maintenance", "*.zip"))
	if err != nil || len(cached) != 1 {
		t.Fatal("verified archive not retained", cached, err)
	}
	c.SetMaintenanceBusy(false)
	g.beginOperation("up-xray")
	waitMaintenance(t, g, func() bool { return !m.active })
	m.jobs.Wait()
	if s.phase != "done" || m.locked || !c.CanMaintain() || requests.Load() != 1 {
		t.Fatalf("cached installation failed: phase=%s lock=%v requests=%d", s.phase, m.locked, requests.Load())
	}
	installed, err := maintenance.BinaryVersion(context.Background(), "xray", oldKernel)
	if err != nil || installed != version {
		t.Fatal("wrong installed binary", installed, err)
	}
	entries, err := os.ReadDir(filepath.Join(dir, "maintenance"))
	if err != nil || len(entries) != 0 {
		t.Fatal("successful install left temporary files", entries, err)
	}
}

func waitMaintenance(t *testing.T, g *Game, condition func() bool) {
	t.Helper()
	deadline := time.NewTimer(25 * time.Second)
	defer deadline.Stop()
	for !condition() {
		select {
		case event := <-g.maintenance.events:
			g.applyMaintenanceEvent(event)
		case <-deadline.C:
			t.Fatalf("maintenance did not settle: active=%v phase=%s progress=%d", g.maintenance.active, g.operation("up-xray").phase, g.operation("up-xray").percent)
		}
	}
}

// Exercise the real UI worker and real HTTP body cancellation twice. The final
// payload is deliberately not an executable archive: it must be rejected before
// replacing the existing kernel, even though its size and SHA are correct.
func TestMaintenanceButtonPausesAndResumesRealPartialBody(t *testing.T) {
	content := bytes.Repeat([]byte("resume-fixture!!"), 8192)
	half, threeQuarters := len(content)/2, len(content)*3/4
	ranges := make(chan string, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rangeHeader := r.Header.Get("Range")
		ranges <- rangeHeader
		start := 0
		if rangeHeader != "" {
			var err error
			start, err = strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(rangeHeader, "bytes="), "-"))
			if err != nil || r.Header.Get("If-Range") != `"fixture-v1"` || start <= 0 || start >= len(content) {
				http.Error(w, "invalid resume", http.StatusBadRequest)
				return
			}
		}
		w.Header().Set("ETag", `"fixture-v1"`)
		w.Header().Set("Content-Length", strconv.Itoa(len(content)-start))
		if start > 0 {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, len(content)-1, len(content)))
			w.WriteHeader(http.StatusPartialContent)
		}
		end := len(content)
		if start == 0 {
			end = half
		} else if start == half {
			end = threeQuarters
		}
		_, _ = w.Write(content[start:end])
		w.(http.Flusher).Flush()
		if end < len(content) {
			<-r.Context().Done()
		}
	}))
	defer server.Close()
	dir := t.TempDir()
	oldKernel := filepath.Join(dir, "old-xray.exe")
	oldContent := []byte("original kernel must remain intact")
	if err := os.WriteFile(oldKernel, oldContent, 0600); err != nil {
		t.Fatal(err)
	}
	c := client.NewReadOnly(dir)
	defer c.Close()
	g := &Game{dir: dir, controller: c, view: c.View()}
	g.view.State.Settings.KernelPath = oldKernel
	m := g.ensureMaintenance()
	defer g.closeMaintenance()
	m.newUpdater = func(int) *maintenance.Updater {
		return &maintenance.Updater{Client: server.Client(), APIBase: server.URL, DownloadIdleTimeout: time.Second}
	}
	hash := sha256.Sum256(content)
	m.updates["up-xray"] = maintenance.Update{Kind: "xray", Version: "26.12.9", New: true, SHA256: fmt.Sprintf("%x", hash), Asset: maintenance.Asset{URL: server.URL + "/core.zip", Size: int64(len(content))}}
	s := g.operation("up-xray")
	s.phase = "available"
	for _, percent := range []int{50, 75} {
		g.beginOperation("up-xray")
		waitMaintenance(t, g, func() bool { return s.hasPercent && s.percent >= percent })
		g.beginOperation("up-xray") // The same button is now Pause.
		if s.phase != "pausing" || !m.pauseRequested || !m.active {
			t.Fatal("pause did not keep ownership until request cleanup")
		}
		g.beginOperation("up-xray") // A repeated click must not start another job.
		waitMaintenance(t, g, func() bool { return !m.active })
		m.jobs.Wait()
		if s.phase != "paused" || !s.resume || s.percent != percent || s.busy() || m.jobCancel != nil {
			t.Fatalf("pause lost resumable state: %+v", s)
		}
	}
	g.beginOperation("up-xray")
	waitMaintenance(t, g, func() bool { return !m.active })
	m.jobs.Wait()
	if s.phase != "error" || s.resume || s.busy() {
		t.Fatal("invalid archive was accepted or presented as resumable", s.phase)
	}
	for _, expected := range []string{"", fmt.Sprintf("bytes=%d-", half), fmt.Sprintf("bytes=%d-", threeQuarters)} {
		if got := <-ranges; got != expected {
			t.Fatalf("resume request %q, expected %q", got, expected)
		}
	}
	if len(ranges) != 0 {
		t.Fatal("duplicate click started a duplicate request")
	}
	actual, err := os.ReadFile(oldKernel)
	if err != nil || !bytes.Equal(actual, oldContent) {
		t.Fatal("old kernel changed", err)
	}
	entries, err := os.ReadDir(filepath.Join(dir, "maintenance"))
	if err != nil || len(entries) != 0 {
		t.Fatal("finished invalid archive left temporary files", entries, err)
	}
	var logs string
	c.Poll()
	for _, line := range c.View().Logs {
		logs += line.Text + "\n"
	}
	for _, text := range []string{"已暂停", "继续下载", "不是有效 ZIP"} {
		if !strings.Contains(logs, text) {
			t.Fatalf("missing real transfer log %q in %s", text, logs)
		}
	}
}

func TestMaintenanceIgnoresOldProgressGateAndCompletion(t *testing.T) {
	g := &Game{}
	m := g.ensureMaintenance()
	defer g.closeMaintenance()
	m.sequence, m.active, m.activeID = 2, true, "up-xray"
	s := g.operation("up-xray")
	s.phase, s.hasPercent, s.percent = "downloading", true, 51
	for _, event := range []maintenanceEvent{
		{id: "up-xray", sequence: 1, phase: "progress", message: "99%"},
		{id: "up-xray", sequence: 1, phase: "done", message: "stale"},
		{id: "up-sing", sequence: 2, phase: "done"},
	} {
		g.applyMaintenanceEvent(event)
		if !m.active || s.phase != "downloading" || s.percent != 51 || s.message != "" {
			t.Fatal("old event overwrote the active request")
		}
	}
	gate := make(chan error, 1)
	g.applyMaintenanceEvent(maintenanceEvent{id: "up-xray", sequence: 1, gate: gate})
	if <-gate == nil || m.locked {
		t.Fatal("old request obtained installation permission")
	}
}

func TestMaintenancePauseCannotCancelInstallation(t *testing.T) {
	g := &Game{}
	m := g.ensureMaintenance()
	defer g.closeMaintenance()
	m.sequence, m.active, m.activeID = 1, true, "up-xray"
	ctx, cancel := context.WithCancel(m.ctx)
	m.jobCancel = cancel
	s := g.operation("up-xray")
	s.phase = "downloading"
	gate := make(chan error, 1)
	g.applyMaintenanceEvent(maintenanceEvent{id: "up-xray", sequence: 1, phase: "stage", gate: gate})
	if <-gate != nil || !s.installing || s.label("更新") != "安装中" {
		t.Fatal("installation stage not reflected before work begins")
	}
	g.pauseMaintenance("up-xray")
	if ctx.Err() != nil || m.pauseRequested || s.phase != "downloading" {
		t.Fatal("pause cancelled installation")
	}
}

func TestMaintenanceNetworkErrorPreservesContinueAndDetailedLog(t *testing.T) {
	dir := t.TempDir()
	c := client.NewReadOnly(dir)
	defer c.Close()
	g := &Game{controller: c}
	m := g.ensureMaintenance()
	defer g.closeMaintenance()
	m.sequence, m.active, m.activeID = 3, true, "up-xray"
	s := g.operation("up-xray")
	s.phase = "downloading"
	g.applyMaintenanceEvent(maintenanceEvent{id: "up-xray", sequence: 3, err: &maintenance.DownloadError{Err: maintenance.ErrDownloadStalled, Resumable: true, Downloaded: 512, Total: 1024}})
	if m.active || s.phase != "error" || !s.resume || s.percent != 50 || s.label("检查更新") != "继续下载" {
		t.Fatal("network interruption lost continue state")
	}
	c.Poll()
	logs := c.View().Logs
	if len(logs) == 0 || !strings.Contains(logs[len(logs)-1].Text, maintenance.ErrDownloadStalled.Error()) {
		t.Fatal("network cause absent from bounded application logs")
	}
	if strings.Contains(s.message, "长时间") || strings.Contains(s.message, "512") {
		t.Fatal("technical download details leaked into operation copy")
	}
}

func TestOperationTransferLabelsFitSourceButtonAtEveryDPI(t *testing.T) {
	fonts, err := loadFonts()
	if err != nil {
		t.Fatal(err)
	}
	defer fonts.close()
	for _, scale := range []float64{1, 1.25, 1.5, 2} {
		g := Game{fonts: fonts, scale: scale}
		for _, s := range []operationState{
			{phase: "downloading", hasPercent: true, percent: 1},
			{phase: "downloading", hasPercent: true, percent: 100},
			{phase: "downloading"},
			{phase: "downloading", installing: true},
			{phase: "pausing"},
			{phase: "paused", hasPercent: true, percent: 100, resume: true},
			{phase: "error", resume: true},
		} {
			width := 108.0
			if s.busy() {
				width -= 38 // Reserved for the existing 20px operation orb.
			}
			if actual := g.weightedWidth(s.label("检查更新"), 11, 560, false); actual > width {
				t.Fatalf("DPI %g: %q needs %.2fpx, only %.2fpx available", scale, s.label("检查更新"), actual, width)
			}
		}
	}
}
