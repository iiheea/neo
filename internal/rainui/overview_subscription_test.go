package rainui

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"rain/internal/model"
)

func TestOverviewQuotaMatchesOriginalDisplayPrecision(t *testing.T) {
	u, d, total := int64(0), int64(75365555113), int64(1024)*1073741824
	s := model.State{Subscriptions: []model.Subscription{{Name: "saved", Quota: model.SubscriptionQuota{Upload: &u, Download: &d, Total: &total}}}}
	got := overviewSubscriptionData(s, time.Now())
	if got.quota != "70.2 / 1024 GB" {
		t.Fatalf("unrounded byte fraction reached UI: %q", got.quota)
	}
}

func TestOverviewSubscriptionUsesPrimaryAndTruthfulMetadata(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.FixedZone("test", 9*3600))
	expire := now.AddDate(0, 0, 2).Unix()
	u, d, total := int64(1<<30), int64(2<<30), int64(10<<30)
	s := model.State{SelectedID: "node", PrimarySubscriptionID: "second", Nodes: []model.Node{{ID: "node", SubscriptionID: "first"}}, Subscriptions: []model.Subscription{{ID: "first", Name: "First"}, {ID: "second", Name: "Primary", Quota: model.SubscriptionQuota{Upload: &u, Download: &d, Total: &total, Expire: &expire}}}}
	got := overviewSubscriptionData(s, now)
	if got.name != "Primary" || got.quota != "3 / 10 GB" || got.percent != "30% 已用" || got.expires != "剩 3 天" || got.fill != .3 {
		t.Fatalf("wrong primary metadata: %+v", got)
	}
	s.Subscriptions[1].Disabled = true
	got = overviewSubscriptionData(s, now)
	if got.name != "First" || got.quota != "用量未提供" || got.percent != "配额未提供" || got.fill != 0 || got.expires != "到期未提供" {
		t.Fatalf("missing data became measured zero: %+v", got)
	}
	s.Subscriptions[0].Disabled = true
	if overviewSubscriptionData(s, now).name != "First" {
		t.Fatal("source fallback changed")
	}
	s.Subscriptions = nil
	if overviewSubscriptionData(s, now).name != "暂无订阅" {
		t.Fatal("empty source fallback changed")
	}
	s.Subscriptions = []model.Subscription{{Name: "Zero", Quota: model.SubscriptionQuota{Upload: new(int64), Download: new(int64), Total: &total}}}
	got = overviewSubscriptionData(s, now)
	if got.quota != "0 / 10 GB" || got.percent != "0% 已用" || got.fill != .04 {
		t.Fatalf("measured zero differs from source: %+v", got)
	}
}

func TestOverviewSubscriptionPartialQuotaAndLocalExpiry(t *testing.T) {
	u, d, total := int64(1<<29), int64(1<<30), int64(2<<30)
	for _, c := range []struct {
		q              model.SubscriptionQuota
		quota, percent string
		fill           float64
	}{
		{model.SubscriptionQuota{Upload: &u, Total: &total}, "总量 2 GB", "配额未提供", 0},
		{model.SubscriptionQuota{Download: &d}, "用量未提供", "配额未提供", 0},
		{model.SubscriptionQuota{Upload: &u, Download: &d}, "已用 1.5 GB", "配额未提供", 0},
		{model.SubscriptionQuota{Upload: &u, Download: &d, Total: &total}, "1.5 / 2 GB", "75% 已用", .75},
		{model.SubscriptionQuota{Upload: &total, Download: &d, Total: &total}, "3 / 2 GB", "150% 已用", 1},
	} {
		s := model.State{Subscriptions: []model.Subscription{{Name: "test", Quota: c.q}}}
		got := overviewSubscriptionData(s, time.Now())
		if got.quota != c.quota || got.percent != c.percent || got.fill != c.fill {
			t.Fatalf("partial quota: %+v vs %+v", got, c)
		}
	}
	zone := time.FixedZone("local", 9*3600)
	// UTC date is the previous day; the original uses the local calendar date
	// with its 23:59:59 end, not UTC midnight or expiry-now integer division.
	expire := time.Date(2026, 12, 6, 0, 30, 0, 0, zone).Unix()
	s := model.State{Subscriptions: []model.Subscription{{Name: "expiry", Quota: model.SubscriptionQuota{Expire: &expire}}}}
	for _, c := range []struct {
		now  time.Time
		want string
	}{
		{time.Date(2026, 12, 5, 12, 0, 0, 0, zone), "剩 2 天"},
		{time.Date(2026, 12, 6, 23, 59, 58, 0, zone), "剩 1 天"},
		{time.Date(2026, 12, 6, 23, 59, 59, 0, zone), "剩 0 天"},
		{time.Date(2026, 12, 7, 12, 0, 0, 0, zone), "剩 0 天"},
	} {
		if got := overviewSubscriptionData(s, c.now); got.expires != c.want {
			t.Fatalf("local expiry %v: %+v", c.now, got)
		}
	}
}

func TestOverviewSubscriptionFieldGeometryAgainstOriginalDOM(t *testing.T) {
	b, err := os.ReadFile("testdata/overview-subscription-source.json")
	if err != nil {
		t.Fatal(err)
	}
	var source struct {
		State model.State
		Cases []struct {
			Width  float64
			Fields map[string]struct {
				X, Y, W, H float64
				Text       string
			}
		}
	}
	if err = json.Unmarshal(b, &source); err != nil || len(source.Cases) != 4 {
		t.Fatal("incomplete original field evidence", err)
	}
	f, err := loadFonts()
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	for _, c := range source.Cases {
		g := &Game{fonts: f, scale: 1, w: c.Width}
		fields := c.Fields
		box := fields[".bento-row-3>.lg-card:nth-child(2)"]
		// Source text is sampled independently; the calendar moves between
		// runs. No expected rectangles enter the actual field layout.
		data := overviewSubscriptionData(source.State, time.Now())
		data.expires = fields["#dash-sub-days"].Text
		// This DOM fixture injected raw numbers directly into the HTML and did
		// not pass through HtmlDesktopBridge's one-decimal formatting. Keep its
		// independently sampled input text for this geometry-only comparison;
		// TestOverviewQuotaMatchesOriginalDisplayPrecision covers the bridge.
		data.quota = fields["#dash-sub-quota"].Text
		l := g.layoutOverviewSubscription(rect{box.X, box.Y, box.W, box.H}, data)
		for selector, got := range map[string]rect{".prof-title-line": l.title, "#dash-sub-name": l.name, "#dash-sub-days": l.expires, ".sub-progress-track": l.track, "#dash-sub-fill": l.fill, ".prof-stats-line": l.stats, "#dash-sub-pct": l.percent, "#dash-sub-quota": l.quota} {
			want := fields[selector]
			if got != (rect{want.X, want.Y, want.W, want.H}) {
				t.Errorf("width %v %s got %+v want %+v", c.Width, selector, got, want)
			}
		}
		long := data
		long.name = strings.Repeat("长名称Very-long-source-", 8)
		wrapped := g.layoutOverviewSubscription(rect{0, 0, box.W, 5000}, long)
		if strings.Join(wrapped.nameLines, "") != long.name || wrapped.name.x+wrapped.name.w > wrapped.expires.x-8 || wrapped.track.y < wrapped.name.y+wrapped.name.h+12 {
			t.Fatal("long subscription lost text or overlaps date/track")
		}
	}
}
