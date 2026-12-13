package probe

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestExitRegionKeepsSameIPAndHonestConfidence(t *testing.T) {
	for _, tc := range []struct {
		name, body                 string
		cancel, conflict, verified bool
	}{
		{"consistent", `{"ip":"8.8.8.8","country":"US"}`, false, false, true},
		{"conflicting country", `{"ip":"8.8.8.8","country":"JP"}`, false, true, false},
		{"different egress", `{"ip":"1.1.1.1","country":"US"}`, false, true, false},
		{"unknown", `{"ip":"8.8.8.8"}`, false, false, false},
		{"cancelled", "", true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tc.cancel {
				cancel()
			}
			client := &http.Client{Transport: exitRoundTripper(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path != "/region/8.8.8.8" {
					t.Fatal("query was not bound to observed IP")
				}
				if tc.cancel {
					return nil, context.Canceled
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(tc.body)), Header: http.Header{}}, nil
			})}
			got := verifyExitRegion(ctx, client, Exit{IP: "8.8.8.8", Country: "US", Source: "https://first.invalid"}, "https://second.invalid/region/")
			if got.IP != "8.8.8.8" || got.RegionConflict != tc.conflict || got.RegionVerified != tc.verified || got.CheckedAt.IsZero() || got.RegionNote == "" {
				t.Fatalf("incorrect confidence: %+v", got)
			}
			if tc.conflict && got.Country != "" {
				t.Fatal("conflict kept a confirmed-looking country")
			}
		})
	}
	client := &http.Client{Transport: exitRoundTripper(func(r *http.Request) (*http.Response, error) { return nil, errors.New("timeout") })}
	got := verifyExitRegion(context.Background(), client, Exit{IP: "8.8.8.8", Country: "US"}, "https://timeout.invalid/")
	if got.RegionVerified || got.RegionSource != "" || got.RegionConflict || got.Country != "US" {
		t.Fatal("timeout fabricated a second confirmation")
	}
}
