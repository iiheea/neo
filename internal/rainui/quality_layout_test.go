package rainui

import (
	"rain/internal/client"
	"rain/internal/kernel"
	"rain/internal/model"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestBackupPriorityFollowsLiveSubscriptionWithoutChangingFailoverOrder(t *testing.T) {
	g := &Game{fields: map[string]*editField{}, backupSource: "all"}
	g.view.State.Subscriptions = []model.Subscription{{ID: "a", Name: "主用"}, {ID: "b", Name: "正在连接"}, {ID: "c", Disabled: true}}
	g.view.State.PrimarySubscriptionID = "a"
	g.view.State.Nodes = []model.Node{{ID: "c1", SubscriptionID: "c"}, {ID: "b1", SubscriptionID: "b"}, {ID: "a1", SubscriptionID: "a"}, {ID: "m1"}, {ID: "b2", SubscriptionID: "b"}}
	ids := func() []string {
		var out []string
		for _, n := range g.backupVisible() {
			out = append(out, n.ID)
		}
		return out
	}
	if got := ids(); !reflect.DeepEqual(got, []string{"a1", "b1", "m1", "b2", "c1"}) {
		t.Fatal(got)
	}
	g.view.Status = kernel.Status{Phase: kernel.Running, NodeID: "b1"}
	if got := ids(); !reflect.DeepEqual(got, []string{"b1", "b2", "a1", "m1", "c1"}) {
		t.Fatal(got)
	}
	g.backupSource = "selected"
	g.backupDraft = []string{"a1", "b2", "b1"}
	if got := ids(); !reflect.DeepEqual(got, g.backupDraft) {
		t.Fatal("changed user's failover order", got)
	}
	g.backupSource = "b"
	g.setField("backupSearch", "正在连接")
	if got := ids(); !reflect.DeepEqual(got, []string{"b1", "b2"}) {
		t.Fatal("source/search changed", got)
	}
	if g.view.State.Nodes[0].ID != "c1" {
		t.Fatal("sorted original state")
	}
}

func TestSubscriptionFeedbackKeepsOwnerAndNaturalSpaceAtEveryDPI(t *testing.T) {
	f, err := loadFonts()
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	now := time.Now()
	message := "更新失败，请稍后重试或查看日志"
	for _, scale := range []float64{1, 1.25, 1.5, 2} {
		g := &Game{fonts: f, scale: scale}
		a, b := &subScene{}, &subScene{}
		result := client.SubscriptionResult{Generation: 2, Message: message, Failed: true, Until: now.Add(7 * time.Second)}
		for range 100 {
			a.stepFeedback(result, now, 1.0/60)
			b.stepFeedback(client.SubscriptionResult{}, now, 1.0/60)
		}
		if b.feedback.value != 0 || b.feedbackResult.Message != "" {
			t.Fatal("result leaked to another card")
		}
		for _, width := range []float64{200, 288, 326} {
			h := g.subscriptionFeedbackHeight(a, width)
			box := rect{27, 51, width, 700}
			lines := g.wrap(message, 14, width-42)
			if strings.Join(lines, "") != message {
				t.Fatal("lost feedback text")
			}
			for _, line := range lines {
				if g.weightedWidth(line, 14, 600, false) > width-42+.01 {
					t.Fatal("feedback overflow")
				}
			}
			for _, p := range []float64{0, .15, .5, 1} {
				a.feedback.value = p
				area := g.subscriptionFeedbackArea(a, box, 230+h*p)
				if area.y < box.y+195-.01 || area.y+area.h > box.y+230+h*p-35+.01 {
					t.Fatal("feedback escaped reserved space", area)
				}
			}
			a.feedback.value = 1
		}
		for range 100 {
			a.stepFeedback(client.SubscriptionResult{}, now.Add(8*time.Second), 1.0/60)
		}
		if a.feedback.value != 0 || a.feedbackResult.Message != "" {
			t.Fatal("expired feedback retained")
		}
	}
}
