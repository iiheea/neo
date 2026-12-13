//go:build windows

package network

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"rain/internal/kernel"
	"rain/internal/probe"
	"rain/internal/store"
)

// Explicit real-node diagnostic. The parent prepares the encrypted root and
// serializes network ownership; every round joins its TUN and proxy processes.
func TestLiveTUNStartupStages(t *testing.T) {
	if os.Getenv("RAIN_TUN_STAGE_LIVE") != "1" {
		t.Skip("explicit isolated startup diagnostic required")
	}
	formal, root := os.Getenv("RAIN_DATA_DIR"), os.Getenv("RAIN_CONTROLLER_WORK")
	rel, err := filepath.Rel(filepath.Join(formal, "checks"), root)
	if err != nil || formal == "" || root == "" || rel == "." || rel == ".." || filepath.IsAbs(rel) || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		t.Fatal("isolated checks root required")
	}
	original, err := os.ReadFile(filepath.Join(formal, "state.json"))
	if err != nil {
		t.Fatal("cannot read protected source account")
	}
	fingerprint := sha256.Sum256(original)
	state, err := store.Load(formal)
	if err != nil {
		t.Fatal("cannot load protected source account")
	}
	node, ok := state.Selected()
	if !ok {
		t.Fatal("selected node required")
	}
	report := map[string]any{"passed": false, "rounds": []map[string]any{}, "scope": "4 serial starts; exact selected node; unchanged readiness deadlines and certificates"}
	reconnect := os.Getenv("RAIN_TUN_STAGE_CACHE_RECONNECT") == "1"
	report["reuse_owned_reconnect_directory"] = reconnect
	var rounds []map[string]any
	var shared *TUN
	defer func() {
		current, e := os.ReadFile(filepath.Join(formal, "state.json"))
		same := e == nil && sha256.Sum256(current) == fingerprint
		if !same {
			t.Error("source account changed")
		}
		report["formal_account_unchanged"], report["rounds"], report["passed"] = same, rounds, !t.Failed()
		b, e := json.MarshalIndent(report, "", "  ")
		if e != nil {
			t.Error(e)
			return
		}
		if e = os.WriteFile(filepath.Join(root, "startup-stages.json"), b, 0600); e != nil {
			t.Error(e)
		}
	}()
	for round := range 4 {
		func() {
			work := filepath.Join(root, fmt.Sprintf("round-%d", round+1))
			if reconnect {
				work = filepath.Join(root, "reconnect-session")
			}
			if err := os.MkdirAll(work, 0700); err != nil {
				t.Fatal(err)
			}
			s := state.Settings.Copy()
			s.KernelPath = filepath.Join(root, "runtime", "xray.exe")
			s.HTTPPort, s.SOCKSPort = liveFreePorts(t)
			s.SystemProxy, s.TUN = false, false
			row := map[string]any{"round": round + 1, "passed": false}
			_, cacheErr := os.Stat(filepath.Join(work, chinaRulesCacheName))
			row["rule_cache_present_before_start"] = cacheErr == nil
			rounds = append(rounds, row)
			var mu sync.Mutex
			var logs []string
			log := func(line string) {
				mu.Lock()
				defer mu.Unlock()
				if len(logs) < 1024 {
					logs = append(logs, line)
				}
			}
			core := kernel.New(work, func() {})
			tun := NewTUN(work, log)
			if reconnect {
				if shared == nil {
					shared = tun
				}
				tun = shared
				tun.log = log
			}
			var stages []map[string]any
			tun.startupTrace = func(name string, d time.Duration) {
				stages = append(stages, map[string]any{"stage": name, "ms": float64(d) / float64(time.Millisecond)})
			}
			defer func() {
				started := time.Now()
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				e := tun.Stop(ctx)
				row["stop_ms"] = time.Since(started).Milliseconds()
				if e != nil {
					row["stop_error"] = e.Error()
					row["adapter_before_core_close"], _ = adapterExists(tunAdapterName(work))
				}
				core.Close()
				row["core_closed_at_ms"] = time.Since(started).Milliseconds()
				row["stages"] = stages
				exists, adapterErr := adapterExists(tunAdapterName(work))
				_, leaseErr := os.Stat(tunLeasePath(work))
				clean := e == nil && adapterErr == nil && !exists && os.IsNotExist(leaseErr)
				row["cleanup_passed"] = clean
				if !clean {
					t.Error("round cleanup failed")
					row["passed"] = false
					row["adapter_after_core_close"] = exists
					row["lease_after_core_close"] = leaseErr == nil
					for attempt := 0; attempt < 40 && exists && adapterErr == nil && ctx.Err() == nil; attempt++ {
						time.Sleep(100 * time.Millisecond)
						exists, adapterErr = adapterExists(tunAdapterName(work))
					}
					if !exists && adapterErr == nil {
						row["gone_at_ms"] = time.Since(started).Milliseconds()
					}
					if retry := tun.Stop(ctx); retry != nil {
						row["retry_error"] = retry.Error()
					}
				}
				mu.Lock()
				logName := "startup-debug.log"
				if reconnect {
					logName = fmt.Sprintf("startup-round-%d.log", round+1)
				}
				e = os.WriteFile(filepath.Join(work, logName), []byte(strings.Join(logs, "\n")), 0600)
				mu.Unlock()
				if e != nil {
					t.Error(e)
				}
			}()
			started := time.Now()
			err := core.StartWithOptions(node, s, kernel.OptionsFromSettings(s))
			if err == nil {
				err = liveAwaitCore(core, kernel.Running, 7*time.Second)
			}
			row["core_start_ms"] = time.Since(started).Milliseconds()
			if err != nil {
				row["error"] = err.Error()
				t.Error("core startup failed")
				return
			}
			started = time.Now()
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			err = probe.CheckConnectivity(ctx, s.HTTPPort)
			cancel()
			row["proxy_preflight_ms"] = time.Since(started).Milliseconds()
			if err != nil {
				row["error"] = err.Error()
				t.Error("proxy preflight failed")
				return
			}
			started = time.Now()
			ctx, cancel = context.WithTimeout(context.Background(), 30*time.Second)
			err = tun.Start(ctx, TUNOptions{Binary: filepath.Join(root, "runtime", "sing-box.exe"), KernelPath: s.KernelPath, SOCKSPort: s.SOCKSPort, DNS: s.DNS, NodeServer: node.Server, NodePort: node.Port, NodePortRange: node.PortRange, RoutingMode: s.RoutingMode, BypassChina: s.BypassChina})
			cancel()
			row["tun_start_ms"] = time.Since(started).Milliseconds()
			if err != nil {
				row["error"] = err.Error()
				t.Error("TUN startup failed; protected logs retained")
				return
			}
			started = time.Now()
			trace := map[string]any{}
			err = tracedDirect204("https://cp.cloudflare.com/generate_204", trace)
			row["https_trace"] = trace
			row["https_ms"] = time.Since(started).Milliseconds()
			row["passed"] = err == nil
			if err != nil {
				row["error"] = err.Error()
				t.Error("TUN HTTPS failed; original result retained")
			}
			if round == 0 && os.Getenv("RAIN_TUN_STAGE_HOLD") == "90" {
				hold := time.Now()
				select {
				case <-tun.Done():
					t.Error("TUN exited during observation")
					row["passed"] = false
				case <-time.After(90 * time.Second):
				}
				row["hold_ms"] = time.Since(hold).Milliseconds()
			}
		}()
	}
}
