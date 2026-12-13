//go:build windows

package probe

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"rain/internal/kernel"
	"rain/internal/store"
	"sync"
	"testing"
	"time"
)

// Opt-in read-only account access; proxy listeners/configs are isolated under
// an encrypted temporary directory. Never changes system proxy, TUN or state.
func TestLiveRainServiceDiagnostics(t *testing.T) {
	data, work, xray := os.Getenv("RAIN_LIVE_RAIN_DATA"), os.Getenv("RAIN_LIVE_EFS_TEST_DIR"), os.Getenv("RAIN_XRAY_TEST")
	if data == "" || work == "" || xray == "" {
		t.Skip("requires explicit Rain data, EFS workspace and Xray")
	}
	liveRainDataPathIsSeparate(t, data, work)
	if requireEncryptedDirectory(work) != nil {
		t.Fatal("workspace must be encrypted")
	}
	state, err := store.Load(data)
	if err != nil {
		t.Fatal("could not read saved account")
	}
	node, ok := state.Selected()
	if !ok || !state.NodeEnabled(node) {
		t.Fatal("selected node is not enabled")
	}
	settings := state.Settings.Copy()
	settings.KernelPath = xray
	settings.SystemProxy = false
	settings.TUN = false
	type item struct {
		Name, Label, Path, Source string
		Code, Attempts            int
		MS                        int64
		Passed                    bool
	}
	type report struct {
		Mode                          string
		Completed, Passed, RouteKnown int
		ElapsedMS                     int64
		Items                         []item
	}
	reports := []report{}
	for _, fixed := range []bool{true, false} {
		mode := "rules"
		if fixed {
			mode = "fixed"
		}
		live := kernel.DiagnosticRouteContext{}
		var core *kernel.Manager
		var coreDir string
		if !fixed {
			ports, e := temporaryPorts()
			if e != nil {
				t.Fatal("could not allocate isolated ports")
			}
			settings.SOCKSPort, settings.HTTPPort = ports[0], ports[1]
			dir, e := os.MkdirTemp(work, "route-core-")
			if e != nil {
				t.Fatal("isolated core directory unavailable")
			}
			coreDir = dir
			core = kernel.New(dir, func() {})
			ownedCore, ownedDir := core, dir
			t.Cleanup(func() { ownedCore.Close(); os.RemoveAll(ownedDir) })
			core.EnableTelemetry(nil)
			if e = core.StartWithOptions(node, settings, kernel.OptionsFromSettings(settings)); e != nil {
				core.Close()
				t.Fatal("isolated routing core start failed")
			}
			deadline := time.Now().Add(8 * time.Second)
			for time.Now().Before(deadline) {
				s, _ := core.Snapshot()
				if s.Phase == kernel.Running {
					break
				}
				time.Sleep(20 * time.Millisecond)
			}
			var found bool
			live, found = core.DiagnosticRoute()
			if !found {
				core.Close()
				t.Fatal("isolated routing ingress not ready")
			}
		}
		r := report{Mode: mode, Items: make([]item, 20)}
		var mu sync.Mutex
		seen := make([]bool, 20)
		started := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), 85*time.Second)
		runErr := Diagnostics(ctx, node, settings, work, fixed, live, func(result DiagnosticResult) {
			if result.Started {
				return
			}
			mu.Lock()
			defer mu.Unlock()
			if result.Index < 0 || result.Index >= 20 || seen[result.Index] {
				t.Error("duplicate or invalid real result")
				return
			}
			seen[result.Index] = true
			r.Completed++
			if result.Passed {
				r.Passed++
			}
			if result.Route.Path != "未确认" && result.Route.Path != "" {
				r.RouteKnown++
			}
			r.Items[result.Index] = item{Name: result.Target.Name, Label: result.Label, Code: result.Code, Attempts: len(result.Attempts), MS: result.Elapsed.Milliseconds(), Passed: result.Passed, Path: result.Route.Path, Source: result.Route.Source}
		})
		cancel()
		r.ElapsedMS = time.Since(started).Milliseconds()
		if core != nil {
			core.Close()
			os.RemoveAll(coreDir)
		}
		reports = append(reports, r)
		if runErr != nil || r.Completed != 20 || r.Passed == 0 || r.RouteKnown == 0 {
			t.Errorf("%s: incomplete service detection; completed=%d passed=%d route-known=%d", mode, r.Completed, r.Passed, r.RouteKnown)
		}
		t.Logf("%s: completed=%d passed=%d nonpassed=%d route-known=%d elapsed=%d ms", mode, r.Completed, r.Passed, 20-r.Passed, r.RouteKnown, r.ElapsedMS)
	}
	b, err := json.MarshalIndent(reports, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(work, "service-report.json"), b, 0600); err != nil {
		t.Fatal("report write failed")
	}
	if assertProbeCleanup(work) != nil {
		t.Fatal("isolated diagnostic worker/process/config remains")
	}
}
