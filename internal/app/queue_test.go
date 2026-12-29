package app

import (
	"fmt"
	"slices"
	"strconv"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/legibet/attacca/internal/library"
	"github.com/legibet/attacca/internal/navidrome"
	"github.com/legibet/attacca/internal/player"
)

func init() {
	addFrames(
		// The widest sidebar beside the queue, where the top bar gives way.
		frameScreen{name: "sidebar-320-queue", width: windowWidth, height: windowHeight,
			setup: withSidebar(sidebarMaxWidth, queueScreen(snapshotAlbum{}, mixedQueue)), act: typeFilter("beethoven")},
		frameScreen{name: "sidebar-320-queue-min", width: windowMinWidth, height: windowMinHeight,
			setup: withSidebar(sidebarMaxWidth, queueScreen(snapshotAlbum{}, mixedQueue))},

		// The queue panel over the concerto's page: two works of several
		// movements, a nocturne in one track and a track without a work, the
		// current entry in the middle.
		frameScreen{name: "queue", width: windowWidth, height: windowHeight, setup: queueScreen(albumConcerto, mixedQueue)},
		// The same with the concerto's last movement under the pointer, which
		// shows its remove button.
		frameScreen{name: "queue-hover", width: windowWidth, height: windowHeight, setup: queueScreen(albumConcerto, mixedQueue),
			act: func(t *testing.T, a *testApp, tt *ui.Tester) {
				label := "Remove " + albumConcerto.find(t, a.lib.Peek()).Tracks[5].Movement
				r, ok := tt.Find(label)
				if !ok {
					t.Fatalf("no %q in view", label)
				}
				tt.MoveTo(ui.Point{X: r.X - queueWidth/2, Y: r.Y + r.H/2})
			}},
		// The same playing the nocturne, whose mark falls on its cover.
		frameScreen{name: "queue-single", width: windowWidth, height: windowHeight,
			setup: queueScreen(albumConcerto, func(t *testing.T, lib *library.Library) ([]*library.Track, int) {
				q, _ := mixedQueue(t, lib)
				return q, 3
			})},
		// The box set's 155 tracks, opened at the current entry far down.
		frameScreen{name: "queue-long", width: windowWidth, height: windowHeight,
			setup: queueScreen(albumBox, func(t *testing.T, lib *library.Library) ([]*library.Track, int) {
				return albumBox.find(t, lib).Tracks, 80
			})},
		// The work with the longest name and movements in the library, then
		// the Schumann fantasy's long movement titles.
		frameScreen{name: "queue-titles", width: windowWidth, height: windowHeight,
			setup: queueScreen(albumWanderer, func(t *testing.T, lib *library.Library) ([]*library.Track, int) {
				al, i := longestTrack(lib)
				g := workGroup(al.Tracks[i])
				return append(slices.Clone(g.Tracks), albumWanderer.find(t, lib).Tracks[4:]...), len(g.Tracks) + 1
			})},
		// The keys moved the selection to the entry after the current one.
		frameScreen{name: "queue-keys", width: windowWidth, height: windowHeight, setup: queueScreen(albumConcerto, mixedQueue),
			act: func(t *testing.T, a *testApp, tt *ui.Tester) {
				tt.MoveTo(ui.Point{X: 1, Y: 1})
				tabTo(t, tt, "Queue entries")
				press(tt, ui.KeyDown)
			}},
		frameScreen{name: "queue-empty", width: windowWidth, height: windowHeight, setup: queueScreen(albumConcerto, nil)},
		frameScreen{name: "queue-albums-min", width: windowMinWidth, height: windowMinHeight, setup: queueScreen(snapshotAlbum{}, mixedQueue)},
		frameScreen{name: "queue-album-min", width: windowMinWidth, height: windowMinHeight, setup: queueScreen(albumConcerto, mixedQueue)},
	)
}

// queueScreen is the window with the queue panel open beside the page of
// the snapshot's album s, or the album grid for a zero s, and the queue
// that tracks returns, playing its entry at the index returned. A nil
// tracks leaves the queue empty.
func queueScreen(s snapshotAlbum, tracks func(t *testing.T, lib *library.Library) ([]*library.Track, int)) func(t *testing.T) (*testApp, func()) {
	return func(t *testing.T) (*testApp, func()) {
		a := newLibraryTestApp(t)
		lib := a.lib.Peek()
		a.nav.Replace("/albums")
		if s != (snapshotAlbum{}) {
			a.nav.Replace("/album/" + s.find(t, lib).ID)
		}
		if tracks != nil {
			a.setState(queueState(tracks(t, lib)))
		}
		a.toggleQueue()
		return a, withTrafficLights(a.view)
	}
}

// mixedQueue is the concerto's first work, a nocturne in one track, a
// track without a work and the concerto's second work, playing the
// second work's middle movement.
func mixedQueue(t *testing.T, lib *library.Library) ([]*library.Track, int) {
	concerto := albumConcerto.find(t, lib)
	nocturne := albumNocturne.find(t, lib).Tracks[1]
	// Every track of the snapshot has a work: a lyric piece stands for
	// one without, showing its full title as such a track does.
	noWork := albumRecital.find(t, lib).Tracks[0]
	noWork.Work, noWork.Movement = "", noWork.Title
	q := append(slices.Clone(concerto.Tracks[:3]), nocturne, noWork)
	return append(q, concerto.Tracks[3:]...), 6
}

// queueApp returns an app showing worksLibrary with the queue panel open
// on a queue of the tracks ids, playing the first, and the window.
func queueApp(t *testing.T, ids ...string) (*testApp, *ui.Tester) {
	t.Helper()
	a := newTestApp(t)
	a.libState.Set(libraryState{configured: true})
	a.setLibrary(worksLibrary())
	a.player.Play(ids, 0)
	a.waitState(t, func(s player.State) bool { return len(s.Rows) == len(ids) })
	tt := a.window(t)
	a.settle(tt)
	if err := tt.Click("Queue"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	return a, tt
}

// rowAt returns the middle of the row of the queue showing text.
func rowAt(t *testing.T, tt *ui.Tester, text string) ui.Point {
	t.Helper()
	tt.Frame()
	r, ok := tt.Find(text)
	if !ok {
		t.Fatalf("no row %q in the queue", text)
	}
	return r.Center()
}

// count returns how many texts of tt read str.
func count(tt *ui.Tester, str string) int {
	n := 0
	for _, text := range tt.Texts() {
		if text == str {
			n++
		}
	}
	return n
}

// Consecutive entries of one work on one album stand under one heading;
// another work, or the same work from another album, starts a new one.
func TestQueueHeadings(t *testing.T) {
	_, tt := queueApp(t, "a-1", "a-2", "a-3", "a-4", "a-5", "b-1", "b-2", "a-6", "a-1")
	// The player bar names the current track's work as well.
	if n := count(tt, "Sonata") - 1; n != 3 {
		t.Errorf("%d Sonata headings, want 3: album a's run, album b's, and a's again after the prelude", n)
	}
	if n := count(tt, "Quartet"); n != 1 {
		t.Errorf("%d Quartet headings, want 1", n)
	}
	if !tt.HasText("Prelude") {
		t.Error("the track without a work does not show its title")
	}
}

// The panel opens with the current entry in view, and follows it to the
// middle as it changes while the pointer is elsewhere.
func TestQueueFollowsCurrent(t *testing.T) {
	a := newLibraryTestApp(t)
	tracks := albumBox.find(t, a.lib.Peek()).Tracks
	a.setState(queueState(tracks, 80))
	tt := a.window(t)
	a.toggleQueue()
	a.settleCovers(t, tt)
	inView := func(i int) bool {
		r, ok := tt.Find("Remove " + tracks[i].Movement)
		return ok && r.Y > topBarHeight && r.Y+r.H < windowHeight-playerBarHeight
	}
	if !inView(80) {
		t.Error("the panel does not open at the current entry")
	}
	a.setState(queueState(tracks, 140))
	a.settle(tt)
	if !inView(140) {
		t.Error("the panel does not follow the current entry")
	}
}

// A change of the current entry, or of the state beyond the queue, makes
// no row anew.
func TestQueueRowsStayAsCurrentChanges(t *testing.T) {
	a := newTestApp(t)
	a.setLibrary(worksLibrary())
	ids := []string{"a-1", "a-2", "a-3", "a-4", "a-5", "a-6", "b-1", "b-2"}
	lib := a.lib.Peek()
	var tracks []*library.Track
	for _, id := range ids {
		tracks = append(tracks, lib.Track(id))
	}
	a.setState(queueState(tracks, 0))
	a.queue.open.Set(true)
	tt := a.tester(t, a.queuePanel, queueWidth, windowHeight, ui.TesterOptions{})
	a.settle(tt)
	for _, i := range []int{1, 5, 6} {
		stats := tt.Stats()
		a.setState(queueState(tracks, i))
		tt.Frame()
		if made := tt.Stats().Made - stats.Made; made != 0 {
			t.Errorf("playing %s made %d nodes", ids[i], made)
		}
	}
}

// A double click on a row plays its entry.
func TestQueueDoubleClickJumps(t *testing.T) {
	a, tt := queueApp(t, "a-1", "a-2", "a-3")
	p := rowAt(t, tt, "III. Rondo")
	tt.ClickAt(p)
	tt.ClickCount(p, 2)
	a.waitState(t, func(s player.State) bool { return s.Current.TrackID == "a-3" })
}

// The remove button of a row takes its entry out of the queue, and the
// panel follows.
func TestQueueRemove(t *testing.T) {
	a, tt := queueApp(t, "a-1", "a-2", "a-3")
	rowAt(t, tt, "II. Adagio")
	if err := tt.Click("Remove II. Adagio"); err != nil {
		t.Fatal(err)
	}
	a.waitState(t, func(s player.State) bool { return len(s.Rows) == 2 })
	if got := a.queuedTracks(); !slices.Equal(got, []string{"a-1", "a-3"}) {
		t.Errorf("queue %v after removing a-2", got)
	}
	if tt.HasText("II. Adagio") {
		t.Error("the panel still shows the entry removed")
	}
}

// A row dragged to another place moves its entry there, down or up.
func TestQueueDragMoves(t *testing.T) {
	a, tt := queueApp(t, "a-1", "a-2", "a-3", "a-4", "a-5")
	drag := func(from, onto string, below bool) {
		t.Helper()
		p := rowAt(t, tt, from)
		r, _ := tt.Find(onto)
		toY := r.Y + 1
		if below {
			toY = r.Y + r.H - 1
		}
		tt.Press(p, 0)
		for k := float32(1); k <= 4; k++ {
			tt.MoveTo(ui.Point{X: p.X, Y: p.Y + (toY-p.Y)*k/4})
		}
		tt.Release(ui.Point{X: p.X, Y: toY})
	}
	// I. Allegro below II. Adagio's middle: after it.
	drag("I. Allegro", "II. Adagio", true)
	a.waitState(t, func(s player.State) bool { return s.Rows[0].TrackID == "a-2" })
	if got := a.queuedTracks(); !slices.Equal(got, []string{"a-2", "a-1", "a-3", "a-4", "a-5"}) {
		t.Fatalf("queue %v after dragging a-1 below a-2", got)
	}
	// II. Presto above III. Rondo's middle: before it.
	drag("II. Presto", "III. Rondo", false)
	a.waitState(t, func(s player.State) bool { return s.Rows[2].TrackID == "a-5" })
	if got := a.queuedTracks(); !slices.Equal(got, []string{"a-2", "a-1", "a-5", "a-3", "a-4"}) {
		t.Errorf("queue %v after dragging a-5 above a-3", got)
	}
}

// Clear empties the queue, and the panel says so.
func TestQueueClear(t *testing.T) {
	a, tt := queueApp(t, "a-1", "a-2")
	if err := tt.Click("Clear"); err != nil {
		t.Fatal(err)
	}
	a.waitState(t, func(s player.State) bool { return len(s.Rows) == 0 })
	if tt.HasText("I. Allegro") || !tt.HasText("The queue is empty") {
		t.Error("the panel does not show the queue emptied")
	}
}

// The queue's entries are one stop of Tab: entering selects the current
// entry, Up and Down move the selection, Return plays the entry selected,
// and Delete removes it, the selection moving to the next.
func TestQueueKeyboard(t *testing.T) {
	a, tt := queueApp(t, "a-1", "a-2", "a-3", "a-4")
	tabTo(t, tt, "Queue entries")
	press(tt, ui.KeyDown, ui.KeyDown, ui.KeyEnter)
	a.waitState(t, func(s player.State) bool { return s.Current.TrackID == "a-3" })

	press(tt, ui.KeyUp, ui.KeyDelete)
	a.waitState(t, func(s player.State) bool { return len(s.Rows) == 3 })
	if got := a.queuedTracks(); !slices.Equal(got, []string{"a-1", "a-3", "a-4"}) {
		t.Fatalf("queue %v after Delete on a-2", got)
	}
	press(tt, ui.KeyDown, ui.KeyEnter)
	a.waitState(t, func(s player.State) bool { return s.Current.TrackID == "a-4" })

	press(tt, ui.KeyHome, ui.KeyEnter)
	a.waitState(t, func(s player.State) bool { return s.Current.TrackID == "a-1" })
}

// A press of the pointer in the list hides the keys' selection: after a
// click on an entry, Delete and Return act on none, and End as the first
// key after it selects the last entry at once.
func TestQueuePressClearsSelection(t *testing.T) {
	a, tt := queueApp(t, "a-1", "a-2", "a-3", "a-4")
	tt.ClickAt(rowAt(t, tt, "II. Adagio"))
	press(tt, ui.KeyDown, ui.KeyDown) // the selection shows at a-1, then moves to a-2
	if !anySelected(tt) {
		t.Fatal("Down shows no selection")
	}
	tt.ClickAt(rowAt(t, tt, "III. Rondo"))
	if anySelected(tt) {
		t.Error("the selection shows after a click")
	}
	press(tt, ui.KeyDelete, ui.KeyEnter)
	a.flush(t)
	if got := a.queuedTracks(); !slices.Equal(got, []string{"a-1", "a-2", "a-3", "a-4"}) || a.play.current.Peek().TrackID != "a-1" {
		t.Errorf("after a click, Delete and Return left queue %v playing %s", got, a.play.current.Peek().TrackID)
	}
	press(tt, ui.KeyEnd, ui.KeyEnter)
	a.waitState(t, func(s player.State) bool { return s.Current.TrackID == "a-4" })
}

// anySelected reports whether a row of the window shows the selection.
func anySelected(tt *ui.Tester) bool {
	for _, n := range tt.AccessAll() {
		if n.Selected {
			return true
		}
	}
	return false
}

// A queue entry's menu shows its album and removes it from the queue.
func TestQueueMenu(t *testing.T) {
	a, tt := menuApp(t, "/albums")
	a.player.Add([]string{"al1-0", "al2-5"})
	a.flush(t)
	a.toggleQueue()
	a.settle(tt)
	choose(t, tt, "Notturno", "Show Album")
	if got := a.nav.Path(); got != "/album/al2" {
		t.Errorf("Show Album opened %q", got)
	}
	choose(t, tt, "Remove Notturno", "Remove from Queue")
	a.waitState(t, func(s player.State) bool { return len(s.Rows) == 1 })
	if got := a.queuedTracks(); !slices.Equal(got, []string{"al1-0"}) {
		t.Errorf("queue %v after removing Notturno", got)
	}
}

// Advancing tracks updates a.play.current without invalidating a.play.rows
// (or recomputing queueItems), while structural queue edits do invalidate it.
func TestQueueAdvanceReusesRows(t *testing.T) {
	a, tt := queueApp(t, "a-1", "a-2", "a-3", "a-4")
	var builds int
	items := ui.NewMemoFunc(func() []queueItem {
		builds++
		return queueItems(a.lib.Get(), a.play.rows.Get())
	}, slices.Equal)
	if len(items.Get()) != 4 || builds != 1 {
		t.Fatalf("initial items=%d builds=%d, want 4 and 1", len(items.Get()), builds)
	}

	a.player.Next()
	a.waitState(t, func(s player.State) bool { return s.Current.TrackID == "a-2" })
	a.settle(tt)
	_ = items.Get()
	if got := a.play.current.Peek().TrackID; got != "a-2" {
		t.Fatalf("current = %q, want a-2", got)
	}
	if builds != 1 {
		t.Errorf("queueItems recomputed on Next: builds = %d, want 1", builds)
	}

	a.player.Next()
	a.waitState(t, func(s player.State) bool { return s.Current.TrackID == "a-3" })
	a.settle(tt)
	_ = items.Get()
	if builds != 1 {
		t.Errorf("queueItems recomputed on second Next: builds = %d, want 1", builds)
	}

	// Structural edit (Remove) must recompute queueItems.
	a.player.Remove(a.play.state.Peek().Rows[3].ID)
	a.waitState(t, func(s player.State) bool { return len(s.Rows) == 3 })
	a.settle(tt)
	if got := len(items.Get()); got != 3 || builds != 2 {
		t.Errorf("after Remove: items=%d builds=%d, want 3 and 2", got, builds)
	}
	if got := tt.Untracked(); len(got) > 0 {
		t.Errorf("untracked signal reads: %v", got)
	}
	if got := tt.StaticEffects(); len(got) > 0 {
		t.Errorf("static effects: %v", got)
	}
}

func BenchmarkQueueItemsBoxSet(b *testing.B) {
	for _, n := range []int{100, 300, 500} {
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			albums := []navidrome.Album{{
				ID:   "box",
				Name: "Complete Works Box Set",
				Participants: navidrome.Participants{
					"albumartist": {{ID: "ar1", Name: "Orchestra"}},
				},
			}}
			songs := make([]navidrome.Song, n)
			rows := make([]player.Row, n)
			for i := range n {
				work := fmt.Sprintf("Symphony No. %d", i/4+1)
				mvmt := fmt.Sprintf("Movement %d", i%4+1)
				id := fmt.Sprintf("box-%04d", i+1)
				songs[i] = navidrome.Song{
					ID:          id,
					AlbumID:     "box",
					Title:       work + ": " + mvmt,
					DiscNumber:  i/20 + 1,
					TrackNumber: i%20 + 1,
					Duration:    300,
					Suffix:      "flac",
					Tags:        navidrome.Tags{"work": {work}},
					Participants: navidrome.Participants{
						"composer": {{ID: "c1", Name: "Joseph Haydn"}},
					},
				}
				rows[i] = player.Row{
					ID:      player.EntryID(i + 1),
					TrackID: id,
					Current: i == 0,
				}
			}
			lib := library.New(albums, songs, nil)

			b.ReportAllocs()
			b.ResetTimer()
			var sink []queueItem
			for b.Loop() {
				sink = queueItems(lib, rows)
			}
			if len(sink) != n {
				b.Fatalf("len(queueItems) = %d, want %d", len(sink), n)
			}
		})
	}
}
