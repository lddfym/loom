// Package member owns the shared member-side view of deliveries.
package member

import (
	"cmp"
	"slices"

	"loom/internal/server/collaboration/messaging"
)

// Pending returns a view over the supplied transaction's deliveries.
func Pending(deliveries []messaging.Delivery) []*messaging.Delivery {
	var list []*messaging.Delivery
	for i := range deliveries {
		d := &deliveries[i]
		if d.State == "pending" {
			list = append(list, d)
		}
	}
	slices.SortStableFunc(list, func(a, b *messaging.Delivery) int { return cmp.Compare(a.Position, b.Position) })
	return list
}

// Inboxes groups the ordered, pending deliveries by stable member identity.
// The first item in each inbox determines scheduling order between members.
func Inboxes(pending []*messaging.Delivery) ([]string, map[string][]*messaging.Delivery) {
	var order []string
	grouped := map[string][]*messaging.Delivery{}
	for _, d := range pending {
		if len(grouped[d.MemberID]) == 0 {
			order = append(order, d.MemberID)
		}
		grouped[d.MemberID] = append(grouped[d.MemberID], d)
	}
	return order, grouped
}
