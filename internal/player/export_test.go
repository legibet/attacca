package player

import "slices"

// Upcoming returns the entries after the current one in play order: up to the
// end of the play order, followed under repeat all by the entries before the
// current one. Repeat one is not reflected, so the list shows where Next goes.
func (q *Queue) Upcoming() []Entry {
	order := q.playOrder()
	i := slices.Index(order, q.current)
	if i < 0 {
		return nil
	}
	ids := order[i+1:]
	if q.repeat == RepeatAll {
		ids = slices.Concat(ids, order[:i])
	}
	entries := make([]Entry, len(ids))
	for k, id := range ids {
		entries[k] = q.entry(id)
	}
	return entries
}
