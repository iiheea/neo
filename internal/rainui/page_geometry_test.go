package rainui

import (
	"encoding/json"
	"os"
	"rain/internal/model"
	"strings"
	"testing"
)

// Expected rectangles are extracted from the complete production DOM. The
// paired native fixture supplies only the display data, never the answer.
func TestSubscriptionAndAllSettingsAgainstProductionGeometry(t *testing.T) {
	data, err := os.ReadFile("testdata/page-geometry-source.json")
	if err != nil {
		t.Fatal(err)
	}
	var source struct {
		FullDOM bool
		Frames  []struct {
			Name          string
			Page          int
			Width, Height float64
			State         model.State
			SettingItems  []settingItem
			Layout        map[string][]geometryBox
		}
	}
	if err = json.Unmarshal(data, &source); err != nil || !source.FullDOM || len(source.Frames) != 32 {
		t.Fatal("expected 12 subscription and 20 complete-DOM settings scenes", err)
	}
	f, err := loadFonts()
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	for _, frame := range source.Frames {
		t.Run(frame.Name, func(t *testing.T) {
			check := func(got rect, selector string, index int) {
				t.Helper()
				boxes := frame.Layout[selector]
				if index >= len(boxes) || geometryRect(got) != boxes[index] {
					t.Fatalf("%s[%d]: got %+v, source %+v", selector, index, got, boxes)
				}
			}
			g := &Game{fonts: f, scale: 1, w: frame.Width, h: frame.Height, content: rect{225, 58, frame.Width - 235, frame.Height - 68}}
			g.view.State, g.view.Revision = frame.State, 1
			if frame.Page == 2 {
				if strings.HasSuffix(frame.Name, "-open") {
					g.scene("preview-a").value = 1
				}
				d := subscriptionGrid(g.content, g.w)
				g.layoutSubscriptions(&d)
				// Keep the production fixture immutable. Apply only the vertical
				// consequences of the explicitly requested larger type. Horizontal
				// tracks, fixed wide panels, padding and row gaps remain exact.
				original := frame.Layout[".nr-card"]
				if len(g.subscriptionCards) != len(original) {
					t.Fatal("card count changed")
				}
				delta := 0.0
				for start := 0; start < len(original); {
					end := start
					oldH, newH := 0.0, 0.0
					for end < len(original) && original[end].Y == original[start].Y {
						oldH = max(oldH, original[end].H)
						newH = max(newH, g.subscriptionCards[end].box.h)
						end++
					}
					for i := start; i < end; i++ {
						card := g.subscriptionCards[i]
						scene := g.scene(frame.State.Subscriptions[i].ID)
						height := 230 + max(0, float64(len(scene.titleLines))*24-48) + g.subscriptionSummary(frame.State.Subscriptions[i], card.box.w).extraHeight
						if strings.HasSuffix(frame.Name, "-open") && i == 0 {
							height += 257
							for _, field := range scene.fields {
								height += float64(max(1, len(field.lines))) * 22
							}
						}
						if card.box.h != height {
							t.Fatalf("card %d text-height mismatch: %v vs %v", i, card.box.h, height)
						}
						frame.Layout[".nr-card"][i].Y += delta
						frame.Layout[".nr-card"][i].H = height
					}
					delta += newH - oldH
					start = end
				}
				if frame.Width <= 1160 {
					for _, selector := range []string{".prof-list-card", "#profiles-list-host"} {
						boxes := frame.Layout[selector]
						boxes[0].H += delta
					}
					frame.Layout[".prof-logs-card"][0].Y += delta
				}
				check(d.list, ".prof-list-card", 0)
				check(d.records, ".prof-logs-card", 0)
				check(subscriptionListHost(d.list), "#profiles-list-host", 0)
				if len(g.subscriptionCards) != len(frame.Layout[".nr-card"]) {
					t.Fatal("card count differs from the original fixture")
				}
				for i, card := range g.subscriptionCards {
					check(card.box, ".nr-card", i)
				}
				return
			}
			host := frame.Layout[".set-items-host"][0]
			content := rect{host.X, host.Y, host.W, host.H}
			y := content.y + 14
			for i, item := range frame.SettingItems {
				l := g.settingLayout(item, content, y)
				want := frame.Layout[".set-item-row"][i]
				copyH := float64(len(l.title))*21 + 4 + float64(len(l.desc))*19
				if l.box.x != want.X || l.box.w != want.W || l.box.y != y || l.box.h != max(copyH, l.control.h)+26 {
					t.Fatalf("source tracks/readable row flow changed: %+v", l)
				}
				if l.copy.x != l.box.x+15 || l.copy.h != copyH || l.copy.y+l.copy.h > l.box.y+l.box.h-12.99 || l.control.x+l.control.w != l.box.x+l.box.w-15 || l.control.y < l.box.y+12.99 || l.control.y+l.control.h > l.box.y+l.box.h-12.99 || l.copy.intersects(l.control) {
					t.Fatalf("text and control overlap or escape padding: %+v", l)
				}
				if l.copy.w+l.control.w+46 != l.box.w {
					t.Fatal("source horizontal gap changed")
				}
				y += l.box.h + 8
			}
		})
	}
}
