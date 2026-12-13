package client

import (
	"net/http"
	"net/http/httptest"
	"rain/internal/model"
	"reflect"
	"slices"
	"sync/atomic"
	"testing"
)

func TestRefreshFullSubscriptionConfigExtractsNodesPreservesSettingsAndFailureData(t *testing.T) {
	var fail atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("subscription-userinfo", "upload=0; download=1024; total=8192")
		if fail.Load() {
			w.Write([]byte("proxies: []\nrules: [MATCH,Auto]\n"))
			return
		}
		w.Write([]byte("mixed-port: 9999\nallow-lan: true\ndns: {enable: true}\nrules: [MATCH,Auto]\nproxy-groups: [{name: Auto, type: select, proxies: [new]}]\nproxies:\n - {name: new, type: vless, server: example.com, port: 443, uuid: 00000000-0000-4000-8000-000000000001, tls: true, servername: example.com}\n"))
	}))
	defer srv.Close()
	c := refreshClient(t, srv.URL)
	settings := c.state.Settings
	c.state.Subscriptions = append(c.state.Subscriptions, model.Subscription{ID: "disabled", Disabled: true})
	saved := model.Node{ID: "saved-disabled", SubscriptionID: "disabled", Name: "saved", Protocol: "socks", Server: "192.0.2.2", Port: 1081}
	c.state.Nodes = append(c.state.Nodes, saved)
	c.Update("a")
	awaitRefresh(t, c)
	if c.state.SubscriptionRecords[0].Result != "成功" || c.state.SubscriptionRecords[0].HTTP != 200 || !reflect.DeepEqual(c.state.Settings, settings) || len(c.state.Nodes) != 2 || c.View().EnabledNodeCount != 1 {
		t.Fatal("full subscription update failed, changed local settings or lost other source")
	}
	previous := slices.Clone(c.state.Nodes)
	quota := c.state.Subscriptions[0].Quota
	stamp := c.state.Subscriptions[0].UpdatedAt
	fail.Store(true)
	c.Update("a")
	awaitRefresh(t, c)
	if !slices.Equal(previous, c.state.Nodes) || c.state.Subscriptions[0].Quota != quota || c.state.Subscriptions[0].UpdatedAt != stamp || c.state.SubscriptionRecords[0].Result != "失败" {
		t.Fatal("invalid subscription erased known nodes or usage")
	}
}

func TestAddFullSubscriptionExtractsNodesWithoutChangingLocalSettings(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("mixed-port: 9999\nallow-lan: true\ndns: {enable: true}\nrules: [MATCH,Auto]\nproxies:\n - {name: added, type: vless, server: example.com, port: 443, uuid: 00000000-0000-4000-8000-000000000001, tls: true, servername: example.com}\n"))
	}))
	defer srv.Close()
	c := New(t.TempDir(), false)
	defer c.Close()
	settings := c.state.Settings
	c.modal, c.source, c.name = "subscription", srv.URL, "added"
	c.submitImport()
	awaitRefresh(t, c)
	if c.modalError != "" || c.modal != "" || len(c.state.Subscriptions) != 1 || len(c.state.Nodes) != 1 || c.View().EnabledNodeCount != 1 || !reflect.DeepEqual(settings, c.state.Settings) {
		t.Fatal("adding full subscription failed or changed local settings")
	}
	if c.state.Nodes[0].SubscriptionID != c.state.Subscriptions[0].ID || c.state.SubscriptionRecords[0].Result != "成功" {
		t.Fatal("new subscription lost source identity or result record")
	}
}
