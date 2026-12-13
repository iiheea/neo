package importer

import "rain/internal/model"

// ParseSubscription extracts only the fetched node catalog. Server-side DNS,
// routing, listeners and UI preferences do not replace the user's settings.
// Node connection parameters still use the same atomic, verified parser.
func ParseSubscription(input, subscriptionID string) ([]model.Node, error) {
	return parseInput(input, subscriptionID, true)
}
