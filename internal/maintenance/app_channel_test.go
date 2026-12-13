package maintenance

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestAppChannelMissingCompatiblePackage(t *testing.T) {
	for _, name := range []string{"", "Rain-Setup.exe", "Rain-0.3.0-windows-amd64.zip", "Rain-Go-0.3.0-windows-arm64.zip"} {
		t.Run(name, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if r.URL.Path != "/repos/lubenwei-lian/neo/releases/latest" {
					t.Errorf("unexpected asset request: %s", r.URL.Path)
					http.NotFound(w, r)
					return
				}
				release := Release{Tag: "v0.3.0"}
				if name != "" {
					release.Assets = []Asset{{Name: name, URL: "https://example.invalid/legacy", Size: 128, Digest: "sha256:" + strings.Repeat("a", 64)}}
				}
				_ = json.NewEncoder(w).Encode(release)
			}))
			defer server.Close()
			u := &Updater{Client: server.Client(), APIBase: server.URL}
			defer u.Close()
			update, err := u.Check(context.Background(), "app", "")
			if !errors.Is(err, ErrNoCompatibleRelease) || update.New || update.Asset.Name != "" || update.SHA256 != "" {
				t.Fatalf("missing Go package became an installable update: %+v, %v", update, err)
			}
			if requests.Load() != 1 {
				t.Fatalf("incompatible package caused %d requests", requests.Load())
			}
		})
	}
}
