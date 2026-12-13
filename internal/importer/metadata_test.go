package importer

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSubscriptionMetadataKeepsMissingDistinctFromZero(t *testing.T) {
	q := ParseUserInfo("upload=0; download=4294967296; total=10737418240; expire=1893456000")
	if q.Upload == nil || *q.Upload != 0 || q.Download == nil || *q.Download != 4294967296 || q.Total == nil || *q.Total != 10737418240 || q.Expire == nil || *q.Expire != 1893456000 {
		t.Fatalf("lost valid response metadata: %+v", q)
	}
	if used, ok := q.Used(); !ok || used != 4294967296 {
		t.Fatal("zero was treated as missing")
	}
	q = ParseUserInfo("upload=-1; download=no; total=9223372036854775808; expire=253402300800; unrelated=5")
	if q.Upload != nil || q.Download != nil || q.Total != nil || q.Expire != nil {
		t.Fatal("invalid counters were fabricated")
	}
	if _, ok := q.Used(); ok {
		t.Fatal("absent metadata became real traffic")
	}
	q = ParseUserInfo("Upload=10; DOWNLOAD=20; total=0; expire=0")
	if used, ok := q.Used(); !ok || used != 30 || q.Total == nil || q.Expire == nil {
		t.Fatal("case-insensitive/zero parsing failed")
	}
}

func TestFetchRetainsHeadersAndHTTPFailureWithoutURLSecrets(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/failure" {
			w.WriteHeader(503)
			return
		}
		w.Header().Set("subscription-userinfo", "upload=0; download=1024; total=4096; expire=1893456000")
		w.Write([]byte(vless))
	}))
	defer srv.Close()
	r, err := FetchSubscription(context.Background(), srv.URL+"/sub?token=secret")
	if err != nil || r.Body != vless || r.Status != 200 || r.Quota.Download == nil || *r.Quota.Download != 1024 {
		t.Fatalf("fetch discarded metadata: %+v %v", r, err)
	}
	r, err = FetchSubscription(context.Background(), srv.URL+"/failure?token=secret")
	if err == nil || r.Status != 503 || r.Body != "" {
		t.Fatal("HTTP failure was not retained")
	}
}
