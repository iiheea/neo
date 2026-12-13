package neoimport

import (
	"errors"

	"rain/internal/model"
)

// MergeVerifiedHysteria2 adds only explicitly tested Hysteria2 nodes from a
// read-only source snapshot. Subscription records and existing node selection
// stay owned by the target state.
func MergeVerifiedHysteria2(target *model.State, source model.State, verifiedIDs []string) (int, error) {
	if target == nil || len(verifiedIDs) == 0 {
		return 0, errors.New("no verified Hysteria2 nodes")
	}
	verified := make(map[string]bool, len(verifiedIDs))
	for _, id := range verifiedIDs {
		if id == "" || verified[id] {
			return 0, errors.New("verified node list is invalid")
		}
		verified[id] = true
	}
	sourceNodes := make(map[string]model.Node, len(source.Nodes))
	for _, node := range source.Nodes {
		if node.Protocol == "hysteria2" {
			sourceNodes[node.ID] = node
		}
	}
	subs := make(map[string]bool, len(target.Subscriptions))
	for _, sub := range target.Subscriptions {
		subs[sub.ID] = true
	}
	existing := make(map[string]bool, len(target.Nodes))
	for _, node := range target.Nodes {
		existing[node.ID] = true
	}
	for id := range verified {
		node, ok := sourceNodes[id]
		if !ok {
			return 0, errors.New("verified item is not a source Hysteria2 node")
		}
		if node.SubscriptionID != "" && !subs[node.SubscriptionID] {
			return 0, errors.New("verified node refers to a subscription missing from the target")
		}
	}
	added := 0
	for id := range verified {
		node := sourceNodes[id]
		if existing[id] {
			continue
		}
		if err := node.Normalize(); err != nil {
			return 0, errors.New("verified Hysteria2 node failed validation")
		}
		target.Nodes = append(target.Nodes, node)
		existing[id] = true
		added++
	}
	return added, nil
}
