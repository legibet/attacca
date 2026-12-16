package app

import (
	"bytes"
	"context"
	"errors"
	"image"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/legibet/attacca/internal/library"
	"github.com/legibet/attacca/internal/navidrome"
	"github.com/legibet/attacca/internal/player"
)

func init() {
	addFrames(
		frameScreen{name: "album-wanderer", width: windowWidth, height: windowHeight, setup: albumScreen(albumWanderer)},
		frameScreen{name: "album-wanderer-stacked", width: windowMinWidth, height: windowMinHeight, setup: albumScreen(albumWanderer)},
		frameScreen{name: "album-concerto", width: windowWidth, height: windowHeight, setup: albumScreen(albumConcerto)},
		frameScreen{name: "album-concerto-wide", width: 1728, height: 1000, setup: albumScreen(albumConcerto)},
		frameScreen{name: "album-box", width: windowWidth, height: windowHeight, setup: albumScreen(albumBox)},
		frameScreen{name: "album-box-middle", width: windowWidth, height: windowHeight, setup: albumScreen(albumBox), act: scrollBy(4000)},
		frameScreen{name: "album-cjk", width: windowWidth, height: windowHeight, setup: albumScreen(albumCJK)},
		frameScreen{name: "album-recital", width: windowWidth, height: windowHeight, setup: albumScreen(albumRecital)},
		frameScreen{name: "album-nocturnes", width: windowWidth, height: windowHeight, setup: albumScreen(albumNocturne)},
		frameScreen{name: "album-undated", width: windowWidth, height: windowHeight, setup: albumScreen(albumUndated)},
		frameScreen{name: "album-mahler", width: windowWidth, height: windowHeight, setup: albumScreen(albumMahler)},
		frameScreen{name: "album-goldberg", width: windowWidth, height: windowHeight, setup: albumScreen(albumGoldberg)},
		frameScreen{name: "album-goldberg-disc", width: windowWidth, height: windowHeight, setup: albumScreen(albumGoldberg), act: scrollBy(700)},
		// The concerto with its second movement playing.
		frameScreen{name: "album-playing", width: windowWidth, height: windowHeight, setup: albumScreen(albumConcerto),
			act: func(t *testing.T, a *testApp, tt *ui.Tester) {
				a.setState(queueState(albumConcerto.find(t, a.lib.Peek()).Tracks, 1))
			}},
		// The concerto's third movement under the pointer.
		frameScreen{name: "album-hover", width: windowWidth, height: windowHeight, setup: albumScreen(albumConcerto),
			act: func(t *testing.T, a *testApp, tt *ui.Tester) {
				pointAt(t, tt, albumConcerto.find(t, a.lib.Peek()).Tracks[2].Movement)
			}},
		// The concerto's conductor under the pointer.
		frameScreen{name: "album-link", width: windowWidth, height: windowHeight, setup: albumScreen(albumConcerto),
			act: func(t *testing.T, a *testApp, tt *ui.Tester) {
				pointAt(t, tt, albumConcerto.find(t, a.lib.Peek()).Credits[1].Name)
			}},
		// The album a favorite.
		frameScreen{name: "album-favorite", width: windowWidth, height: windowHeight, setup: albumScreen(albumConcerto),
			act: func(t *testing.T, a *testApp, tt *ui.Tester) {
				if err := tt.Click("Add to favorites"); err != nil {
					t.Fatal(err)
				}
				tt.MoveTo(ui.Point{X: 1, Y: 1})
			}},
		// The server refused to remove the album from the favorites.
		frameScreen{name: "album-favorite-refused", width: windowWidth, height: windowHeight, setup: albumScreen(albumConcerto),
			act: func(t *testing.T, a *testApp, tt *ui.Tester) {
				a.notices.Set([]ui.Toast{{
					Title:       "Couldn’t remove “" + albumConcerto.name + "” from favorites",
					Description: "navidrome: unstar: subsonic error 50: Not allowed",
				}})
			}},
		frameScreen{name: "album-cover", width: windowWidth, height: windowHeight, setup: albumScreen(albumWanderer),
			act: func(t *testing.T, a *testApp, tt *ui.Tester) {
				if err := tt.Click("Enlarge cover"); err != nil {
					t.Fatal(err)
				}
			}},
		// The keys moved the selection to the concerto's second movement.
		frameScreen{name: "album-keys", width: windowWidth, height: windowHeight, setup: albumScreen(albumConcerto),
			act: func(t *testing.T, a *testApp, tt *ui.Tester) {
				tt.MoveTo(ui.Point{X: 1, Y: 1})
				tabTo(t, tt, "Programme")
				press(tt, ui.KeyDown, ui.KeyDown)
			}},
	)
}

// The real library snapshot that `go run ./tools/snapshot` writes to
// testdata/local, which is not committed: the library cache, and each
// album's cover as covers/<albumID>.jpg.
var snapshotDir = filepath.Join("..", "..", "testdata", "local")

// newLibraryTestApp returns a test app showing the snapshot's library,
// with its covers. The test is skipped when there is no snapshot.
func newLibraryTestApp(t *testing.T) *testApp {
	t.Helper()
	a := newCoverTestApp(t, snapshotFetch)
	a.libState.Set(libraryState{configured: true})
	a.setLibrary(loadSnapshot(t))
	return a
}

// loadSnapshot returns a new copy of the snapshot's library, as a sync
// builds one. The test is skipped when there is no snapshot.
func loadSnapshot(t *testing.T) *library.Library {
	t.Helper()
	path := filepath.Join(snapshotDir, "library.cache")
	server, user, err := library.CacheSource(path)
	if errors.Is(err, os.ErrNotExist) {
		t.Skip("no library snapshot: run go run ./tools/snapshot")
	}
	if err != nil {
		t.Fatal(err)
	}
	lib, err := library.Load(path, server, user)
	if err != nil {
		t.Fatal(err)
	}
	return lib
}

// snapshotFetch is a fetchFunc that serves album covers from the snapshot
// as the server would (serveCover), and other covers as loadFile does.
func snapshotFetch(ctx context.Context, cover library.Cover, size int) ([]byte, error) {
	id, ok := strings.CutPrefix(cover.ID, "al-")
	if !ok {
		return loadFile(ctx, cover, size)
	}
	path := filepath.Join(snapshotDir, "covers", id+".jpg")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return serveCover(path, data, size)
}

// snapshotAlbum names an album of the snapshot by its name and its first
// album artist, as some albums share a name.
type snapshotAlbum struct{ name, artist string }

// Albums of the snapshot that the frames and tests show, each standing for
// a case the album page has to handle.
var (
	albumWanderer = snapshotAlbum{"Schubert: Wanderer Fantasy; Schumann: Fantasy, Op. 17", "Maurizio Pollini"}        // two works, two composers
	albumConcerto = snapshotAlbum{"Beethoven: Piano Concertos Nos. 3 & 4", "Maurizio Pollini"}                        // soloist, conductor, orchestra; no recording date
	albumBox      = snapshotAlbum{"Bernstein Conducts Haydn: Symphonies, The Creation & Masses", "Leonard Bernstein"} // 155 tracks on 12 discs
	albumCJK      = snapshotAlbum{"珍藏梁祝：小提琴协奏曲《梁山伯与祝英台》创作50周年纪念", "俞丽拿"}                                              // whole-work tracks, CJK, an edition
	albumRecital  = snapshotAlbum{"Grieg: Lyric Pieces", "Emil Gilels"}                                               // only single pieces
	albumNocturne = snapshotAlbum{"Chopin: The Nocturnes", "Arthur Rubinstein"}                                       // single pieces with tempo marks
	albumUndated  = snapshotAlbum{`Beethoven: Symphony No. 6 "Pastorale"`, "Columbia Symphony Orchestra"}             // no release date, small cover
	albumMahler   = snapshotAlbum{"Mahler: The Complete Symphonies", "Leonard Bernstein"}                             // 36 album artists
	albumGoldberg = snapshotAlbum{"Bach: Goldberg Variations — Studio & Live Recordings", "Lang Lang"}                // disc changes inside works, an edition
)

// find returns the album of lib that s names.
func (s snapshotAlbum) find(t *testing.T, lib *library.Library) *library.Album {
	t.Helper()
	for _, al := range lib.Albums {
		if al.Name == s.name && len(al.Credits) > 0 && al.Credits[0].Name == s.artist {
			return al
		}
	}
	t.Fatalf("no album %q by %s in the snapshot", s.name, s.artist)
	return nil
}

// openAlbumPage returns an app showing the page of the snapshot's album s.
func openAlbumPage(t *testing.T, s snapshotAlbum) (*testApp, *library.Album) {
	t.Helper()
	a := newLibraryTestApp(t)
	al := s.find(t, a.lib.Peek())
	a.nav.Peek().Replace("/album/" + al.ID)
	return a, al
}

// albumScreen is the window showing the page of the snapshot's album s.
func albumScreen(s snapshotAlbum) func(t *testing.T) (*testApp, func()) {
	return func(t *testing.T) (*testApp, func()) {
		a, _ := openAlbumPage(t, s)
		return a, withTrafficLights(a.view)
	}
}

// scrollBy scrolls the programme of an album page dy DIPs down, then
// moves the pointer away so that no row shows hovered.
func scrollBy(dy float32) func(t *testing.T, a *testApp, tt *ui.Tester) {
	return func(t *testing.T, a *testApp, tt *ui.Tester) {
		tt.Scroll(ui.Point{X: 800, Y: 400}, 0, dy)
		tt.MoveTo(ui.Point{X: 1, Y: 1})
	}
}

// pointAt moves the pointer to the middle of the element named name.
func pointAt(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	r, ok := tt.Find(name)
	if !ok {
		t.Fatalf("no %q in view", name)
	}
	tt.MoveTo(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2})
}

// queueState is the player playing tracks[i] a little over three minutes
// in, at the volume of a quiet room. The position stands still, so that
// frames are the same each time.
func queueState(tracks []*library.Track, i int) player.State {
	s := player.State{
		Status:   player.Playing,
		Anchor:   player.Anchor{Time: testEpoch, Position: 3*time.Minute + 12*time.Second},
		Duration: tracks[i].Duration,
		Volume:   70,
	}
	for j, t := range tracks {
		row := player.Row{ID: player.EntryID(j + 1), TrackID: t.ID, Current: j == i}
		s.Rows = append(s.Rows, row)
		if row.Current {
			s.Current = row.Entry
		}
	}
	return s
}

// albumWindow mounts the window on the page of the snapshot's album s.
func albumWindow(t *testing.T, s snapshotAlbum) (*testApp, *library.Album, *ui.Tester) {
	t.Helper()
	a, al := openAlbumPage(t, s)
	tt := a.window(t)
	a.settle(tt)
	return a, al, tt
}

func TestAlbumCreditsExpand(t *testing.T) {
	_, al, tt := albumWindow(t, albumMahler)
	last := al.Credits[len(al.Credits)-1].Name
	if tt.HasText(last) {
		t.Fatalf("%q shows before the credits expand", last)
	}
	if err := tt.Click("Show all " + strconv.Itoa(len(al.Credits))); err != nil {
		t.Fatal(err)
	}
	for _, cr := range al.Credits {
		if !tt.HasText(cr.Name) {
			t.Errorf("%q does not show once the credits expand", cr.Name)
		}
	}
}

// A refresh that brings a new copy of the library shows its record in
// place: the page stays scrolled where it was with the credits expanded,
// its rows show the new record, and its menu acts on it.
func TestAlbumPageSurvivesLibrarySwap(t *testing.T) {
	a, al, tt := albumWindow(t, albumMahler)
	if err := tt.Click("Show all " + strconv.Itoa(len(al.Credits))); err != nil {
		t.Fatal(err)
	}
	at := ui.Point{X: windowWidth * 3 / 4, Y: windowHeight / 2}
	tt.Scroll(at, 0, 3000)
	a.settle(tt)
	i := slices.IndexFunc(al.Tracks, func(tr *library.Track) bool {
		_, ok := tt.Find(tr.Movement)
		return ok && tr.Movement != ""
	})
	if i < 0 {
		t.Fatal("no track row in view after scrolling")
	}
	before, _ := tt.Find(al.Tracks[i].Movement)

	// The new record names the track in view anew and lacks the last.
	fresh := loadSnapshot(t)
	renamed := fresh.Album(al.ID)
	renamed.Tracks[i].Movement = "A new movement name"
	renamed.Tracks = renamed.Tracks[:len(renamed.Tracks)-1]
	a.setLibrary(fresh)
	a.settle(tt)
	if after, ok := tt.Find("A new movement name"); !ok || !near(after.Y, before.Y) {
		t.Errorf("the track shows at %v after the library changed, was at %v", after, before)
	}

	// Up to the header, and down to its More.
	tt.Scroll(at, 0, -100000)
	a.settle(tt)
	more, _ := tt.Find("More")
	tt.Scroll(at, 0, more.Y-windowHeight/2)
	a.settle(tt)
	if last := al.Credits[len(al.Credits)-1].Name; !tt.HasText(last) {
		t.Errorf("the credits closed: %q does not show", last)
	}
	// More acts on the new record: the queue holds its tracks.
	if err := tt.Click("More"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("Add to Queue"); err != nil {
		t.Fatal(err)
	}
	a.waitState(t, func(s player.State) bool { return len(s.Rows) > 0 })
	if got := a.queuedTracks(); !slices.Equal(got, trackIDs(renamed.Tracks)) {
		t.Errorf("queued %d tracks, want the new record's %d", len(got), len(renamed.Tracks))
	}
}

func TestAlbumFactsOmitAbsent(t *testing.T) {
	a, al := openAlbumPage(t, albumUndated)
	// Its card shows a year from its recordings, which is no release date.
	if al.ReleaseYear != 0 || al.Year == 0 || al.Edition != "" {
		t.Fatalf("%s has a release year, no year for its card, or an edition", al.Name)
	}
	tt := a.window(t)
	for _, label := range []string{"Recorded", "Label", "Length", "Format"} {
		if !tt.HasText(label) {
			t.Errorf("no %s row", label)
		}
	}
	for _, label := range []string{"Released", "Edition"} {
		if tt.HasText(label) {
			t.Errorf("a %s row for an album without one", label)
		}
	}
}

func TestAlbumStacksWhenNarrow(t *testing.T) {
	a, al, tt := albumWindow(t, albumWanderer)
	stacked := func() bool {
		t.Helper()
		cover, ok1 := tt.Find("Enlarge cover")
		title, ok2 := tt.Find(composersLine(al.Composers))
		if !ok1 || !ok2 {
			t.Fatalf("no cover or composers: %v", tt.Texts())
		}
		return title.Y >= cover.Y+cover.H
	}
	if stacked() {
		t.Error("the columns stack at the default window size")
	}
	tt.Resize(windowMinWidth, windowMinHeight)
	a.settle(tt)
	if !stacked() {
		t.Error("the columns stay side by side in the narrowest window")
	}
}

// A double click on a track queues its album and plays from the track,
// which the album page marks.
func TestAlbumDoubleClickPlaysTrack(t *testing.T) {
	a, al, tt := albumWindow(t, albumConcerto)
	target := al.Tracks[4] // the fourth concerto's second movement
	r, ok := tt.Find(target.Movement)
	if !ok {
		t.Fatalf("no row %q", target.Movement)
	}
	p := ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2}
	tt.ClickAt(p)
	a.flush(t)
	if rows := a.play.state.Peek().Rows; len(rows) != 0 {
		t.Fatalf("a single click queues %v", a.queuedTracks())
	}
	tt.ClickCount(p, 2)
	a.waitState(t, func(s player.State) bool { return s.Current.TrackID == target.ID })
	if got := a.queuedTracks(); !slices.Equal(got, trackIDs(al.Tracks)) {
		t.Errorf("queued %v, want the album", got)
	}
}

func TestAlbumHeadingPlaysWork(t *testing.T) {
	a, al, tt := albumWindow(t, albumConcerto)
	work := al.Groups[1]
	if err := tt.Click("Play " + work.Work); err != nil {
		t.Fatal(err)
	}
	a.waitState(t, func(s player.State) bool { return s.Current.TrackID == work.Tracks[0].ID })
	if got := a.queuedTracks(); !slices.Equal(got, trackIDs(al.Tracks)) {
		t.Errorf("queued %v, want the album", got)
	}
}

// Shuffle turns shuffle on and queues the album; Play then keeps shuffle
// on and starts at the first track.
func TestAlbumShuffleTurnsShuffleOn(t *testing.T) {
	a, al, tt := albumWindow(t, albumConcerto)
	if err := tt.Click("Shuffle"); err != nil {
		t.Fatal(err)
	}
	a.waitState(t, func(s player.State) bool { return s.Shuffle && len(s.Rows) == len(al.Tracks) })
	if err := tt.Click("Play"); err != nil {
		t.Fatal(err)
	}
	a.flush(t)
	if s := a.play.state.Peek(); !s.Shuffle || s.Current.TrackID != al.Tracks[0].ID {
		t.Errorf("after Play: shuffle %v, current %s; want shuffle on from %s", s.Shuffle, s.Current.TrackID, al.Tracks[0].ID)
	}
}

func TestAlbumBoxBuildsRowsInView(t *testing.T) {
	_, al, tt := albumWindow(t, albumBox)
	last := al.Tracks[len(al.Tracks)-1]
	if tt.HasText(last.Movement) {
		t.Errorf("the last track's row %q is built at the top of the page", last.Movement)
	}
	if n := len(tt.Texts()); n >= al.TrackCount() {
		t.Errorf("%d texts built for %d tracks", n, al.TrackCount())
	}
}

func TestAlbumCoverEnlarges(t *testing.T) {
	a, _, tt := albumWindow(t, albumWanderer)
	if err := tt.Click("Enlarge cover"); err != nil {
		t.Fatal(err)
	}
	if _, ok := tt.Find("Cover"); !ok {
		t.Fatal("the cover does not open enlarged")
	}
	tt.Key(0, ui.KeyEscape)
	a.settle(tt)
	if _, ok := tt.Find("Cover"); ok {
		t.Error("Escape leaves the enlarged cover open")
	}

	// It is the album page's: another page showing under it closes it.
	a.nav.Peek().Push("/albums")
	a.nav.Peek().Back()
	a.settle(tt)
	if err := tt.Click("Enlarge cover"); err != nil {
		t.Fatal(err)
	}
	a.nav.Peek().Forward()
	a.settle(tt)
	if _, ok := tt.Find("Cover"); ok {
		t.Error("Forward leaves the enlarged cover open over another page")
	}
}

// worksLibrary returns a library of two albums. The first holds a sonata
// in three movements, a quartet in two and a prelude without a work tag;
// the second a sonata of the same name in two movements.
func worksLibrary() *library.Library {
	albums, songs := worksEntries()
	return library.New(albums, songs, nil)
}

// worksEntries returns the entries of worksLibrary.
func worksEntries() ([]navidrome.Album, []navidrome.Song) {
	var albums []navidrome.Album
	var songs []navidrome.Song
	album := func(id string, tracks ...[2]string) { // work, movement
		albums = append(albums, navidrome.Album{
			ID: id, Name: "Album " + id,
			Participants: navidrome.Participants{"albumartist": {{ID: "ar1", Name: "A Pianist"}}},
		})
		for i, tr := range tracks {
			s := navidrome.Song{
				ID: id + "-" + strconv.Itoa(i+1), AlbumID: id,
				Title: tr[1], TrackNumber: i + 1, Duration: 300, Suffix: "flac",
			}
			if tr[0] != "" {
				s.Title = tr[0] + ": " + tr[1]
				s.Tags = navidrome.Tags{"work": {tr[0]}}
			}
			songs = append(songs, s)
		}
	}
	album("a",
		[2]string{"Sonata", "I. Allegro"}, [2]string{"Sonata", "II. Adagio"}, [2]string{"Sonata", "III. Rondo"},
		[2]string{"Quartet", "I. Moderato"}, [2]string{"Quartet", "II. Presto"},
		[2]string{"", "Prelude"})
	album("b", [2]string{"Sonata", "I. Largo"}, [2]string{"Sonata", "II. Vivace"})
	return albums, songs
}

// worksWindow mounts the window on the page of worksLibrary's album a.
func worksWindow(t *testing.T) (*testApp, *ui.Tester) {
	t.Helper()
	a := newTestApp(t)
	a.libState.Set(libraryState{configured: true})
	a.setLibrary(worksLibrary())
	a.nav.Peek().Replace("/album/a")
	tt := a.window(t)
	a.settle(tt)
	return a, tt
}

// The programme's work headings and tracks are one stop of Tab: entering
// selects the first, the keys move the selection, and Return plays from
// it, the whole album queued.
func TestProgrammeKeyboard(t *testing.T) {
	a, tt := worksWindow(t)
	all := []string{"a-1", "a-2", "a-3", "a-4", "a-5", "a-6"}
	plays := func(want string) {
		t.Helper()
		a.waitState(t, func(s player.State) bool { return s.Current.TrackID == want })
		if got := a.queuedTracks(); !slices.Equal(got, all) {
			t.Errorf("queue %v, want the album", got)
		}
	}
	tabTo(t, tt, "Programme")
	press(tt, ui.KeyEnter) // the Sonata's heading
	plays("a-1")
	press(tt, ui.KeyDown, ui.KeyDown, ui.KeyEnter) // its second movement
	plays("a-2")
	press(tt, ui.KeyEnd, ui.KeyUp, ui.KeyUp, ui.KeyUp, ui.KeyEnter) // the Quartet's heading
	plays("a-4")
	press(tt, ui.KeyEnd, ui.KeyEnter) // the prelude
	plays("a-6")
}

// The keys' selection stays with its track when a new copy of the library
// regroups the album: a movement that comes to stand alone is still the
// one Return plays.
func TestProgrammeSelectionFollowsRegroupedTrack(t *testing.T) {
	a, tt := worksWindow(t)
	tabTo(t, tt, "Programme")
	press(tt, ui.KeyEnd, ui.KeyUp) // the Quartet's second movement

	// The Quartet loses its work tag, and its movements stand alone.
	albums, songs := worksEntries()
	for i := range songs {
		if songs[i].ID == "a-4" || songs[i].ID == "a-5" {
			songs[i].Tags = nil
		}
	}
	a.setLibrary(library.New(albums, songs, nil))
	a.settle(tt)
	press(tt, ui.KeyEnter)
	a.waitState(t, func(s player.State) bool { return len(s.Rows) > 0 })
	if got := a.play.state.Peek().Current.TrackID; got != "a-5" {
		t.Errorf("Return played %s, want the selected a-5", got)
	}
}

// A change of the track playing marks its row without making the
// programme's rows anew.
func TestPlayingTrackMarksRow(t *testing.T) {
	a, tt := worksWindow(t)
	al := a.lib.Peek().Album("a")
	a.setState(queueState(al.Tracks, 1))
	tt.Frame()
	before := tt.Stats()
	a.setState(queueState(al.Tracks, 2))
	tt.Frame()
	if made := tt.Stats().Made - before.Made; made > 0 {
		t.Errorf("the change of the track playing made %d elements", made)
	}
}

// The album page shown brings a track asked for into view: Show Album of a
// track far down a box.
func TestShowAlbumRevealsTrack(t *testing.T) {
	a := newLibraryTestApp(t)
	box := albumBox.find(t, a.lib.Peek())
	tt := a.window(t)
	a.settle(tt)
	last := box.Tracks[len(box.Tracks)-1]
	a.showAlbum(box.ID, last.ID)
	a.settle(tt)
	if !tt.HasText(last.Movement) {
		t.Errorf("%q is not in view", last.Movement)
	}
	if a.reveal.Peek() != "" {
		t.Error("the request stays after the page met it")
	}
}

// Opening and closing the queue stacks the album page's sleeve over its
// programme and sets it beside it again at once: the cover does not fly
// from its old place to its new one, drawn over the page on the way.
func TestAlbumPageCoverStaysAsQueueToggles(t *testing.T) {
	a := newTestApp(t)
	a.libState.Set(libraryState{configured: true})
	a.setLibrary(fakeLibrary(1))
	a.nav.Peek().Replace("/album/" + a.lib.Peek().Albums[0].ID)
	tt := a.window(t)
	a.settle(tt)
	// The page area, without the player bar, whose queue button fades.
	page := image.Rect(sidebarDefaultWidth*frameScale, 0, windowWidth*frameScale, (windowHeight-playerBarHeight)*frameScale)
	tt.SetScale(frameScale)
	for _, change := range []string{"opened", "closed"} {
		a.toggleQueue()
		tt.Frame()
		tt.Advance(motionOpenAlbum / 4)
		tt.Frame()
		during := bytes.Clone(tt.Image().SubImage(page).(*image.RGBA).Pix)
		a.settle(tt)
		if !bytes.Equal(during, tt.Image().SubImage(page).(*image.RGBA).Pix) {
			t.Errorf("the page still moves just after the queue %s", change)
		}
	}
}
