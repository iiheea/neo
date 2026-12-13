package client

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"rain/internal/model"
)

func TestSubscriptionResultBelongsToCardAndExpiresWithoutPersistentNotice(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) }))
	defer srv.Close()
	c := refreshClient(t, srv.URL)
	c.Update("a")
	awaitRefresh(t, c)
	result, ok := c.View().SubscriptionResults["a"]
	if !ok || !result.Failed || result.Generation == 0 || result.Message == "" || c.noticeError {
		t.Fatal("failure escaped its card or was not reported")
	}
	if len(c.state.Nodes) != 1 || c.state.Nodes[0].Name != "old" {
		t.Fatal("failure replaced known nodes")
	}
	c.Tick(result.Until.Add(time.Millisecond))
	if len(c.View().SubscriptionResults) != 0 {
		t.Fatal("expired card result retained")
	}
	c.subscriptionResults["removed"] = SubscriptionResult{Message: "obsolete", Until: time.Now().Add(time.Hour)}
	c.Tick(time.Now())
	if len(c.subscriptionResults) != 0 {
		t.Fatal("deleted card result retained")
	}
}

func TestStaleSubscriptionGenerationCannotOverwriteNewCardResult(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-release:
		case <-r.Context().Done():
		}
		w.WriteHeader(503)
	}))
	defer srv.Close()
	c := refreshClient(t, srv.URL)
	c.Update("a")
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("request did not start")
	}
	c.cancelNetwork()
	want := SubscriptionResult{Generation: c.request, Message: "new result", Until: time.Now().Add(time.Hour)}
	c.subscriptionResults = map[string]SubscriptionResult{"a": want}
	close(release)
	c.networkJobs.Wait()
	c.Poll()
	if c.subscriptionResults["a"] != want {
		t.Fatal("old callback overwrote newer result")
	}
	c.state.Subscriptions = []model.Subscription{}
	c.Tick(time.Now())
	if len(c.subscriptionResults) != 0 {
		t.Fatal("removed subscription result survived")
	}
}
