// Package player plays a queue of tracks through the audio engine. The
// Controller owns the engine and keeps its current track and successor in
// step with the Queue; the ListenTracker decides when a play is reported.
// The Queue and the ListenTracker do no I/O.
package player

import (
	"fmt"
	"math/rand/v2"
	"slices"
)

// EntryID identifies one entry of a queue. The same track queued twice has
// two entries with different IDs. IDs are never reused by a Queue, and zero
// means no entry.
type EntryID uint64

// Entry is one item of the queue.
type Entry struct {
	ID      EntryID `json:"id"`
	TrackID string  `json:"track"`
}

// Repeat is the repeat mode.
type Repeat int

const (
	RepeatOff Repeat = iota
	RepeatAll
	RepeatOne
)

var repeatNames = [...]string{RepeatOff: "off", RepeatAll: "all", RepeatOne: "one"}

func (r Repeat) valid() bool { return r >= RepeatOff && r <= RepeatOne }

func (r Repeat) String() string {
	if !r.valid() {
		return fmt.Sprintf("Repeat(%d)", int(r))
	}
	return repeatNames[r]
}

// Cycle returns the mode the repeat button switches to: off, all, one, off.
func (r Repeat) Cycle() Repeat {
	switch r {
	case RepeatOff:
		return RepeatAll
	case RepeatAll:
		return RepeatOne
	default:
		return RepeatOff
	}
}

// MarshalText encodes the mode as "off", "all" or "one".
func (r Repeat) MarshalText() ([]byte, error) {
	if !r.valid() {
		return nil, fmt.Errorf("player: invalid repeat mode %d", int(r))
	}
	return []byte(repeatNames[r]), nil
}

// UnmarshalText decodes "off", "all" or "one".
func (r *Repeat) UnmarshalText(text []byte) error {
	i := slices.Index(repeatNames[:], string(text))
	if i < 0 {
		return fmt.Errorf("player: invalid repeat mode %q", text)
	}
	*r = Repeat(i)
	return nil
}

// Trigger says why the queue advances.
type Trigger int

const (
	// Auto is an advance because the current track ended by itself.
	Auto Trigger = iota
	// Manual is an advance because the listener asked for the next track.
	Manual
)

// Queue is the play queue.
//
// It keeps two orders over the same entries: the displayed order, which only
// the listener's edits change, and the play order, which is the displayed
// order while shuffle is off and a random permutation while it is on.
//
// Entries added with PlayNext form the up-next block. The block plays in the
// order its entries were added. In both orders it is contiguous and lies after
// the current entry; usually directly after it. It may sit further ahead only
// after the listener moved the current entry back (Previous, Jump), so that
// what lay between plays again before the block. Whenever the
// current entry reaches or passes the block's start any other way, the block
// moves to directly after the current entry. An entry leaves the block when it
// becomes current or is removed.
//
// A Queue is not safe for concurrent use.
type Queue struct {
	rng      *rand.Rand
	tracks   map[EntryID]string
	display  []EntryID
	shuffled []EntryID // play order while shuffle is on
	upNext   []EntryID
	current  EntryID // zero only when the queue is empty
	shuffle  bool
	repeat   Repeat
	lastID   EntryID
	rev      uint64 // incremented on every queue state mutation
	rowsRev  uint64 // incremented whenever Rows() output may change
}

// New returns an empty queue with shuffle and repeat off. rng supplies the
// shuffle order and must not be nil.
func New(rng *rand.Rand) *Queue {
	return &Queue{rng: rng, tracks: map[EntryID]string{}}
}

// Len returns the number of entries.
func (q *Queue) Len() int { return len(q.display) }

// Current returns the current entry. It is false only when the queue is empty.
func (q *Queue) Current() (Entry, bool) {
	if q.current == 0 {
		return Entry{}, false
	}
	return q.entry(q.current), true
}

// Shuffle reports whether shuffle is on.
func (q *Queue) Shuffle() bool { return q.shuffle }

// Repeat returns the repeat mode.
func (q *Queue) Repeat() Repeat { return q.repeat }

// SetRepeat sets the repeat mode. An invalid mode is ignored.
func (q *Queue) SetRepeat(r Repeat) {
	if r.valid() && r != q.repeat {
		q.repeat = r
		q.rev++
	}
}

// Replace replaces the whole queue with trackIDs and makes the entry at start
// current. A start outside the list selects the first entry. Nothing of the
// old queue is kept, the up-next block included. Under shuffle the new play
// order starts with the current entry. An empty list empties the queue.
func (q *Queue) Replace(trackIDs []string, start int) {
	q.tracks = map[EntryID]string{}
	q.display = q.newEntries(trackIDs)
	q.shuffled = nil
	q.upNext = nil
	q.current = 0
	q.rev++
	q.rowsRev++
	if len(q.display) == 0 {
		return
	}
	if start < 0 || start >= len(q.display) {
		start = 0
	}
	q.current = q.display[start]
	if q.shuffle {
		q.shuffled = q.shuffledFromCurrent()
	}
}

// PlayNext inserts trackIDs at the end of the up-next block, which lies
// after the current entry in both orders, so a second PlayNext lands after the
// first one's entries. On an empty queue it behaves like Add.
func (q *Queue) PlayNext(trackIDs []string) {
	if q.current == 0 {
		q.Add(trackIDs)
		return
	}
	if len(trackIDs) == 0 {
		return
	}
	ids := q.newEntries(trackIDs)
	anchor := q.current
	if len(q.upNext) > 0 {
		anchor = q.upNext[len(q.upNext)-1]
	}
	q.display = insertAfter(q.display, anchor, ids)
	if q.shuffle {
		q.shuffled = insertAfter(q.shuffled, anchor, ids)
	}
	q.upNext = append(q.upNext, ids...)
	q.settle()
	q.rev++
	q.rowsRev++
}

// Add appends trackIDs to the end of the displayed order. Under shuffle they
// are also appended to the end of the play order, in a random order among
// themselves. On an empty queue the first added entry becomes
// current, as with Replace(trackIDs, 0).
func (q *Queue) Add(trackIDs []string) {
	if q.current == 0 {
		q.Replace(trackIDs, 0)
		return
	}
	if len(trackIDs) == 0 {
		return
	}
	ids := q.newEntries(trackIDs)
	q.display = append(q.display, ids...)
	if q.shuffle {
		added := slices.Clone(ids)
		q.rng.Shuffle(len(added), func(i, j int) { added[i], added[j] = added[j], added[i] })
		q.shuffled = append(q.shuffled, added...)
	}
	q.rev++
	q.rowsRev++
}

// SetShuffle turns shuffle on or off. Turning it on draws a new random play
// order that starts with the current entry, with the up-next block directly
// after it; the displayed order is unchanged. Turning it off makes the play
// order the displayed order again, continuing from the current entry. Setting
// the mode it already has does nothing.
func (q *Queue) SetShuffle(on bool) {
	if on == q.shuffle {
		return
	}
	q.shuffle = on
	q.shuffled = nil
	if on && q.current != 0 {
		q.shuffled = q.shuffledFromCurrent()
	}
	q.rev++
}

// Peek returns the entry an automatic advance would make current, without
// changing anything: the current entry again under repeat one, the first
// entry of the play order after the last under repeat all. It is false when
// the queue is empty or an automatic advance would end it.
func (q *Queue) Peek() (Entry, bool) {
	id, ended := q.successor(Auto)
	if ended {
		return Entry{}, false
	}
	return q.entry(id), true
}

// Advance moves to the next entry in play order and reports whether the queue
// ended.
//
// Auto replays the current entry under repeat one. Manual moves on even under
// repeat one; at the last entry it stays there. At the last
// entry with repeat all both wrap to the first entry of the play order. With
// repeat off the queue ends: the first entry of the play order becomes current
// and Advance returns true. Advance on an empty queue returns true.
//
// When the new current entry is in the up-next block, it leaves the block.
func (q *Queue) Advance(t Trigger) (ended bool) {
	prev := q.current
	id, ended := q.successor(t)
	q.current = id
	displayChanged, settled := q.settle()
	if q.current != prev || displayChanged {
		q.rowsRev++
	}
	if q.current != prev || settled {
		q.rev++
	}
	return ended
}

// Previous moves to the previous entry in play order. At the first entry it
// wraps to the last under repeat all and otherwise stays. The rule that
// restarts the track after 10 seconds of playback belongs to the caller: it
// calls Previous only when the track should change, and restarts the track
// itself when Previous leaves the current entry unchanged.
func (q *Queue) Previous() {
	order := q.playOrder()
	i := slices.Index(order, q.current)
	prev := q.current
	switch {
	case i < 0:
		return
	case i > 0:
		q.current = order[i-1]
	case q.repeat == RepeatAll:
		q.current = order[len(order)-1]
	}
	displayChanged, settled := q.settle()
	if q.current != prev || displayChanged {
		q.rowsRev++
	}
	if q.current != prev || settled {
		q.rev++
	}
}

// Jump makes the entry id current and keeps the queue. The play order is not
// changed, so under shuffle playback continues from the entry's place in the
// play order. An entry from the up-next block leaves it, and the rest of the
// block moves to directly after the new current entry. An unknown id does
// nothing.
func (q *Queue) Jump(id EntryID) {
	if _, ok := q.tracks[id]; !ok {
		return
	}
	prev := q.current
	q.current = id
	displayChanged, settled := q.settle()
	if q.current != prev || displayChanged {
		q.rowsRev++
	}
	if q.current != prev || settled {
		q.rev++
	}
}

// Remove removes the given entries; unknown IDs are ignored. When the current
// entry is removed, the first remaining entry that followed it in play order
// becomes current, wrapping to the start of the play order whatever the repeat
// mode; an entry from the up-next block that becomes current leaves the block.
// Removing every entry empties the queue.
func (q *Queue) Remove(ids ...EntryID) {
	gone := map[EntryID]bool{}
	for _, id := range ids {
		if _, ok := q.tracks[id]; ok {
			gone[id] = true
		}
	}
	if len(gone) == 0 {
		return
	}
	if gone[q.current] {
		order := q.playOrder()
		i := slices.Index(order, q.current)
		q.current = 0
		for k := 1; k < len(order); k++ {
			if id := order[(i+k)%len(order)]; !gone[id] {
				q.current = id
				break
			}
		}
	}
	isGone := func(id EntryID) bool { return gone[id] }
	q.display = slices.DeleteFunc(q.display, isGone)
	q.shuffled = slices.DeleteFunc(q.shuffled, isGone)
	q.upNext = slices.DeleteFunc(q.upNext, isGone)
	for id := range gone {
		delete(q.tracks, id)
	}
	q.settle()
	q.rev++
	q.rowsRev++
}

// Move moves the entry id to index to of the displayed order, clamped to the
// queue. Under shuffle the play order is unchanged, except as the up-next
// block requires.
//
// Block membership follows the drop position: an entry dropped
// directly after the current entry or after a block entry, while the block has
// other entries, joins the block at that position; a block entry dropped
// anywhere else leaves it. Moving the current entry keeps the block after it.
// An unknown id does nothing.
func (q *Queue) Move(id EntryID, to int) {
	from := slices.Index(q.display, id)
	if from < 0 {
		return
	}
	to = max(0, min(to, len(q.display)-1))
	q.display = slices.Insert(slices.Delete(q.display, from, from+1), to, id)
	if id != q.current {
		q.upNext = slices.DeleteFunc(q.upNext, func(e EntryID) bool { return e == id })
		if len(q.upNext) > 0 && to > 0 {
			if prev := q.display[to-1]; prev == q.current || slices.Contains(q.upNext, prev) {
				q.upNext = append(q.upNext, id)
				pos := map[EntryID]int{}
				for i, e := range q.display {
					pos[e] = i
				}
				slices.SortFunc(q.upNext, func(a, b EntryID) int { return pos[a] - pos[b] })
			}
		}
	}
	q.settle()
	q.rev++
	q.rowsRev++
}

// Clear empties the queue. Shuffle and repeat keep their modes.
func (q *Queue) Clear() {
	q.Replace(nil, 0)
}

// Row is an entry in the displayed order.
type Row struct {
	Entry
	Current bool // the current entry
}

// Rows returns the entries in displayed order.
func (q *Queue) Rows() []Row {
	rows := make([]Row, len(q.display))
	for i, id := range q.display {
		rows[i] = Row{Entry: q.entry(id), Current: id == q.current}
	}
	return rows
}

// Snapshot is the complete state of a queue in a JSON-serialisable form, for
// session restore.
type Snapshot struct {
	Entries []Entry `json:"entries"` // in displayed order
	// PlayOrder is the play order while shuffle is on, and empty otherwise.
	PlayOrder []EntryID `json:"playOrder,omitempty"`
	Current   EntryID   `json:"current,omitempty"`
	UpNext    []EntryID `json:"upNext,omitempty"`
	Shuffle   bool      `json:"shuffle"`
	Repeat    Repeat    `json:"repeat"`
}

// Snapshot returns the state of the queue. It shares no memory with the queue.
func (q *Queue) Snapshot() Snapshot {
	entries := make([]Entry, len(q.display))
	for i, id := range q.display {
		entries[i] = q.entry(id)
	}
	return Snapshot{
		Entries:   entries,
		PlayOrder: slices.Clone(q.shuffled),
		Current:   q.current,
		UpNext:    slices.Clone(q.upNext),
		Shuffle:   q.shuffle,
		Repeat:    q.repeat,
	}
}

// Restore replaces the queue's state with s. When s is inconsistent, the
// queue is left empty with shuffle and repeat off, and Restore returns an
// error. A block that is not in place is moved to directly
// after the current entry rather than rejected.
func (q *Queue) Restore(s Snapshot) error {
	err := q.restore(s)
	if err != nil {
		*q = Queue{rng: q.rng, tracks: map[EntryID]string{}, lastID: q.lastID, rev: q.rev + 1, rowsRev: q.rowsRev + 1}
		return fmt.Errorf("player: restore queue: %w", err)
	}
	q.rev++
	q.rowsRev++
	return nil
}

func (q *Queue) restore(s Snapshot) error {
	if !s.Repeat.valid() {
		return fmt.Errorf("invalid repeat mode %d", int(s.Repeat))
	}
	tracks := make(map[EntryID]string, len(s.Entries))
	display := make([]EntryID, len(s.Entries))
	lastID := q.lastID
	for i, e := range s.Entries {
		if e.ID == 0 || e.TrackID == "" {
			return fmt.Errorf("invalid entry %+v", e)
		}
		if _, dup := tracks[e.ID]; dup {
			return fmt.Errorf("duplicate entry %d", e.ID)
		}
		tracks[e.ID] = e.TrackID
		display[i] = e.ID
		lastID = max(lastID, e.ID)
	}
	if len(display) == 0 {
		if s.Current != 0 || len(s.UpNext) > 0 || len(s.PlayOrder) > 0 {
			return fmt.Errorf("empty queue with a current entry, block or play order")
		}
	} else if _, ok := tracks[s.Current]; !ok {
		return fmt.Errorf("current entry %d is not in the queue", s.Current)
	}
	var shuffled []EntryID
	switch {
	case s.Shuffle && len(display) > 0:
		if !isPermutation(s.PlayOrder, tracks) {
			return fmt.Errorf("play order does not match the entries")
		}
		shuffled = slices.Clone(s.PlayOrder)
	case len(s.PlayOrder) > 0:
		return fmt.Errorf("play order without shuffle")
	}
	seen := map[EntryID]bool{}
	for _, id := range s.UpNext {
		if _, ok := tracks[id]; !ok || id == s.Current || seen[id] {
			return fmt.Errorf("invalid up-next entry %d", id)
		}
		seen[id] = true
	}

	q.tracks = tracks
	q.display = display
	q.shuffled = shuffled
	q.upNext = slices.Clone(s.UpNext)
	q.current = s.Current
	q.shuffle = s.Shuffle
	q.repeat = s.Repeat
	q.lastID = lastID
	q.settle()
	return nil
}

func isPermutation(ids []EntryID, of map[EntryID]string) bool {
	if len(ids) != len(of) {
		return false
	}
	seen := make(map[EntryID]bool, len(ids))
	for _, id := range ids {
		if _, ok := of[id]; !ok || seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}

func (q *Queue) entry(id EntryID) Entry {
	return Entry{ID: id, TrackID: q.tracks[id]}
}

func (q *Queue) newEntries(trackIDs []string) []EntryID {
	ids := make([]EntryID, len(trackIDs))
	for i, track := range trackIDs {
		q.lastID++
		ids[i] = q.lastID
		q.tracks[q.lastID] = track
	}
	return ids
}

func (q *Queue) playOrder() []EntryID {
	if q.shuffle {
		return q.shuffled
	}
	return q.display
}

// shuffledFromCurrent returns a random play order that starts with the current
// entry followed by the up-next block.
func (q *Queue) shuffledFromCurrent() []EntryID {
	rest := slices.DeleteFunc(slices.Clone(q.display), func(id EntryID) bool {
		return id == q.current || slices.Contains(q.upNext, id)
	})
	q.rng.Shuffle(len(rest), func(i, j int) { rest[i], rest[j] = rest[j], rest[i] })
	return slices.Concat([]EntryID{q.current}, q.upNext, rest)
}

// successor returns the entry an advance makes current, and whether the
// advance ends the queue.
func (q *Queue) successor(t Trigger) (id EntryID, ended bool) {
	order := q.playOrder()
	i := slices.Index(order, q.current)
	switch {
	case i < 0:
		return 0, true
	case t == Auto && q.repeat == RepeatOne:
		return q.current, false
	case i+1 < len(order):
		return order[i+1], false
	case q.repeat == RepeatAll:
		return order[0], false
	case q.repeat == RepeatOne: // Manual at the last entry
		return q.current, false
	default:
		return order[0], true
	}
}

// settle restores the up-next invariant described on Queue after a change of
// the current entry or of either order. It reports whether display changed
// and whether any queue order or up-next block changed.
func (q *Queue) settle() (displayChanged, anyChanged bool) {
	before := len(q.upNext)
	q.upNext = slices.DeleteFunc(q.upNext, func(id EntryID) bool { return id == q.current })
	anyChanged = len(q.upNext) != before
	if len(q.upNext) == 0 {
		return false, anyChanged
	}
	q.display, displayChanged = settleOrder(q.display, q.current, q.upNext)
	anyChanged = anyChanged || displayChanged
	if q.shuffle {
		var shuffledChanged bool
		q.shuffled, shuffledChanged = settleOrder(q.shuffled, q.current, q.upNext)
		anyChanged = anyChanged || shuffledChanged
	}
	return displayChanged, anyChanged
}

// settleOrder returns order unchanged when block appears in it contiguously
// and after current, and otherwise moves block to directly after current.
func settleOrder(order []EntryID, current EntryID, block []EntryID) ([]EntryID, bool) {
	cur := slices.Index(order, current)
	start := slices.Index(order, block[0])
	if start > cur && start+len(block) <= len(order) && slices.Equal(order[start:start+len(block)], block) {
		return order, false
	}
	inBlock := make(map[EntryID]bool, len(block))
	for _, id := range block {
		inBlock[id] = true
	}
	rest := slices.DeleteFunc(slices.Clone(order), func(id EntryID) bool { return inBlock[id] })
	at := slices.Index(rest, current) + 1
	return slices.Concat(rest[:at], block, rest[at:]), true
}

func insertAfter(order []EntryID, anchor EntryID, ids []EntryID) []EntryID {
	return slices.Insert(order, slices.Index(order, anchor)+1, ids...)
}
