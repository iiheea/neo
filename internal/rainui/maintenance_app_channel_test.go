package rainui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"rain/internal/client"
	"rain/internal/maintenance"
)

func TestUnavailableAppPackageClearsStaleDownload(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(maintenance.Release{Tag: "v0.3.0", Assets: []maintenance.Asset{{Name: "Rain-Setup.exe", Size: 128}}})
	}))
	defer server.Close()
	dir := t.TempDir()
	c := client.NewReadOnly(dir)
	defer c.Close()
	g := &Game{dir: dir, controller: c, view: c.View()}
	m := g.ensureMaintenance()
	defer g.closeMaintenance()
	m.newUpdater = func(int) *maintenance.Updater {
		return &maintenance.Updater{Client: server.Client(), APIBase: server.URL}
	}
	m.updates["app-update"] = maintenance.Update{Kind: "app", New: true, Version: "0.3.0"}
	g.beginOperation("app-update")
	waitMaintenance(t, g, func() bool { return !m.active })
	m.jobs.Wait()
	s := g.operation("app-update")
	if s.phase != "latest" || s.message != maintenance.ErrNoCompatibleRelease.Error() || s.busy() || s.resume || m.locked || m.jobCancel != nil {
		t.Fatalf("missing Go package was presented as an error or left an active job: %+v", s)
	}
	if _, remains := m.updates["app-update"]; remains {
		t.Fatal("stale downloadable package survived a missing-compatible-package result")
	}
}
