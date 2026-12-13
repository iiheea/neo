package maintenance

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"rain/internal/kernel"
	"rain/internal/model"
)

func sumBytes(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

func TestMaintenanceCheckDownloadAndIntegrity(t *testing.T) {
	content := []byte("isolated archive fixture")
	var release Release
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/XTLS/Xray-core/releases/latest":
			_ = json.NewEncoder(w).Encode(release)
		case "/asset.zip":
			_, _ = w.Write(content)
		case "/sha":
			_, _ = w.Write([]byte(sumBytes(content) + " *Xray-windows-64.zip\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer s.Close()
	u := &Updater{Client: s.Client(), APIBase: s.URL}
	defer u.Close()
	release = Release{Tag: "v26.12.9", Assets: []Asset{{Name: "Xray-windows-64.zip", URL: s.URL + "/asset.zip", Size: int64(len(content)), Digest: "sha256:" + sumBytes(content)}}}
	checked, err := u.Check(context.Background(), "xray", filepath.Join(t.TempDir(), "absent.exe"))
	if err != nil || !checked.New || checked.Version != "26.12.9" {
		t.Fatalf("check: %+v %v", checked, err)
	}
	dir := t.TempDir()
	last := ""
	file, err := u.Download(context.Background(), checked, dir, func(p string) { last = p })
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(file)
	if !bytes.Equal(b, content) || last != "100%" {
		t.Fatal("download bytes/progress differ")
	}
	_ = os.Remove(file)
	checked.SHA256 = strings.Repeat("0", 64)
	if _, err = u.Download(context.Background(), checked, dir, nil); err == nil {
		t.Fatal("bad hash accepted")
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		t.Fatal("failed download left temporary data")
	}
	release.Assets[0].Digest = ""
	if _, err = u.Check(context.Background(), "xray", ""); err == nil {
		t.Fatal("unverifiable asset accepted")
	}
	release.Assets = append(release.Assets, Asset{Name: "Xray-windows-64.zip.sha256", URL: s.URL + "/sha"})
	if _, err = u.Check(context.Background(), "xray", ""); err != nil {
		t.Fatal("official sidecar rejected", err)
	}
	release.Assets = append(release.Assets, release.Assets[0])
	if _, err = u.Check(context.Background(), "xray", ""); err == nil {
		t.Fatal("ambiguous release accepted")
	}
}

func TestMaintenanceRejectsOldInstallerAndUntrustedAddresses(t *testing.T) {
	for _, name := range []string{"Rain-Setup.exe", "Rain-0.3.0-windows-amd64.zip", "Neo.msi", "RainGo-0.2.0-windows-arm64.zip"} {
		if assetMatches("app", "v0.3.0", name) {
			t.Fatal("legacy/other-platform update accepted", name)
		}
	}
	if !assetMatches("app", "v0.3.0", "Rain-Go-0.3.0-windows-amd64.zip") {
		t.Fatal("Go asset rejected")
	}
	for _, addr := range []string{"http://github.com/asset", "https://github.com.evil.test/asset", "https://github.com:8443/asset", "https://user@github.com/asset", "file:///asset"} {
		v, _ := url.Parse(addr)
		if officialURL(v) {
			t.Fatal("untrusted URL", addr)
		}
	}
	u := New(0)
	defer u.Close()
	if _, err := u.request(context.Background(), "http://localhost/untrusted"); err == nil {
		t.Fatal("untrusted request started")
	}
}

func TestMaintenanceBoundedResponsesAndCancellation(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/large" {
			_, _ = w.Write(bytes.Repeat([]byte("x"), 100))
			return
		}
		<-r.Context().Done()
	}))
	defer s.Close()
	u := &Updater{Client: s.Client(), APIBase: s.URL}
	defer u.Close()
	if _, err := u.get(context.Background(), s.URL+"/large", 20); err == nil {
		t.Fatal("oversized response accepted")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := u.request(ctx, s.URL+"/wait"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("cancellation: %v", err)
	}
	if time.Since(start) > time.Second {
		t.Fatal("request cancellation stalled")
	}
}

func TestMaintenanceChecksumIdentity(t *testing.T) {
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	if parseChecksum(a+" *other.zip", "target.zip", false) != "" {
		t.Fatal("another asset checksum used")
	}
	if parseChecksum(a, "target.zip", false) != "" {
		t.Fatal("unbound digest used")
	}
	if parseChecksum(a, "target.zip", true) != a {
		t.Fatal("sidecar digest rejected")
	}
	if parseChecksum(a+" *target.zip\n"+b+" *target.zip", "target.zip", false) != "" {
		t.Fatal("conflicting checksum accepted")
	}
	if parseChecksum("SHA2-256(target.zip)= "+a, "target.zip", true) != a {
		t.Fatal("Xray digest rejected")
	}
}

func zipFixture(t *testing.T, entries []string, symlink bool) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "fixture.zip")
	f, err := os.Create(file)
	if err != nil {
		t.Fatal(err)
	}
	w := zip.NewWriter(f)
	for _, name := range entries {
		h := &zip.FileHeader{Name: name, Method: zip.Deflate}
		if symlink {
			h.SetMode(os.ModeSymlink | 0600)
		}
		e, err := w.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = e.Write([]byte("fixture"))
	}
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	return file
}

func TestMaintenanceRejectsUnsafeArchivesAndCleansStaging(t *testing.T) {
	for _, c := range []struct {
		name    string
		entries []string
		link    bool
	}{
		{"traversal", []string{"../xray.exe"}, false},
		{"absolute", []string{"/xray.exe"}, false},
		{"ADS", []string{"xray.exe:payload"}, false},
		{"device", []string{"CON.txt"}, false},
		{"duplicate", []string{"xray.exe", "XRAY.EXE"}, false},
		{"duplicate destination", []string{"a/xray.exe", "b/xray.exe"}, false},
		{"symlink", []string{"xray.exe"}, true},
		{"bad PE", []string{"xray.exe"}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			_, err := Extract(context.Background(), Update{Kind: "xray", Version: "1.0.0"}, zipFixture(t, c.entries, c.link), root)
			if err == nil {
				t.Fatal("unsafe archive accepted")
			}
			e, _ := os.ReadDir(root)
			if len(e) != 0 {
				t.Fatal("failed extraction leaked staging")
			}
		})
	}
}

func installFixture(t *testing.T) (Stage, string, string) {
	t.Helper()
	stage := Stage{Dir: t.TempDir(), Kind: "xray", Version: "1.0.0"}
	for _, name := range []string{"xray.exe", "geoip.dat"} {
		file := filepath.Join(stage.Dir, name)
		if err := os.WriteFile(file, []byte("new-"+name), 0600); err != nil {
			t.Fatal(err)
		}
		stage.Files = append(stage.Files, File{Source: file, Relative: name})
	}
	target, backups := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(target, "xray.exe"), []byte("old-core"), 0600); err != nil {
		t.Fatal(err)
	}
	return stage, target, backups
}

func TestMaintenanceInstallRollbackCancellationAndRetention(t *testing.T) {
	for _, cancelled := range []bool{false, true} {
		t.Run(map[bool]string{false: "verify failure", true: "cancel"}[cancelled], func(t *testing.T) {
			stage, target, backups := installFixture(t)
			// A future timestamp must never cause pruning of the active rollback.
			for i := 0; i < 6; i++ {
				name := "xray-20991209-12000" + string(rune('0'+i)) + ".000000000"
				if err := os.Mkdir(filepath.Join(backups, name), 0700); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			err := Install(ctx, stage, target, backups, func() error {
				if cancelled {
					cancel()
					return nil
				}
				return errors.New("simulated postinstall failure")
			})
			if err == nil {
				t.Fatal("failed install reported success")
			}
			b, _ := os.ReadFile(filepath.Join(target, "xray.exe"))
			if string(b) != "old-core" {
				t.Fatalf("rollback lost original: %s (%v)", b, err)
			}
			if _, e := os.Stat(filepath.Join(target, "geoip.dat")); !errors.Is(e, os.ErrNotExist) {
				t.Fatal("new file survived rollback")
			}
			e, _ := os.ReadDir(backups)
			if len(e) > 5 {
				t.Fatal("too many backups")
			}
		})
	}
	stage, target, backups := installFixture(t)
	for i := 0; i < 7; i++ {
		if err := Install(context.Background(), stage, target, backups, nil); err != nil {
			t.Fatal(err)
		}
	}
	e, _ := os.ReadDir(backups)
	if len(e) != 5 {
		t.Fatalf("retention: %d", len(e))
	}
	b, _ := os.ReadFile(filepath.Join(target, "xray.exe"))
	if string(b) != "new-xray.exe" {
		t.Fatal("commit missing")
	}
	lock, err := lockInstall(target)
	if err != nil {
		t.Fatal(err)
	}
	if err = Install(context.Background(), stage, target, backups, nil); err == nil {
		t.Fatal("concurrent install lock ignored")
	}
	_ = lock.Close()
}

func TestMaintenanceExportAndDiagnosticSeparation(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "config.json")
	diag := filepath.Join(dir, "diagnostic.json")
	state := model.State{Nodes: []model.Node{{Name: "secret-node", Server: "secret-server", Password: "secret-password"}}}
	if err := ExportConfig(context.Background(), config, state); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(config)
	if !bytes.Contains(b, []byte("secret-password")) {
		t.Fatal("explicit configuration export lost password")
	}
	if err := ExportDiagnostic(context.Background(), diag, Diagnostic{Nodes: 1, Protocols: map[string]int{"trojan": 1}, PrivateWorkingSet: 123}); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(diag)
	for _, secret := range []string{"secret-node", "secret-server", "secret-password", "privateCommitBytes", "workingSetBytes"} {
		if bytes.Contains(b, []byte(secret)) {
			t.Fatal("diagnostic leaked secret or fabricated unavailable metric", secret)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := ExportConfig(ctx, config, model.State{}); !errors.Is(err, context.Canceled) {
		t.Fatal("cancelled export committed")
	}
	b, _ = os.ReadFile(config)
	if !bytes.Contains(b, []byte("secret-password")) {
		t.Fatal("cancelled export replaced file")
	}
	if err := ExportConfig(context.Background(), "relative.json", state); err == nil {
		t.Fatal("implicit path accepted")
	}
}

func TestMaintenanceUpdateResultCleansOnlyItsOwnStage(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "maintenance")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	stage, err := os.MkdirTemp(root, ".extract-")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(stage, "temporary"), []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	write := func(path string) {
		b, _ := json.Marshal(AppUpdateResult{Success: true, StageDir: path})
		if e := os.WriteFile(filepath.Join(dir, "update-result.json"), b, 0600); e != nil {
			t.Fatal(e)
		}
	}
	other := t.TempDir()
	write(other)
	if _, _, err = ConsumeAppUpdateResult(context.Background(), dir); err == nil {
		t.Fatal("arbitrary cleanup allowed")
	}
	if _, err = os.Stat(other); err != nil {
		t.Fatal("foreign directory touched")
	}
	write(stage)
	if result, found, e := ConsumeAppUpdateResult(context.Background(), dir); e != nil || !found || !result.Success {
		t.Fatalf("consume: %+v %v %v", result, found, e)
	}
	if _, err = os.Stat(stage); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("stage leaked")
	}
	if _, found, e := ConsumeAppUpdateResult(context.Background(), dir); e != nil || found {
		t.Fatal("result replayed")
	}
}

func TestActualXrayMaintenanceExtractAndPreflight(t *testing.T) {
	exe := os.Getenv("RAIN_XRAY_TEST")
	if exe == "" {
		t.Skip("set RAIN_XRAY_TEST for the actual Xray binary")
	}
	version, err := BinaryVersion(context.Background(), "xray", exe)
	if err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	archive := filepath.Join(dir, "actual.zip")
	f, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	entry, _ := z.Create("xray.exe")
	_, _ = entry.Write(content)
	_ = z.Close()
	_ = f.Close()
	stage, err := Extract(context.Background(), Update{Kind: "xray", Version: version}, archive, dir)
	if err != nil {
		t.Fatal(err)
	}
	settings := model.Default().Settings
	settings.SOCKSPort = 45001
	settings.HTTPPort = 45002
	cfg, err := kernel.Config(model.Node{Name: "fixture", ID: "fixture", Protocol: "socks", Server: "127.0.0.1", Port: 45003, Network: "tcp", Security: "none"}, settings)
	if err != nil {
		t.Fatal(err)
	}
	if err = CheckConfig(context.Background(), "xray", filepath.Join(stage.Dir, "xray.exe"), cfg); err != nil {
		t.Fatal(err)
	}
	if err = CheckConfig(context.Background(), "xray", filepath.Join(stage.Dir, "xray.exe"), []byte("invalid")); err == nil {
		t.Fatal("invalid config accepted")
	}
	files, _ := os.ReadDir(stage.Dir)
	for _, file := range files {
		if strings.HasPrefix(file.Name(), ".preflight-") {
			t.Fatal("preflight credential file leaked")
		}
	}
	if _, err = BinaryVersion(context.Background(), "sing", exe); err == nil {
		t.Fatal("wrong core identity accepted")
	}
}

func TestLiveOfficialReleaseMetadata(t *testing.T) {
	if os.Getenv("RAIN_LIVE_RELEASE_TEST") != "1" {
		t.Skip("requires explicit read-only release check")
	}
	u := New(0)
	defer u.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for _, kind := range []string{"xray", "sing", "mihomo"} {
		update, err := u.Check(ctx, kind, "")
		if err != nil {
			t.Fatal(kind, err)
		}
		if update.SHA256 == "" || update.Asset.Size <= 0 {
			t.Fatal("unverifiable actual release", kind)
		}
		t.Logf("%s: %s %s %d bytes; official SHA256 available", kind, update.Version, update.Asset.Name, update.Asset.Size)
	}
}

func TestActualRainAppBundleValidationAndIsolatedInstall(t *testing.T) {
	exe := os.Getenv("RAIN_APP_TEST")
	if exe == "" {
		t.Skip("requires built Rain Go executable")
	}
	stage := Stage{Kind: "app", Version: Version, Dir: t.TempDir()}
	b, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	rainFile := filepath.Join(stage.Dir, "Rain.exe")
	if err = os.WriteFile(rainFile, b, 0700); err != nil {
		t.Fatal(err)
	}
	sum := sumBytes(b)
	manifest := map[string]string{"name": "Rain", "version": Version, "toolchain": "go version go1.26.11 windows/amd64", "executable_sha256": sum}
	data, _ := json.Marshal(manifest)
	buildFile := filepath.Join(stage.Dir, "BUILD.json")
	if err = os.WriteFile(buildFile, data, 0600); err != nil {
		t.Fatal(err)
	}
	stage.Files = []File{{Source: rainFile, Relative: "Rain.exe"}, {Source: buildFile, Relative: "BUILD.json"}}
	if err = validateAppStage(stage); err != nil {
		t.Fatal("actual Go bundle rejected", err)
	}
	target, backupRoot := t.TempDir(), t.TempDir()
	old := []byte("isolated previous install fixture")
	if err = os.WriteFile(filepath.Join(target, "Rain.exe"), old, 0600); err != nil {
		t.Fatal(err)
	}
	buildHash, _ := fileSHA256(buildFile)
	p := appUpdatePlan{Schema: 1, Parent: ^uint32(0), Target: target, BackupRoot: backupRoot, OldSHA256: sumBytes(old), Stage: stage, SHA256: map[string]string{"Rain.exe": sum, "BUILD.json": buildHash}}
	manifest["executable_sha256"] = strings.Repeat("0", 64)
	bad, _ := json.Marshal(manifest)
	if err = os.WriteFile(buildFile, bad, 0600); err != nil {
		t.Fatal(err)
	}
	if err = applyAppPlan(p); err == nil {
		t.Fatal("changed staged manifest accepted")
	}
	remaining, _ := os.ReadFile(filepath.Join(target, "Rain.exe"))
	if !bytes.Equal(remaining, old) {
		t.Fatal("failed validation touched old app")
	}
	if err = os.WriteFile(buildFile, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err = applyAppPlan(p); err != nil {
		t.Fatal("isolated application install", err)
	}
	installed, err := fileSHA256(filepath.Join(target, "Rain.exe"))
	if err != nil || installed != sum {
		t.Fatal("app install mismatch")
	}
	// No application is started by applyAppPlan; launch is the helper's separate
	// final step, which is deliberately excluded from this isolated test.
}
