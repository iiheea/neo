//go:build windows

package maintenance

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// This intentionally requires explicit opt-in because it builds two real Go
// children. The overlay substitutes only the entrypoint; updater implementation
// and executable identity checks are the production code, without a UI/network.
func TestActualSelfUpdateWaitReplaceRelaunchAndCleanup(t *testing.T) {
	if os.Getenv("RAIN_SELFUPDATE_CHAIN_TEST") != "1" {
		t.Skip("requires explicit real child-process update-chain test")
	}
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	target, data := filepath.Join(base, "install"), filepath.Join(base, "account")
	for _, path := range []string{target, filepath.Join(data, "maintenance")} {
		if err = os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	stageDir, err := os.MkdirTemp(filepath.Join(data, "maintenance"), ".extract-")
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(base, "fixture-main.go")
	if err = os.WriteFile(source, []byte(updateChainFixture), 0600); err != nil {
		t.Fatal(err)
	}
	overlay := filepath.Join(base, "overlay.json")
	b, _ := json.Marshal(map[string]any{"Replace": map[string]string{filepath.Join(root, "cmd", "rain", "main.go"): source}})
	if err = os.WriteFile(overlay, b, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	for generation, dir := range map[string]string{"old": target, "new": stageDir} {
		cmd := exec.CommandContext(ctx, "go", "build", "-overlay", overlay, "-ldflags", "-s -w -X main.fixtureGeneration="+generation, "-o", filepath.Join(dir, "Rain.exe"), "./cmd/rain")
		cmd.Dir = root
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		if out, e := cmd.CombinedOutput(); e != nil {
			t.Fatalf("fixture build failed: %v %s", e, out)
		}
	}
	newSHA, err := fileSHA256(filepath.Join(stageDir, "Rain.exe"))
	if err != nil {
		t.Fatal(err)
	}
	oldSHA, err := fileSHA256(filepath.Join(target, "Rain.exe"))
	if err != nil || oldSHA == newSHA {
		t.Fatal("distinct old/new fixture binaries unavailable")
	}
	manifest, _ := json.Marshal(map[string]string{"name": "Rain", "version": Version, "toolchain": "go version go1.26.11 windows/amd64", "executable_sha256": newSHA})
	if err = os.WriteFile(filepath.Join(stageDir, "BUILD.json"), manifest, 0600); err != nil {
		t.Fatal(err)
	}
	stage := Stage{Kind: "app", Version: Version, Dir: stageDir, Files: []File{{Source: filepath.Join(stageDir, "Rain.exe"), Relative: "Rain.exe"}, {Source: filepath.Join(stageDir, "BUILD.json"), Relative: "BUILD.json"}}}
	stageJSON, _ := json.Marshal(stage)
	stageFile := filepath.Join(base, "stage.json")
	if err = os.WriteFile(stageFile, stageJSON, 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, filepath.Join(target, "Rain.exe"))
	cmd.Dir = target
	cmd.Env = append(os.Environ(), "RAIN_UPDATE_CHAIN_ACCOUNT="+data, "RAIN_UPDATE_CHAIN_STAGE="+stageFile)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	awaitFixtureFile(t, ctx, filepath.Join(data, "old-waiting"))
	if current, e := fileSHA256(filepath.Join(target, "Rain.exe")); e != nil || current != oldSHA {
		t.Fatal("updater did not wait for exact old process to exit")
	}
	if err = cmd.Wait(); err != nil {
		t.Fatal("old fixture failed", err)
	}
	marker := filepath.Join(data, "relaunched-clean")
	awaitFixtureFile(t, ctx, marker)
	if b, err = os.ReadFile(marker); err != nil || string(b) != "new" {
		t.Fatal("new executable did not relaunch and consume successful update result")
	}
	if current, e := fileSHA256(filepath.Join(target, "Rain.exe")); e != nil || current != newSHA {
		t.Fatal("installed executable hash mismatch")
	}
	if _, e := os.Stat(stageDir); !os.IsNotExist(e) {
		t.Fatal("running helper extraction folder was not cleaned on relaunch")
	}
	if _, e := os.Stat(filepath.Join(data, "update-result.json")); !os.IsNotExist(e) {
		t.Fatal("update result was not consumed")
	}
	backups, e := filepath.Glob(filepath.Join(data, "backups", "*", "Rain.exe"))
	if e != nil || len(backups) != 1 {
		t.Fatal("old executable backup not retained")
	}
	if sum, e := fileSHA256(backups[0]); e != nil || sum != oldSHA {
		t.Fatal("old executable backup hash mismatch")
	}
	t.Log("actual old process -> verified helper wait -> transactional replace -> new process relaunch -> success-result consumption -> extraction cleanup passed; no UI/network/formal account involved")
}

func awaitFixtureFile(t *testing.T, ctx context.Context, path string) {
	t.Helper()
	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()
	for {
		if _, err := os.Stat(path); err == nil {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal("fixture context expired")
		case <-deadline.C:
			t.Fatal("fixture marker was not produced: " + filepath.Base(path))
		case <-time.After(10 * time.Millisecond):
		}
	}
}

var updateChainFixture = strings.TrimSpace(`
package main
import (
 "context"
 "encoding/json"
 "os"
 "path/filepath"
 "time"
 "rain/internal/maintenance"
)
var fixtureGeneration string
func main() {
 if maintenance.HandleUpdaterArgs(os.Args[1:]) { return }
 data := os.Getenv("RAIN_UPDATE_CHAIN_ACCOUNT")
 if data == "" { os.Exit(10) }
 if fixtureGeneration == "old" {
  var stage maintenance.Stage
  b, e := os.ReadFile(os.Getenv("RAIN_UPDATE_CHAIN_STAGE")); if e != nil || json.Unmarshal(b, &stage) != nil { os.Exit(11) }
  self, _ := os.Executable()
  if maintenance.StartAppUpdate(stage, filepath.Dir(self), filepath.Join(data,"backups"), data) != nil { os.Exit(12) }
  if os.WriteFile(filepath.Join(data,"old-waiting"), []byte("old"),0600) != nil { os.Exit(13) }
  time.Sleep(750*time.Millisecond)
  return
 }
 result, found, err := maintenance.ConsumeAppUpdateResult(context.Background(),data)
 if err != nil || !found || !result.Success { os.Exit(14) }
 if os.WriteFile(filepath.Join(data,"relaunched-clean"), []byte(fixtureGeneration),0600) != nil { os.Exit(15) }
}
`)
