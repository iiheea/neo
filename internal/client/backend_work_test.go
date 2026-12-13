package client

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"rain/internal/model"
	"reflect"
	"slices"
	"testing"
	"time"
)

func backendNodes(count, matches int) []model.Node {
	nodes := make([]model.Node, count)
	for i := range nodes {
		source := "other"
		if i < matches {
			source = "a"
		}
		nodes[i] = model.Node{ID: fmt.Sprint(i), Name: fmt.Sprintf("test-%d", i), SubscriptionID: source, Protocol: "socks", Server: "192.0.2.1", Port: 1080}
	}
	return nodes
}

func TestBackendFilterViewsRemainImmutable(t *testing.T) {
	c := subscriptionFixture(t)
	c.state.Subscriptions = append(c.state.Subscriptions, model.Subscription{ID: "other"})
	c.state.Nodes = backendNodes(5000, 1)
	c.Filter("a")
	old := c.View().Nodes
	want := slices.Clone(old)
	for _, source := range []string{"", "other", "missing", "manual", "a"} {
		c.Filter(source)
		got := c.View().Nodes
		var expected []model.Node
		for _, n := range c.state.Nodes {
			if source == "" || n.SubscriptionID == source || source == "manual" && n.SubscriptionID == "" {
				expected = append(expected, n)
			}
		}
		if !slices.Equal(got, expected) {
			t.Fatalf("filter %q changed content/order", source)
		}
	}
	if !slices.Equal(old, want) {
		t.Fatal("previous view was mutated")
	}
	before := c.View().Nodes
	if len(before) != 1 {
		t.Fatal("missing cached node")
	}
	next := c.state
	next.Nodes = backendNodes(7, 2)
	if !c.commit(next) {
		t.Fatal("commit failed")
	}
	if len(c.View().Nodes) != 2 || !slices.Equal(before, want) {
		t.Fatal("stale cache or changed old view")
	}
}

func TestBackendFilterReleasesUnusedReferences(t *testing.T) {
	c := subscriptionFixture(t)
	c.Filter("a")
	c.View()
	c.Filter("")
	if c.visibleNodes != nil {
		t.Fatal("unused source array retained after returning to all nodes")
	}
	c.Filter("a")
	old := slices.Clone(c.View().Nodes)
	next := c.state
	next.Nodes = slices.Clone(next.Nodes[1:])
	if !c.commit(next) {
		t.Fatal("commit failed")
	}
	if c.visibleNodes != nil {
		t.Fatal("replaced nodes retained until another View call")
	}
	if len(c.View().Nodes) != 0 || len(old) != 1 {
		t.Fatal("deletion cache invalidation failed")
	}
	c.Filter("b")
	c.View()
	if err := c.PreviewState(model.Default()); err != nil {
		t.Fatal(err)
	}
	if c.visibleNodes != nil {
		t.Fatal("preview replacement retained old cache")
	}
}

func TestBackendRefreshRetainsOtherSourcesAndOldViews(t *testing.T) {
	for _, mode := range []string{"success", "http-failure", "parse-failure", "limit", "deleted", "url-changed"} {
		t.Run(mode, func(t *testing.T) {
			started, release := make(chan struct{}), make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				close(started)
				select {
				case <-release:
				case <-r.Context().Done():
					return
				}
				if mode == "http-failure" {
					w.WriteHeader(503)
					return
				}
				if mode == "parse-failure" {
					w.Write([]byte("invalid"))
					return
				}
				w.Write([]byte(refreshNode))
			}))
			defer srv.Close()
			c := refreshClient(t, srv.URL)
			c.state.Nodes = backendNodes(5000, 4999)
			if mode == "limit" {
				c.state.Nodes = backendNodes(5000, 0)
			}
			old := c.View().State.Nodes
			want := slices.Clone(old)
			c.Update("a")
			select {
			case <-started:
			case <-time.After(time.Second):
				t.Fatal("request not started")
			}
			if mode == "deleted" {
				c.state.Subscriptions = nil
			}
			if mode == "url-changed" {
				c.state.Subscriptions = []model.Subscription{{ID: "a", Name: "new", URL: srv.URL + "/new"}}
			}
			close(release)
			awaitRefresh(t, c)
			if !reflect.DeepEqual(old, want) {
				t.Fatal("published old node array mutated")
			}
			if mode == "success" {
				if len(c.state.Nodes) != 2 || c.state.Nodes[0] != want[4999] || c.state.Nodes[1].SubscriptionID != "a" {
					t.Fatal("replacement lost or reordered another source")
				}
			} else if !slices.Equal(c.state.Nodes, want) {
				t.Fatal("failed/stale result replaced existing nodes")
			}
			if mode == "deleted" || mode == "url-changed" {
				if len(c.state.SubscriptionRecords) != 0 {
					t.Fatal("stale refresh wrote a record")
				}
			} else if len(c.state.SubscriptionRecords) != 1 {
				t.Fatal("refresh did not preserve its record")
			}
		})
	}
}

var backendNodeSink []model.Node

func TestBackendCommitStillPrunesRemovedDelayResults(t *testing.T) {
	c := subscriptionFixture(t)
	removed, kept := c.state.Nodes[0].ID, c.state.Nodes[1].ID
	c.delays[removed], c.delays[kept] = delay{ms: 25}, delay{ms: 60}
	next := c.state
	next.Nodes = slices.Clone(next.Nodes[1:])
	if !c.commit(next) {
		t.Fatal("commit failed")
	}
	if len(c.delays) != 1 || c.delays[kept].ms != 60 {
		t.Fatal("removed or live delay pruning changed")
	}
}

func BenchmarkBackendFilterCold(b *testing.B) {
	for _, matches := range []int{0, 1, 2500, 5000} {
		b.Run(fmt.Sprintf("matches-%d", matches), func(b *testing.B) {
			c := &Controller{state: model.State{Nodes: backendNodes(5000, matches)}, filterID: "a"}
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				c.revision++
				backendNodeSink = c.filteredNodes()
			}
		})
	}
}

func BenchmarkBackendRefreshCallback(b *testing.B) {
	for _, failure := range []bool{false, true} {
		b.Run(fmt.Sprintf("failure-%v", failure), func(b *testing.B) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if failure {
					w.WriteHeader(503)
					return
				}
				w.Write([]byte(refreshNode))
			}))
			defer srv.Close()
			c := New(b.TempDir(), true)
			defer c.Close()
			nodes := backendNodes(5000, 4999)
			sub := model.Subscription{ID: "a", Name: "test", URL: srv.URL}
			b.ReportAllocs()
			b.ResetTimer()
			b.StopTimer()
			for range b.N {
				c.state = model.Default()
				c.state.Nodes, c.state.Subscriptions = nodes, []model.Subscription{sub}
				c.updateSubscription(sub)
				var callback func()
				select {
				case callback = <-c.posted:
				case <-time.After(3 * time.Second):
					b.Fatal("request timed out")
				}
				b.StartTimer()
				callback()
				b.StopTimer()
				if c.busy || (failure && len(c.state.Nodes) != 5000) || (!failure && len(c.state.Nodes) != 2) {
					b.Fatal("invalid callback workload")
				}
			}
		})
	}
}
