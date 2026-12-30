// Package refresh orders concurrent updates to a shared snapshot.
package refresh

import "context"

// Order tracks refreshes for one cache. Call both methods under the same
// lock as the cache read or write, leaving the fetch outside the lock.
type Order struct {
	started   uint64
	published uint64
}

func (order *Order) Start() uint64 {
	order.started++

	return order.started
}

// Accept lets an earlier request fill the cache while a later request is
// pending or canceled, but never replace a newer published result.
func (order *Order) Accept(ctx context.Context, sequence uint64) bool {
	if ctx.Err() != nil || sequence <= order.published {
		return false
	}

	order.published = sequence

	return true
}
