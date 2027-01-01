package player_test

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/legibet/attacca/internal/player"
)

func newQueue(seed uint64) *player.Queue {
	return player.New(rand.New(rand.NewPCG(seed, seed)))
}

// split turns "a b c" into a track list.
func split(s string) []string { return strings.Fields(s) }

// queueOf returns a queue holding tracks with the entry for current current.
func queueOf(tracks, current string) *player.Queue {
	q := newQueue(1)
	list := split(tracks)
	q.Replace(list, slices.Index(list, current))
	return q
}

// state describes a queue compactly: the displayed order with the current
// entry in brackets and up-next entries starred, then the play order after
// the current entry. For example "a [b] x* c | x c".
func state(q *player.Queue) string {
	var b strings.Builder
	cur, _ := q.Current()
	upNext := q.Snapshot().UpNext
	for i, r := range q.Rows() {
		if i > 0 {
			b.WriteByte(' ')
		}
		switch {
		case r.ID == cur.ID:
			fmt.Fprintf(&b, "[%s]", r.TrackID)
		case slices.Contains(upNext, r.ID):
			fmt.Fprintf(&b, "%s*", r.TrackID)
		default:
			b.WriteString(r.TrackID)
		}
	}
	b.WriteString(" |")
	for _, e := range q.Upcoming() {
		b.WriteString(" " + e.TrackID)
	}
	return b.String()
}

func current(q *player.Queue) string {
	e, _ := q.Current()
	return e.TrackID
}

func peek(q *player.Queue) string {
	e, ok := q.Peek()
	if !ok {
		return "-"
	}
	return e.TrackID
}

// entryID returns the ID of the entry for track, which must be unique.
func entryID(t *testing.T, q *player.Queue, track string) player.EntryID {
	t.Helper()
	id := entryIDOf(q, track)
	if id == 0 {
		t.Fatalf("no entry for %q in %s", track, state(q))
	}
	return id
}

func TestReplace(t *testing.T) {
	tests := []struct {
		name   string
		tracks string
		start  int
		want   string
	}{
		{"starts at the given track", "a b c", 1, "a [b] c | c"},
		{"start out of range selects the first", "a b c", 7, "[a] b c | b c"},
		{"negative start selects the first", "a b c", -1, "[a] b c | b c"},
		{"empty list empties the queue", "", 0, " |"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := queueOf("x y", "y")
			q.PlayNext(split("n"))
			q.Replace(split(tt.tracks), tt.start)
			if got := state(q); got != tt.want {
				t.Errorf("state = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestSameTrackTwiceHasTwoEntries(t *testing.T) {
	q := queueOf("a b", "a")
	q.Add(split("a"))
	rows := q.Rows()
	if rows[0].ID == rows[2].ID {
		t.Fatalf("both entries for a have ID %d", rows[0].ID)
	}
	q.Remove(rows[2].ID)
	if got, want := state(q), "[a] b | b"; got != want {
		t.Errorf("state = %q, want %q", got, want)
	}
}

func TestPlayNextAndAdd(t *testing.T) {
	tests := []struct {
		name string
		run  func(q *player.Queue)
		want string
	}{
		{
			"play next lands after the current entry",
			func(q *player.Queue) { q.PlayNext(split("x y")) },
			"a [b] x* y* c d | x y c d",
		},
		{
			"a second play next lands after the first",
			func(q *player.Queue) { q.PlayNext(split("x y")); q.PlayNext(split("z")) },
			"a [b] x* y* z* c d | x y z c d",
		},
		{
			"add appends at the end",
			func(q *player.Queue) { q.PlayNext(split("x")); q.Add(split("z")) },
			"a [b] x* c d z | x c d z",
		},
		{
			"advancing into the block shrinks it",
			func(q *player.Queue) { q.PlayNext(split("x y")); q.Advance(player.Auto) },
			"a b [x] y* c d | y c d",
		},
		{
			"the block empties as it plays",
			func(q *player.Queue) {
				q.PlayNext(split("x y"))
				q.Advance(player.Manual)
				q.Advance(player.Manual)
				q.PlayNext(split("z"))
			},
			"a b x [y] z* c d | z c d",
		},
		{
			"replace keeps nothing of the block",
			func(q *player.Queue) { q.PlayNext(split("x")); q.Replace(split("e f"), 0) },
			"[e] f | f",
		},
		{
			"previous then next returns to the block in order",
			func(q *player.Queue) {
				q.PlayNext(split("x y"))
				q.Previous()
				q.Advance(player.Manual)
			},
			"a [b] x* y* c d | x y c d",
		},
		{
			"jumping past the block moves it after the new current",
			func(q *player.Queue) { q.PlayNext(split("x y")); q.Jump(entryIDOf(q, "d")) },
			"a b c [d] x* y* | x y",
		},
		{
			"jumping into the block plays the rest of it next",
			func(q *player.Queue) { q.PlayNext(split("x y z")); q.Jump(entryIDOf(q, "y")) },
			"a b [y] x* z* c d | x z c d",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := queueOf("a b c d", "b")
			tt.run(q)
			if got := state(q); got != tt.want {
				t.Errorf("state = %q, want %q", got, tt.want)
			}
		})
	}
}

func entryIDOf(q *player.Queue, track string) player.EntryID {
	for _, r := range q.Rows() {
		if r.TrackID == track {
			return r.ID
		}
	}
	return 0
}

func TestAddToEmptyQueue(t *testing.T) {
	for _, add := range []func(*player.Queue, []string){(*player.Queue).Add, (*player.Queue).PlayNext} {
		q := newQueue(1)
		add(q, split("a b"))
		if got, want := state(q), "[a] b | b"; got != want {
			t.Errorf("state = %q, want %q", got, want)
		}
	}
}

func TestShuffle(t *testing.T) {
	tracks := split("a b c d e f g h i j")
	for seed := range uint64(20) {
		q := newQueue(seed)
		q.Replace(tracks, 4)
		display := state(q)

		q.SetShuffle(true)
		if got := current(q); got != "e" {
			t.Fatalf("seed %d: current = %q after shuffle on, want e", seed, got)
		}
		if got, want := strings.Split(state(q), " |")[0], strings.Split(display, " |")[0]; got != want {
			t.Fatalf("seed %d: displayed order changed: %q, want %q", seed, got, want)
		}
		upcoming := trackIDs(q.Upcoming())
		if want := slices.DeleteFunc(slices.Clone(tracks), func(s string) bool { return s == "e" }); !sameSet(upcoming, want) {
			t.Fatalf("seed %d: upcoming %v is not the other entries", seed, upcoming)
		}

		// Play through the shuffled order: every entry exactly once.
		played := []string{current(q)}
		for !q.Advance(player.Auto) {
			played = append(played, current(q))
		}
		if !sameSet(played, tracks) || len(played) != len(tracks) {
			t.Fatalf("seed %d: played %v", seed, played)
		}
		if current(q) != "e" {
			t.Fatalf("seed %d: after the end current = %q, want the first of the play order e", seed, current(q))
		}

		// Shuffle off continues from the current entry in displayed order.
		q.Advance(player.Manual)
		at := current(q)
		q.SetShuffle(false)
		i := slices.Index(tracks, at)
		if got, want := trackIDs(q.Upcoming()), tracks[i+1:]; !slices.Equal(got, want) {
			t.Fatalf("seed %d: upcoming after shuffle off = %v, want %v", seed, got, want)
		}
	}
}

func TestShuffleWithUpNext(t *testing.T) {
	for seed := range uint64(20) {
		q := newQueue(seed)
		q.Replace(split("a b c d e f"), 2)
		q.PlayNext(split("x y"))
		q.SetShuffle(true)
		if got := trackIDs(q.Upcoming())[:2]; !slices.Equal(got, split("x y")) {
			t.Fatalf("seed %d: after shuffle on upcoming starts %v, want x y", seed, got)
		}

		q.PlayNext(split("z"))
		q.Add(split("w"))
		up := trackIDs(q.Upcoming())
		if !slices.Equal(up[:3], split("x y z")) {
			t.Fatalf("seed %d: play next under shuffle: upcoming %v", seed, up)
		}
		if up[len(up)-1] != "w" {
			t.Fatalf("seed %d: add under shuffle did not append to the play order: %v", seed, up)
		}
		if got, want := strings.Split(state(q), " |")[0], "a b [c] x* y* z* d e f w"; got != want {
			t.Fatalf("seed %d: displayed = %q, want %q", seed, got, want)
		}

		q.Advance(player.Auto)
		if current(q) != "x" || !slices.Equal(trackIDs(q.Upcoming())[:2], split("y z")) {
			t.Fatalf("seed %d: after advance: %s", seed, state(q))
		}

		q.SetShuffle(false)
		if got, want := state(q), "a b c [x] y* z* d e f w | y z d e f w"; got != want {
			t.Fatalf("seed %d: after shuffle off = %q, want %q", seed, got, want)
		}
	}
}

func TestShuffleNewEntriesAppendedInRandomOrder(t *testing.T) {
	orders := map[string]bool{}
	for seed := range uint64(30) {
		q := newQueue(seed)
		q.Replace(split("a"), 0)
		q.SetShuffle(true)
		q.Add(split("b c d"))
		orders[strings.Join(trackIDs(q.Upcoming()), "")] = true
	}
	if len(orders) < 2 {
		t.Errorf("added entries always play in the same order: %v", orders)
	}
}

func TestAdvance(t *testing.T) {
	tests := []struct {
		repeat    player.Repeat
		trigger   player.Trigger
		current   string
		want      string
		wantEnded bool
	}{
		{player.RepeatOff, player.Auto, "b", "c", false},
		{player.RepeatOff, player.Auto, "c", "a", true},
		{player.RepeatOff, player.Manual, "b", "c", false},
		{player.RepeatOff, player.Manual, "c", "a", true},
		{player.RepeatAll, player.Auto, "b", "c", false},
		{player.RepeatAll, player.Auto, "c", "a", false},
		{player.RepeatAll, player.Manual, "c", "a", false},
		{player.RepeatOne, player.Auto, "b", "b", false},
		{player.RepeatOne, player.Auto, "c", "c", false},
		{player.RepeatOne, player.Manual, "b", "c", false},
		{player.RepeatOne, player.Manual, "c", "c", false},
	}
	for _, tt := range tests {
		name := fmt.Sprintf("%v %s from %s", tt.repeat, map[player.Trigger]string{player.Auto: "auto", player.Manual: "manual"}[tt.trigger], tt.current)
		t.Run(name, func(t *testing.T) {
			q := queueOf("a b c", tt.current)
			q.SetRepeat(tt.repeat)
			ended := q.Advance(tt.trigger)
			if current(q) != tt.want || ended != tt.wantEnded {
				t.Errorf("Advance: current %q ended %v, want %q %v", current(q), ended, tt.want, tt.wantEnded)
			}
		})
	}
}

func TestPeek(t *testing.T) {
	tests := []struct {
		repeat  player.Repeat
		current string
		want    string
	}{
		{player.RepeatOff, "a", "b"},
		{player.RepeatOff, "c", "-"},
		{player.RepeatAll, "c", "a"},
		{player.RepeatOne, "b", "b"},
	}
	for _, tt := range tests {
		q := queueOf("a b c", tt.current)
		q.SetRepeat(tt.repeat)
		if got := peek(q); got != tt.want {
			t.Errorf("%v from %s: Peek = %s, want %s", tt.repeat, tt.current, got, tt.want)
		}
	}
	if got := peek(newQueue(1)); got != "-" {
		t.Errorf("empty queue: Peek = %s", got)
	}
}

func TestPrevious(t *testing.T) {
	tests := []struct {
		repeat  player.Repeat
		current string
		want    string
	}{
		{player.RepeatOff, "b", "a"},
		{player.RepeatOff, "a", "a"},
		{player.RepeatAll, "a", "c"},
		{player.RepeatOne, "b", "a"},
		{player.RepeatOne, "a", "a"},
	}
	for _, tt := range tests {
		q := queueOf("a b c", tt.current)
		q.SetRepeat(tt.repeat)
		q.Previous()
		if got := current(q); got != tt.want {
			t.Errorf("%v from %s: current = %s, want %s", tt.repeat, tt.current, got, tt.want)
		}
	}
}

func TestPreviousUnderShuffleFollowsPlayOrder(t *testing.T) {
	q := newQueue(3)
	q.Replace(split("a b c d e"), 0)
	q.SetShuffle(true)
	q.Advance(player.Manual)
	second := current(q)
	q.Advance(player.Manual)
	q.Previous()
	if current(q) != second {
		t.Errorf("Previous went to %s, want %s", current(q), second)
	}
}

func TestRemove(t *testing.T) {
	tests := []struct {
		name    string
		current string
		upNext  string
		repeat  player.Repeat
		remove  string
		want    string
	}{
		{"another entry", "b", "", player.RepeatOff, "c", "a [b] d | d"},
		{"the current entry: the next one becomes current", "b", "", player.RepeatOff, "b", "a [c] d | d"},
		{"the last current entry wraps to the first", "d", "", player.RepeatOff, "d", "[a] b c | b c"},
		{"several including the current", "b", "", player.RepeatOff, "b c", "a [d] | "},
		{"the current entry before the block", "b", "x y", player.RepeatOff, "b", "a [x] y* c d | y c d"},
		{"an up-next entry", "b", "x y", player.RepeatOff, "x", "a [b] y* c d | y c d"},
		{"every entry", "b", "x", player.RepeatOff, "a b c d x", " |"},
		{"unknown entries", "b", "", player.RepeatOff, "", "a [b] c d | c d"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := queueOf("a b c d", tt.current)
			if tt.upNext != "" {
				q.PlayNext(split(tt.upNext))
			}
			q.SetRepeat(tt.repeat)
			ids := []player.EntryID{999}
			for _, track := range split(tt.remove) {
				ids = append(ids, entryID(t, q, track))
			}
			q.Remove(ids...)
			if got := strings.TrimRight(state(q), " "); got != strings.TrimRight(tt.want, " ") {
				t.Errorf("state = %q, want %q", got, tt.want)
			}
			if _, ok := q.Current(); ok != (q.Len() > 0) {
				t.Errorf("Current ok = %v with %d entries", ok, q.Len())
			}
		})
	}
}

func TestMove(t *testing.T) {
	tests := []struct {
		name  string
		move  string
		to    int
		want  string
		after func(q *player.Queue) string
	}{
		{"reorders the displayed and play order", "d", 0, "d a [b] x* y* c | x y c", nil},
		{"clamps the target", "a", 99, "[b] x* y* c d a | x y c d a", nil},
		{"into the block joins it", "d", 3, "a [b] x* d* y* c | x d y c", nil},
		{"directly after the current entry joins the block", "c", 2, "a [b] c* x* y* d | c x y d", nil},
		{"out of the block leaves it", "x", 0, "x a [b] y* c d | y c d", nil},
		{"within the block reorders it", "y", 2, "a [b] y* x* c d | y x c d", nil},
		{"the current entry keeps the block after it", "b", 5, "a c d [b] x* y* | x y", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := queueOf("a b c d", "b")
			q.PlayNext(split("x y"))
			q.Move(entryID(t, q, tt.move), tt.to)
			if got := state(q); got != tt.want {
				t.Errorf("state = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestMoveUnderShuffleKeepsPlayOrder(t *testing.T) {
	q := newQueue(5)
	q.Replace(split("a b c d e f"), 0)
	q.SetShuffle(true)
	before := trackIDs(q.Upcoming())
	q.Move(entryID(t, q, before[2]), 0)
	q.Move(entryID(t, q, before[4]), 3)
	if got := trackIDs(q.Upcoming()); !slices.Equal(got, before) {
		t.Errorf("upcoming = %v, want %v", got, before)
	}
}

func TestJump(t *testing.T) {
	q := queueOf("a b c d", "a")
	q.Jump(entryID(t, q, "c"))
	if got, want := state(q), "a b [c] d | d"; got != want {
		t.Errorf("state = %q, want %q", got, want)
	}
	q.Jump(12345)
	if got := current(q); got != "c" {
		t.Errorf("unknown entry changed current to %s", got)
	}
}

func TestClearKeepsModes(t *testing.T) {
	q := queueOf("a b", "a")
	q.SetShuffle(true)
	q.SetRepeat(player.RepeatAll)
	q.Clear()
	if q.Len() != 0 || !q.Shuffle() || q.Repeat() != player.RepeatAll {
		t.Errorf("after Clear: len %d shuffle %v repeat %v", q.Len(), q.Shuffle(), q.Repeat())
	}
	if q.Advance(player.Auto) != true {
		t.Error("Advance on an empty queue did not report the end")
	}
	q.Add(split("c d"))
	if got := current(q); got != "c" {
		t.Errorf("after Add to the cleared queue current = %q", got)
	}
}

func TestRepeatCycle(t *testing.T) {
	r := player.RepeatOff
	var seen []player.Repeat
	for range 3 {
		r = r.Cycle()
		seen = append(seen, r)
	}
	if want := []player.Repeat{player.RepeatAll, player.RepeatOne, player.RepeatOff}; !slices.Equal(seen, want) {
		t.Errorf("cycle = %v, want %v", seen, want)
	}
}

func TestSnapshotJSONRoundTrip(t *testing.T) {
	q := newQueue(9)
	q.Replace(split("a b c d e"), 1)
	q.SetShuffle(true)
	q.PlayNext(split("x y"))
	q.SetRepeat(player.RepeatOne)

	data, err := json.Marshal(q.Snapshot())
	if err != nil {
		t.Fatal(err)
	}
	var s player.Snapshot
	if err := json.Unmarshal(data, &s); err != nil {
		t.Fatal(err)
	}
	r := newQueue(10)
	if err := r.Restore(s); err != nil {
		t.Fatal(err)
	}
	assertSameObservable(t, q, r)

	// New entries do not reuse restored IDs.
	r.Add(split("z"))
	ids := map[player.EntryID]bool{}
	for _, row := range r.Rows() {
		if ids[row.ID] {
			t.Fatalf("duplicate entry ID %d after restore and add", row.ID)
		}
		ids[row.ID] = true
	}
}

func TestRestoreRejectsCorruptSnapshots(t *testing.T) {
	valid := func() player.Snapshot {
		q := queueOf("a b c", "b")
		q.SetShuffle(true)
		q.PlayNext(split("x"))
		return q.Snapshot()
	}
	tests := []struct {
		name   string
		modify func(s *player.Snapshot)
	}{
		{"invalid repeat", func(s *player.Snapshot) { s.Repeat = 7 }},
		{"duplicate entry", func(s *player.Snapshot) { s.Entries[1].ID = s.Entries[0].ID }},
		{"zero entry ID", func(s *player.Snapshot) { s.Entries[0].ID = 0 }},
		{"empty track", func(s *player.Snapshot) { s.Entries[0].TrackID = "" }},
		{"current missing", func(s *player.Snapshot) { s.Current = 999 }},
		{"play order short", func(s *player.Snapshot) { s.PlayOrder = s.PlayOrder[1:] }},
		{"play order with stranger", func(s *player.Snapshot) { s.PlayOrder[0] = 999 }},
		{"play order without shuffle", func(s *player.Snapshot) { s.Shuffle = false }},
		{"up next is current", func(s *player.Snapshot) { s.UpNext = []player.EntryID{s.Current} }},
		{"up next missing", func(s *player.Snapshot) { s.UpNext = []player.EntryID{999} }},
		{"empty with current", func(s *player.Snapshot) { s.Entries = nil; s.PlayOrder = nil; s.UpNext = nil }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := valid()
			tt.modify(&s)
			q := queueOf("p q", "q")
			if err := q.Restore(s); err == nil {
				t.Fatal("Restore accepted a corrupt snapshot")
			}
			if q.Len() != 0 || q.Shuffle() || q.Repeat() != player.RepeatOff {
				t.Errorf("queue not empty after failed restore: %s", state(q))
			}
			if _, ok := q.Current(); ok {
				t.Error("current entry after failed restore")
			}
		})
	}

	var s player.Snapshot
	if err := json.Unmarshal([]byte(`{"repeat":"sometimes"}`), &s); err == nil {
		t.Error("unknown repeat mode decoded without error")
	}
}

// TestRandomOperations applies random operation sequences and checks after each
// step that the queue is consistent, that Peek agrees with the next automatic
// advance, and that a snapshot restores the same observable state.
func TestRandomOperations(t *testing.T) {
	for seed := range uint64(300) {
		rng := rand.New(rand.NewPCG(seed, 99))
		q := newQueue(seed)
		var log []string
		track := 0
		newTracks := func() []string {
			n := rng.IntN(3) + 1
			out := make([]string, n)
			for i := range out {
				track++
				out[i] = fmt.Sprintf("t%d", track%7) // repeats tracks on purpose
			}
			return out
		}
		randomEntry := func() player.EntryID {
			rows := q.Rows()
			if len(rows) == 0 || rng.IntN(10) == 0 {
				return 12345
			}
			return rows[rng.IntN(len(rows))].ID
		}
		ops := []func() string{
			func() string { tr := newTracks(); q.Replace(tr, rng.IntN(len(tr)+1)); return "replace" },
			func() string { q.PlayNext(newTracks()); return "playnext" },
			func() string { q.PlayNext(newTracks()); return "playnext" },
			func() string { q.Add(newTracks()); return "add" },
			func() string { on := rng.IntN(2) == 0; q.SetShuffle(on); return fmt.Sprint("shuffle ", on) },
			func() string { r := player.Repeat(rng.IntN(3)); q.SetRepeat(r); return "repeat " + r.String() },
			func() string { q.Advance(player.Auto); return "auto" },
			func() string { q.Advance(player.Manual); return "next" },
			func() string { q.Advance(player.Manual); return "next" },
			func() string { q.Previous(); return "previous" },
			func() string { id := randomEntry(); q.Jump(id); return fmt.Sprint("jump ", id) },
			func() string { id := randomEntry(); q.Remove(id); return fmt.Sprint("remove ", id) },
			func() string {
				id, to := randomEntry(), rng.IntN(q.Len()+2)-1
				q.Move(id, to)
				return fmt.Sprint("move ", id, " ", to)
			},
			func() string {
				if rng.IntN(8) == 0 {
					q.Clear()
					return "clear"
				}
				return "noop"
			},
		}
		for step := range 60 {
			log = append(log, ops[rng.IntN(len(ops))]())
			fail := func(format string, args ...any) {
				t.Helper()
				t.Fatalf("seed %d step %d after %v: %s\nstate %s", seed, step, log, fmt.Sprintf(format, args...), state(q))
			}
			checkInvariants(q, fail)

			// Peek agrees with what an automatic advance makes current.
			want, ok := q.Peek()
			clone := restored(t, q)
			ended := clone.Advance(player.Auto)
			got, _ := clone.Current()
			if ok && (ended || got != want) {
				fail("Peek = %v, Advance(Auto) made %v current (ended %v)", want, got, ended)
			}
			if !ok && !ended {
				fail("Peek reported the end, Advance(Auto) made %v current", got)
			}

			assertSameObservable(t, q, restored(t, q))
		}
	}
}

func checkInvariants(q *player.Queue, fail func(string, ...any)) {
	rows := q.Rows()
	cur, ok := q.Current()
	if ok != (len(rows) > 0) {
		fail("Current ok = %v with %d entries", ok, len(rows))
	}
	ids := map[player.EntryID]bool{}
	currents := 0
	var display []player.EntryID
	for _, r := range rows {
		if ids[r.ID] {
			fail("duplicate entry %d", r.ID)
		}
		ids[r.ID] = true
		display = append(display, r.ID)
		if ok && r.ID == cur.ID {
			currents++
			if r != cur {
				fail("row matching current ID is %v, Current is %v", r, cur)
			}
		}
	}
	if ok && currents != 1 {
		fail("%d rows match current entry %v", currents, cur)
	}

	// The play order is the displayed order without shuffle, and a
	// permutation of it with shuffle. Upcoming follows it from the current
	// entry, wrapping with repeat all.
	s := q.Snapshot()
	play := display
	if q.Shuffle() {
		play = s.PlayOrder
	}
	if !sameSet(play, display) || len(play) != len(display) {
		fail("play order %v is not a permutation of %v", play, display)
	}
	if ok {
		upcoming := append([]player.EntryID{cur.ID}, entryIDs(upcomingAll(q))...)
		if !slices.Equal(upcoming, rotateTo(play, cur.ID)) {
			fail("upcoming %v does not follow the play order %v", upcoming, play)
		}
	}

	// The block is contiguous and ahead of the current entry in both orders,
	// in the same order.
	if block := s.UpNext; len(block) > 0 {
		if slices.Contains(block, cur.ID) {
			fail("current entry is in the block")
		}
		for _, order := range [][]player.EntryID{display, play} {
			start := slices.Index(order, block[0])
			if start <= slices.Index(order, cur.ID) || start+len(block) > len(order) ||
				!slices.Equal(order[start:start+len(block)], block) {
				fail("block %v not contiguous after current in %v", block, order)
			}
		}
	}
}

// upcomingAll returns Upcoming as if repeat were all.
func upcomingAll(q *player.Queue) []player.Entry {
	r := q.Repeat()
	q.SetRepeat(player.RepeatAll)
	defer q.SetRepeat(r)
	return q.Upcoming()
}

func rotateTo(ids []player.EntryID, first player.EntryID) []player.EntryID {
	i := slices.Index(ids, first)
	if i < 0 {
		return nil
	}
	return slices.Concat(ids[i:], ids[:i])
}

func restored(t *testing.T, q *player.Queue) *player.Queue {
	t.Helper()
	r := newQueue(77)
	if err := r.Restore(q.Snapshot()); err != nil {
		t.Fatalf("restore of a valid snapshot: %v\nsnapshot %+v", err, q.Snapshot())
	}
	return r
}

func assertSameObservable(t *testing.T, a, b *player.Queue) {
	t.Helper()
	ac, aok := a.Current()
	bc, bok := b.Current()
	ap, apok := a.Peek()
	bp, bpok := b.Peek()
	switch {
	case !slices.Equal(a.Rows(), b.Rows()):
		t.Fatalf("rows differ: %v vs %v", a.Rows(), b.Rows())
	case !slices.Equal(a.Upcoming(), b.Upcoming()):
		t.Fatalf("upcoming differs: %v vs %v", a.Upcoming(), b.Upcoming())
	case ac != bc || aok != bok:
		t.Fatalf("current differs: %v vs %v", ac, bc)
	case ap != bp || apok != bpok:
		t.Fatalf("peek differs: %v vs %v", ap, bp)
	case a.Shuffle() != b.Shuffle() || a.Repeat() != b.Repeat():
		t.Fatalf("modes differ")
	}
	as, _ := json.Marshal(a.Snapshot())
	bs, _ := json.Marshal(b.Snapshot())
	if string(as) != string(bs) {
		t.Fatalf("snapshots differ:\n%s\n%s", as, bs)
	}
}

func trackIDs(entries []player.Entry) []string {
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.TrackID
	}
	return out
}

func entryIDs(entries []player.Entry) []player.EntryID {
	out := make([]player.EntryID, len(entries))
	for i, e := range entries {
		out[i] = e.ID
	}
	return out
}

func sameSet[T comparable](a, b []T) bool {
	count := map[T]int{}
	for _, x := range a {
		count[x]++
	}
	for _, x := range b {
		count[x]--
	}
	for _, n := range count {
		if n != 0 {
			return false
		}
	}
	return true
}
