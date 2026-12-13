package rainui

import "rain/internal/model"

// Match liquid-app.js buildSubscriptionGroups: configured source order, manual
// last, no empty groups. Disabled nodes stay saved but never enter the catalog.
func overviewNodeSources(state model.State) []model.Subscription {
	counts := make(map[string]int, len(state.Subscriptions)+1)
	for _, n := range state.Nodes {
		if state.NodeEnabled(n) {
			counts[n.SubscriptionID]++
		}
	}
	var sources []model.Subscription
	for _, s := range state.Subscriptions {
		if !s.Disabled && counts[s.ID] != 0 {
			sources = append(sources, s)
		}
	}
	if counts[""] != 0 {
		sources = append(sources, model.Subscription{ID: "manual", Name: "手动添加"})
	}
	return sources
}
