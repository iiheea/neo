package client

import (
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"rain/internal/kernel"
	"rain/internal/model"
	"rain/internal/store"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const refreshNode = "vless://00000000-0000-4000-8000-000000000001@192.0.2.1:443?security=tls&sni=example.invalid#test"

func awaitRefresh(t *testing.T, c *Controller) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		c.Poll()
		if !c.busy && len(c.subscriptionQueue) == 0 {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("refresh did not complete")
}
func refreshClient(t *testing.T, address string) *Controller {
	t.Helper()
	c := New(t.TempDir(), false)
	t.Cleanup(c.Close)
	c.state.Subscriptions = []model.Subscription{{ID: "a", Name: "A", URL: address}}
	n := model.Node{Name: "old", Protocol: "socks", Server: "192.0.2.2", Port: 1080, SubscriptionID: "a"}
	if err := n.Normalize(); err != nil {
		t.Fatal(err)
	}
	c.state.Nodes = []model.Node{n}
	c.state.RepairSelection()
	c.Poll()
	return c
}

func TestRefreshPersistsRealMetadataAndFailureRetainsNodes(t *testing.T) {
	var mode atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch mode.Load() {
		case 1:
			w.WriteHeader(503)
			return
		case 2:
			w.Write([]byte("not a subscription"))
			return
		}
		w.Header().Set("subscription-userinfo", "upload=0; download=2048; total=8192; expire=1893456000")
		w.Write([]byte(refreshNode))
	}))
	defer srv.Close()
	c := refreshClient(t, srv.URL+"/sub?token=must-not-appear-in-records")
	c.Update("a")
	awaitRefresh(t, c)
	s := c.state.Subscriptions[0]
	if s.Quota.Upload == nil || *s.Quota.Upload != 0 || s.Quota.Download == nil || *s.Quota.Download != 2048 || s.UpdatedAt.IsZero() {
		t.Fatal("quota not committed")
	}
	old := c.state.Nodes[0]
	stamp := s.UpdatedAt
	for _, failure := range []int32{1, 2} {
		mode.Store(failure)
		c.Update("a")
		awaitRefresh(t, c)
		if len(c.state.Nodes) != 1 || c.state.Nodes[0] != old || c.state.Subscriptions[0].UpdatedAt != stamp {
			t.Fatal("failed refresh replaced known data")
		}
	}
	if len(c.state.SubscriptionRecords) != 3 || c.state.SubscriptionRecords[0].Result != "失败" || c.state.SubscriptionRecords[0].ParseError == "" || c.state.SubscriptionRecords[1].HTTP != 503 || c.state.SubscriptionRecords[2].Result != "成功" {
		t.Fatalf("history incorrect: %+v", c.state.SubscriptionRecords)
	}
	for _, r := range c.state.SubscriptionRecords {
		if strings.Contains(r.Host+r.Error+r.ParseError, "must-not-appear") {
			t.Fatal("record exposed URL token")
		}
	}
	loaded, err := store.Load(c.dir)
	if err != nil || len(loaded.SubscriptionRecords) != 3 || loaded.Subscriptions[0].Quota.Total == nil || *loaded.Subscriptions[0].Quota.Total != 8192 {
		t.Fatalf("restart lost metadata/history: %v", err)
	}
}

func TestUpdateAllAndAutoPlanRefreshActiveAndSkipDisabledSubscriptions(t *testing.T) {
	var calls atomic.Int32
	var proxied atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.IsAbs() {
			proxied.Add(1)
		}
		w.WriteHeader(503)
	}))
	defer srv.Close()
	c := refreshClient(t, srv.URL+"/a")
	c.state.Subscriptions = append(c.state.Subscriptions, model.Subscription{ID: "b", Name: "B", URL: srv.URL + "/b"}, model.Subscription{ID: "off", Name: "Off", URL: srv.URL + "/off", Disabled: true})
	c.UpdateAll()
	awaitRefresh(t, c)
	if calls.Load() != 2 || len(c.state.SubscriptionRecords) != 2 {
		t.Fatal("update-all scope or queue wrong")
	}
	c.state.Settings.AutoUpdate = true
	c.nextPlanCheck = time.Time{}
	c.Tick(time.Now())
	awaitRefresh(t, c)
	if calls.Load() != 2 {
		t.Fatal("failure retried immediately")
	}
	for i := range c.state.Subscriptions {
		c.state.Subscriptions[i].AttemptedAt = time.Now().Add(-13 * time.Hour)
	}
	clear(c.subscriptionAttempts)
	c.state.Settings.HTTPPort = srv.Listener.Addr().(*net.TCPAddr).Port
	c.status = kernel.Status{Phase: kernel.Running, NodeID: c.state.SelectedID}
	c.nextPlanCheck = time.Time{}
	c.Tick(time.Now())
	awaitRefresh(t, c)
	// This fixture simulates Running for the first queued request only; Poll
	// then reads its intentionally idle core. The actual-core test covers a
	// connected subscription refresh without this synthetic state transition.
	if calls.Load() != 4 || proxied.Load() != 1 || c.state.SubscriptionRecords[0].SubscriptionID != "b" || c.state.SubscriptionRecords[0].Trigger != "定时更新" {
		t.Fatalf("scope/proxy/trigger: calls=%d proxied=%d record=%+v", calls.Load(), proxied.Load(), c.state.SubscriptionRecords[0])
	}
	c.state.Settings.AutoUpdate = false
	c.nextPlanCheck = time.Time{}
	c.Tick(time.Now().Add(24 * time.Hour))
	if c.busy || calls.Load() != 4 {
		t.Fatal("disabled plan still requested")
	}
}

func TestCloseCancelsSubscriptionAndWaitsForOwnedWorker(t *testing.T) {
	started := make(chan struct{})
	stopped := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { close(started); <-r.Context().Done(); close(stopped) }))
	defer srv.Close()
	c := New(t.TempDir(), false)
	c.state.Subscriptions = []model.Subscription{{ID: "a", Name: "A", URL: srv.URL}}
	c.Update("a")
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("request not started")
	}
	done := make(chan struct{})
	go func() { c.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("close did not cancel subscription")
	}
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("HTTP request survived close")
	}
	if _, err := os.Stat(filepath.Join(c.dir, "state.json")); !os.IsNotExist(err) {
		t.Fatal("canceled refresh overwrote state")
	}
}

func TestHistoryBoundAndPreviewNetworkGuard(t *testing.T) {
	var records []model.SubscriptionRecord
	for i := range 2150 {
		records = appendRecord(records, model.SubscriptionRecord{ID: time.Unix(int64(i), 0).String()})
	}
	if len(records) != 2000 || records[0].ID != time.Unix(2149, 0).String() {
		t.Fatal("history bound/order failed")
	}
	c := New(t.TempDir(), true)
	defer c.Close()
	c.state.Settings.AutoUpdate = true
	c.state.Subscriptions = []model.Subscription{{ID: "a", URL: "https://example.invalid"}}
	c.UpdateAll()
	c.Tick(time.Now().Add(30 * time.Hour))
	c.ProbeNode("a")
	c.ConnectNode("a")
	if c.busy || c.probeCancel != nil || len(c.subscriptionQueue) > 0 {
		t.Fatal("preview started external operations")
	}
}

func TestActiveRefreshKeepsRecordIdentityAtCompletion(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-release:
			w.Write([]byte(refreshNode))
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(srv.Close)
	c := refreshClient(t, srv.URL)
	c.Update("a")
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("request not started")
	}
	active := c.View().ActiveSubscriptionRecord
	if active == nil || active.Result != "进行中" || !active.End.IsZero() {
		t.Fatal("missing active record")
	}
	id := active.ID
	c.Connect()
	if c.noticeText != "请等待这个订阅更新完成再连接" {
		t.Fatal("connection could race with subscription replacement")
	}
	close(release)
	awaitRefresh(t, c)
	if c.View().ActiveSubscriptionRecord != nil || len(c.state.SubscriptionRecords) != 1 || c.state.SubscriptionRecords[0].ID != id {
		t.Fatal("completion duplicated or replaced the active record identity")
	}
}
