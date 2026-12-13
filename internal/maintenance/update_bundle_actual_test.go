package maintenance

import (
	"archive/zip"
	"bytes"
	"context"
	"debug/buildinfo"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestActualRainBundleDownloadExtractAndInstall(t *testing.T) {
	exe := os.Getenv("RAIN_APP_TEST")
	if exe == "" {
		t.Skip("requires the built Rain candidate")
	}
	app, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	info, err := buildinfo.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := json.Marshal(map[string]string{"name": "Rain", "version": Version, "toolchain": "go version " + info.GoVersion + " windows/amd64", "executable_sha256": sumBytes(app)})
	if err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	zw := zip.NewWriter(&archive)
	for name, content := range map[string][]byte{"Rain.exe": app, "BUILD.json": manifest, "licenses/NOTICE.txt": []byte("isolated transfer verification")} {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if err = zw.Close(); err != nil {
		t.Fatal(err)
	}
	payload := archive.Bytes()
	var release Release
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/bundle.zip" {
			_, _ = w.Write(payload)
			return
		}
		if r.URL.Path == "/repos/lubenwei-lian/neo/releases/latest" {
			_ = json.NewEncoder(w).Encode(release)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()
	release = Release{Tag: "rain-go-" + Version, Assets: []Asset{{Name: "Rain-Go-" + Version + "-windows-amd64.zip", URL: server.URL + "/bundle.zip", Size: int64(len(payload)), Digest: "sha256:" + sumBytes(payload)}}}
	u := &Updater{Client: server.Client(), APIBase: server.URL}
	defer u.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	update, err := u.Check(ctx, "app", "")
	if err != nil {
		t.Fatal(err)
	}
	// Transfer the current real build, without claiming it is a newer release.
	if update.New {
		t.Fatal("the same version was presented as newer")
	}
	cache := t.TempDir()
	file, err := u.Download(ctx, update, cache, nil)
	if err != nil {
		t.Fatal(err)
	}
	stage, err := Extract(ctx, update, file, cache)
	if err != nil {
		t.Fatal("actual candidate archive rejected", err)
	}
	target := t.TempDir()
	if err = Install(ctx, stage, target, t.TempDir(), func() error { return validateAppStage(Stage{Dir: target, Kind: "app", Version: Version}) }); err != nil {
		t.Fatal(err)
	}
	if got, err := fileSHA256(filepath.Join(target, "Rain.exe")); err != nil || got != sumBytes(app) {
		t.Fatal("downloaded candidate changed during extraction/install", err)
	}
	t.Log("actual candidate: HTTP metadata -> ZIP download -> SHA256 -> extraction -> Go identity/manifest -> isolated install; same-version fixture, no formal install or launch")
}

func TestLiveOfficialCoreDownloadExtractAndIsolatedInstall(t *testing.T) {
	if os.Getenv("RAIN_LIVE_KERNEL_INSTALL_TEST") != "1" {
		t.Skip("requires explicitly authorized official kernel download checks")
	}
	for _, kind := range []string{"xray", "sing", "mihomo"} {
		t.Run(kind, func(t *testing.T) {
			u := New(0)
			defer u.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			update, err := u.Check(ctx, kind, "")
			if err != nil {
				t.Fatal(err)
			}
			cache := t.TempDir()
			file, err := u.Download(ctx, update, cache, nil)
			if err != nil {
				t.Fatal("official archive download", err)
			}
			stage, err := Extract(ctx, update, file, cache)
			if err != nil {
				t.Fatal("official archive preflight", err)
			}
			target := t.TempDir()
			var installedVersion string
			if err = Install(ctx, stage, target, t.TempDir(), func() error {
				var e error
				installedVersion, e = BinaryVersion(ctx, kind, filepath.Join(target, coreName(kind)))
				return e
			}); err != nil {
				t.Fatal("isolated core install", err)
			}
			if compareVersion(installedVersion, update.Version) != 0 {
				t.Fatal("installed core version does not match release")
			}
			t.Logf("official %s: downloaded %d bytes, checksum/PE/version preflight and isolated install passed", kind, update.Asset.Size)
		})
	}
}
