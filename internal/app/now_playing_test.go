package app

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/legibet/attacca/internal/library"
	"github.com/legibet/attacca/internal/player"
)

// nowPlayingWindow mounts the window on Albums, playing the second track
// of the snapshot's album s.
func nowPlayingWindow(t *testing.T, s snapshotAlbum) (*testApp, *library.Album, *ui.Tester) {
	t.Helper()
	a := newLibraryTestApp(t)
	al := s.find(t, a.lib.Peek())
	a.nav.Peek().Replace("/albums")
	a.playTracks(al.Tracks, 1)
	a.waitState(t, func(s player.State) bool { return s.Current.TrackID == al.Tracks[1].ID })
	tt := a.window(t)
	a.settle(tt)
	return a, al, tt
}

// A click on the player bar's cover opens Now playing over the whole
// window, with controls of its own: the page and the player bar under it
// take neither the pointer nor the keys, nor show to assistive technology.
// A click on its cover closes it, and the page shows as it was, scrolled
// where it was.
func TestNowPlayingCoversWindow(t *testing.T) {
	a, al, tt := nowPlayingWindow(t, albumConcerto)
	tt.Scroll(ui.Point{X: windowWidth / 2, Y: windowHeight / 2}, 0, 600)
	a.settle(tt)
	tt.MoveTo(ui.Point{X: 1, Y: 1})
	var name string
	var was ui.Rect
	for _, o := range a.albums.shown.Peek() {
		if r, ok := tt.Find(o.Name); ok && r.Y > topBarHeight {
			name, was = o.Name, r
			break
		}
	}
	if name == "" {
		t.Fatal("no album in view after scrolling")
	}
	queue, ok := tt.Find("Queue")
	if !ok {
		t.Fatal("no queue button in the player bar")
	}

	if err := tt.Click("Now playing"); err != nil {
		t.Fatal(err)
	}
	a.settle(tt)
	if _, ok := tt.Find("Play " + al.Tracks[2].Movement); !a.nowPlaying.open.Peek() || !ok {
		t.Fatal("a click on the cover did not open Now playing")
	}
	for _, n := range tt.AccessAll() {
		if n.Name == "Queue" || n.Name == "Filter" || n.Name == name {
			t.Errorf("assistive technology reads %q under Now playing", n.Name)
		}
	}
	// Where the player bar's queue button stands, the view takes the click.
	tt.ClickAt(queue.Center())
	if a.queue.open.Peek() {
		t.Error("a click on Now playing opened the queue under it")
	}
	// Tab goes round the view's own controls.
	for i := range 16 {
		press(tt, ui.KeyTab)
		if !slices.ContainsFunc(tt.AccessAll(), func(n ui.AccessInfo) bool { return n.Focused }) {
			t.Fatalf("Tab %d took the focus out of Now playing", i+1)
		}
	}
	// Its own controls play.
	if err := tt.Click("Shuffle"); err != nil {
		t.Fatal(err)
	}
	a.waitState(t, func(s player.State) bool { return s.Shuffle })

	if err := tt.Click("Cover"); err != nil {
		t.Fatal(err)
	}
	a.settle(tt)
	if r, ok := tt.Find(name); a.nowPlaying.open.Peek() || !ok || r != was {
		t.Errorf("after Now playing, open %v, %s shows %v at %+v, was at %+v", a.nowPlaying.open.Peek(), name, ok, r, was)
	}
	if err := tt.Click("Now playing"); err != nil {
		t.Errorf("the player bar's cover takes no click after Now playing: %v", err)
	}
}

// The menu, Escape and Return open and close Now playing at once; a click
// on a cover grows it out of the cover and shrinks it back, also when the
// keys gave the cover the focus. The window under it takes no input on
// the way.
func TestNowPlayingMovesOnlyForPointer(t *testing.T) {
	a, _, tt := nowPlayingWindow(t, albumConcerto)
	a.setNowPlaying(true, false)
	a.settle(tt)
	open, _ := tt.Find("Cover") // where the cover stands, open
	a.setNowPlaying(false, false)
	a.settle(tt)
	// opened reports whether the cover of Now playing shows in its place.
	opened := func() bool {
		r, ok := tt.Find("Cover")
		return ok && r == open
	}
	// moving reports whether the cover of Now playing shows between the
	// player bar's and its place.
	moving := func() bool {
		r, ok := tt.Find("Cover")
		return ok && r.W > playerCoverSize && r.W < open.W && r.Y > open.Y
	}

	a.toggleNowPlaying()
	tt.Frame()
	if !opened() {
		t.Error("the menu does not open Now playing at once")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.nowPlaying.open.Peek() || a.nowPlaying.shown.Peek() {
		t.Fatal("Escape does not close Now playing at once")
	}

	if err := tt.Click("Now playing"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(motionNowPlaying / 2)
	if !moving() {
		t.Error("halfway, the cover does not grow out of the player bar's")
	}
	if _ = tt.Click("Composers"); a.nav.Peek().Path() == "/composers" {
		t.Error("the sidebar under Now playing takes a click on the way")
	}
	// The second click of a double click lands on the cover as it grows.
	if _ = tt.Click("Cover"); !a.nowPlaying.open.Peek() {
		t.Error("a click on the cover on its way closes Now playing")
	}
	tt.Advance(motionNowPlaying)
	if !opened() {
		t.Error("after the motion, the cover is not in its place")
	}
	if err := tt.Click("Close Now playing"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(motionNowPlaying / 2)
	if a.nowPlaying.open.Peek() || !moving() {
		t.Error("halfway out, the cover does not shrink into the player bar's")
	}
	tt.Advance(motionNowPlaying)
	if a.nowPlaying.shown.Peek() {
		t.Error("after the motion, Now playing still shows")
	}

	for _, button := range []string{"Now playing", "Close Now playing"} {
		open := button == "Now playing"
		tabTo(t, tt, button)
		press(tt, ui.KeyEnter)
		if a.nowPlaying.open.Peek() != open || a.nowPlaying.shown.Peek() != open || open && !opened() {
			t.Errorf("Return on %q does not act at once", button)
		}
		a.setNowPlaying(!open, false)
		tt.Frame()
		tabTo(t, tt, button)
		if err := tt.Click(button); err != nil {
			t.Fatal(err)
		}
		tt.Advance(motionNowPlaying / 2)
		if a.nowPlaying.open.Peek() != open || !moving() {
			t.Errorf("halfway after a click on %q with the focus, Now playing does not move", button)
		}
		a.settle(tt)
	}
}

// With Reduce Motion, a click fades Now playing in and out where it
// stands, in as long.
func TestNowPlayingFadesWithReduceMotion(t *testing.T) {
	a := newLibraryTestApp(t)
	al := albumConcerto.find(t, a.lib.Peek())
	a.nav.Peek().Replace("/albums")
	a.setState(queueState(al.Tracks, 1))
	tt := a.tester(t, a.view, windowWidth, windowHeight, ui.TesterOptions{ReduceMotion: true})
	a.settle(tt)
	a.setNowPlaying(true, false)
	a.settle(tt)
	open, _ := tt.Find("Cover")
	a.setNowPlaying(false, false)
	a.settle(tt)

	if err := tt.Click("Now playing"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(motionNowPlaying / 2)
	if r, ok := tt.Find("Cover"); !ok || r != open {
		t.Errorf("halfway with Reduce Motion, the cover shows at %+v, not in its place %+v", r, open)
	}
	tt.Advance(motionNowPlaying)
	if err := tt.Click("Close Now playing"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(motionNowPlaying / 2)
	if !a.nowPlaying.shown.Peek() {
		t.Error("with Reduce Motion, Now playing goes at once")
	}
}

// Show Queue over Now playing closes it and leaves the queue panel open,
// whether it was open or not.
func TestShowQueueClosesNowPlaying(t *testing.T) {
	a, _, tt := nowPlayingWindow(t, albumConcerto)
	for _, open := range []bool{false, true} {
		a.queue.open.Set(open)
		a.setNowPlaying(true, false)
		tt.Frame()
		a.toggleQueue()
		tt.Frame()
		if a.nowPlaying.open.Peek() || !a.queue.open.Peek() {
			t.Errorf("with the queue open %v, Show Queue leaves Now playing open %v, the queue open %v",
				open, a.nowPlaying.open.Peek(), a.queue.open.Peek())
		}
		if _, ok := tt.Find("Queue entries"); !ok {
			t.Errorf("with the queue open %v, Show Queue does not show it", open)
		}
	}
}

// A link in Now playing closes it and opens the page, also when the page
// is the one it covers.
func TestNowPlayingLinkOpensPage(t *testing.T) {
	a, al, tt := nowPlayingWindow(t, albumConcerto)
	label := al.Labels[0]
	page, _ := url.PathUnescape(entryPath(ixLabels, label))
	for range 2 {
		a.setNowPlaying(true, false)
		tt.Frame()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if path, _ := url.PathUnescape(a.nav.Peek().Path()); a.nowPlaying.open.Peek() || path != page {
			t.Fatalf("following %s leaves Now playing open %v on %s", label, a.nowPlaying.open.Peek(), path)
		}
	}
}

// The movements listed are those of the current work on its album,
// whatever the queue holds, and a click on one plays the album from it.
func TestNowPlayingMovementPlaysFromAlbum(t *testing.T) {
	a := newLibraryTestApp(t)
	al := albumConcerto.find(t, a.lib.Peek())
	a.player.Add([]string{al.Tracks[1].ID})
	a.waitState(t, func(s player.State) bool { return s.Current.ID != 0 })
	a.setNowPlaying(true, false)
	tt := a.window(t)
	a.settle(tt)

	if err := tt.Click("Play " + al.Tracks[2].Movement); err != nil {
		t.Fatal(err)
	}
	a.waitState(t, func(s player.State) bool { return s.Current.TrackID == al.Tracks[2].ID })
	if !slices.Equal(a.queuedTracks(), trackIDs(al.Tracks)) {
		t.Errorf("the queue holds %v", a.queuedTracks())
	}
}

// The palette and Get info open over Now playing, and Escape closes the
// one on top first.
func TestEscapeClosesOverNowPlaying(t *testing.T) {
	a, _, tt := nowPlayingWindow(t, albumConcerto)
	a.setNowPlaying(true, false)
	a.settle(tt)
	for _, open := range []func(){a.openPalette, a.showInfoShown} {
		open()
		a.settle(tt)
		tt.Key(0, ui.KeyEscape)
		a.settle(tt)
		if a.palette.open.Peek() || a.info.open.Peek() || !a.nowPlaying.open.Peek() {
			t.Fatalf("Escape left palette %v, info %v, Now playing %v", a.palette.open.Peek(), a.info.open.Peek(), a.nowPlaying.open.Peek())
		}
	}
	tt.Key(0, ui.KeyEscape)
	if a.nowPlaying.open.Peek() {
		t.Error("Escape did not close Now playing")
	}
}

// Now playing follows the current track into the album's next work, and
// shows the record of a library that changes under it.
func TestNowPlayingFollowsTrack(t *testing.T) {
	a, al, tt := nowPlayingWindow(t, albumConcerto)
	a.setNowPlaying(true, false)
	a.settle(tt)
	shows := func(i int) bool {
		_, ok := tt.Find("Play " + al.Tracks[i].Movement)
		return ok
	}
	if !shows(1) || shows(4) {
		t.Fatal("Now playing does not show the first work")
	}
	a.setState(queueState(al.Tracks, 4))
	a.settle(tt)
	if shows(1) || !shows(4) {
		t.Error("Now playing did not follow the track into the second work")
	}

	fresh := loadSnapshot(t)
	renamed := fresh.Album(al.ID)
	renamed.Tracks[4].Movement = "A new movement name"
	a.setLibrary(fresh)
	a.settle(tt)
	if _, ok := tt.Find("Play A new movement name"); !ok {
		t.Error("Now playing does not show the library's new record")
	}
}

// Now playing's movements are one stop of Tab: entering selects the
// current one, and Return plays from the one the keys selected.
func TestNowPlayingKeyboard(t *testing.T) {
	a := newTestApp(t)
	a.libState.Set(libraryState{configured: true})
	a.setLibrary(worksLibrary())
	al := a.lib.Peek().Album("a")
	a.setState(queueState(al.Tracks, 1))
	a.setNowPlaying(true, false)
	tt := a.window(t)
	a.settle(tt)
	tabTo(t, tt, "Movements")
	// Assistive technology reads the one the keys selected as selected.
	for _, mt := range trackGroup(al.Tracks[1]).Tracks {
		if info, ok := tt.AccessNamed("Play " + mt.Movement); !ok || info.Selected != (mt == al.Tracks[1]) {
			t.Errorf("%s: shown %v, selected %v", mt.Movement, ok, info.Selected)
		}
	}
	press(tt, ui.KeyDown, ui.KeyEnter)
	a.waitState(t, func(s player.State) bool { return s.Current.TrackID == "a-3" })
	press(tt, ui.KeyHome, ui.KeyEnter)
	a.waitState(t, func(s player.State) bool { return s.Current.TrackID == "a-1" })
}

// Space plays and pauses with each layer open, except in the palette,
// whose field takes it, and the focus goes back where it was as the
// layer closes.
func TestLayersKeepSpace(t *testing.T) {
	a := newTestApp(t)
	a.libState.Set(libraryState{configured: true})
	a.setLibrary(worksLibrary())
	a.nav.Peek().Replace("/album/a")
	a.player.Add([]string{"a-1"})
	a.flush(t)
	tt := a.window(t)
	a.settle(tt)
	// space reports whether Space reached the player, which tries to play
	// and fails without a server.
	space := func() bool {
		t.Helper()
		a.player.DismissError()
		a.flush(t)
		tt.Key(0, ui.KeySpace)
		return a.triedToPlay(t)
	}
	layers := []struct {
		name        string
		open, close func()
		space       bool
	}{
		{"Now playing", a.toggleNowPlaying, a.toggleNowPlaying, true},
		{"the enlarged cover", func() { a.enlargeCover("a") }, func() { tt.Key(0, ui.KeyEscape) }, true},
		{"Get info", a.showInfoShown, func() { tt.Key(0, ui.KeyEscape) }, true},
		{"the palette", a.openPalette, func() { tt.Key(0, ui.KeyEscape) }, false},
	}
	for _, l := range layers {
		tabTo(t, tt, "Albums")
		l.open()
		a.settle(tt)
		if got := space(); got != l.space {
			t.Errorf("Space with %s open: played %v", l.name, got)
		}
		l.close()
		a.settle(tt)
		if !tt.Focused("Albums") {
			t.Errorf("after %s, the focus is not back on Albums", l.name)
		}
		if !space() {
			t.Errorf("after %s, Space does not play", l.name)
		}
	}
}

// The cover moved into the sidebar stays there after another setting is
// saved and a relaunch, and moves back.
func TestSidebarCoverIsKept(t *testing.T) {
	a, secrets := newSettingsTestApp(t)
	a.setLibrary(fakeLibrary(1))
	a.player.Add([]string{"soal000"})
	a.flush(t)
	tt := a.window(t)
	a.settle(tt)
	if err := tt.Click("Show cover in sidebar"); err != nil {
		t.Fatal(err)
	}
	a.settle(tt)
	if _, ok := tt.Find("Show cover in player bar"); !ok {
		t.Fatal("the cover is not in the sidebar")
	}
	a.setSidebarWidth(sidebarMinWidth)

	b := newTestApp(t)
	b.settings.path, b.settings.secrets = a.settings.path, secrets
	b.loadSettings()
	if !b.settings.current.Peek().SidebarCover {
		data, _ := os.ReadFile(a.settings.path)
		t.Errorf("the settings file holds %s", data)
	}

	if err := tt.Click("Show cover in player bar"); err != nil {
		t.Fatal(err)
	}
	a.settle(tt)
	if _, ok := tt.Find("Show cover in sidebar"); !ok || a.settings.current.Peek().SidebarCover {
		t.Error("the cover did not move back into the player bar")
	}
}

// Frames of the cover in the sidebar and of Now playing.
func init() {
	addFrames(
		// The cover in the sidebar: square, wider than high, and smaller than
		// the sidebar's width; at the minimum size, square and with an error
		// strip, which leaves the cover the least room.
		frameScreen{name: "sidebar-cover", width: windowWidth, height: windowHeight, setup: sidebarCoverScreen(albumConcerto, nil)},
		frameScreen{name: "sidebar-cover-wide", width: windowWidth, height: windowHeight, setup: sidebarCoverScreen(albumQuartets, nil)},
		frameScreen{name: "sidebar-cover-small", width: windowWidth, height: windowHeight, setup: sidebarCoverScreen(albumUndated, nil)},
		frameScreen{name: "sidebar-cover-min", width: windowMinWidth, height: windowMinHeight, setup: sidebarCoverScreen(albumConcerto, nil)},
		// The sidebar at its narrowest and widest, the square cover filling it,
		// and the tall cover held at its tallest.
		frameScreen{name: "sidebar-cover-180", width: windowWidth, height: windowHeight,
			setup: withSidebar(sidebarMinWidth, sidebarCoverScreen(albumConcerto, nil))},
		frameScreen{name: "sidebar-cover-320", width: windowWidth, height: windowHeight,
			setup: withSidebar(sidebarMaxWidth, sidebarCoverScreen(albumConcerto, nil))},
		frameScreen{name: "sidebar-cover-tall-320", width: 1440, height: 1000,
			setup: withSidebar(sidebarMaxWidth, sidebarCoverScreen(albumLondon, nil))},
		frameScreen{name: "sidebar-cover-tall-min", width: windowMinWidth, height: windowMinHeight,
			setup: sidebarCoverScreen(albumLondon, stopped),
			act:   func(t *testing.T, a *testApp, tt *ui.Tester) { pointAt(t, tt, "Show cover in player bar") }},
		// The player bar's cover under the pointer.
		frameScreen{name: "player-cover-hover", width: windowWidth, height: windowHeight,
			setup: playerScreen(albumConcerto, func(*player.State) {}),
			act:   func(t *testing.T, a *testApp, tt *ui.Tester) { pointAt(t, tt, "Now playing") }},

		// Now playing: a concerto's slow movement, at each size.
		frameScreen{name: "now-playing", width: windowWidth, height: windowHeight, setup: nowPlayingScreen(albumConcerto, 1, nil)},
		frameScreen{name: "now-playing-large", width: 1728, height: 1117, setup: nowPlayingScreen(albumConcerto, 1, nil)},
		frameScreen{name: "now-playing-min", width: windowMinWidth, height: windowMinHeight, setup: nowPlayingScreen(albumConcerto, 1, nil)},
		// The conductor's name under the pointer.
		frameScreen{name: "now-playing-link", width: windowWidth, height: windowHeight, setup: nowPlayingScreen(albumConcerto, 1, nil),
			act: func(t *testing.T, a *testApp, tt *ui.Tester) {
				pointAt(t, tt, albumConcerto.find(t, a.lib.Peek()).Credits[1].Name)
			}},
		frameScreen{name: "now-playing-keys", width: windowWidth, height: windowHeight, setup: nowPlayingScreen(albumConcerto, 1, nil),
			act: func(t *testing.T, a *testApp, tt *ui.Tester) {
				tt.MoveTo(ui.Point{X: 1, Y: 1})
				tabTo(t, tt, "Movements")
				press(tt, ui.KeyDown)
			}},
		// The device plays the 44.1 kHz track at 48 kHz.
		frameScreen{name: "now-playing-resampled", width: windowWidth, height: windowHeight, setup: func(t *testing.T) (*testApp, func()) {
			a, view := nowPlayingScreen(albumConcerto, 1, nil)(t)
			st := a.play.state.Peek()
			st.Output = 48000
			a.setState(st)
			return a, view
		}},
		// A nocturne in one track, with its tempo mark.
		frameScreen{name: "now-playing-single", width: windowWidth, height: windowHeight, setup: nowPlayingScreen(albumNocturne, 1, nil)},
		// A track without a work: a lyric piece stands for one, as in the
		// queue's frames.
		frameScreen{name: "now-playing-no-work", width: windowWidth, height: windowHeight,
			setup: nowPlayingScreen(albumRecital, 0, func(al *library.Album) {
				tr := al.Tracks[0]
				tr.Work, tr.Movement = "", tr.Title
			})},
		// The Creation's 34 numbers with their long titles, from the middle.
		frameScreen{name: "now-playing-long", width: windowWidth, height: windowHeight, setup: nowPlayingScreen(albumBox, -1, nil)},
		frameScreen{name: "now-playing-long-min", width: windowMinWidth, height: windowMinHeight, setup: nowPlayingScreen(albumBox, -1, nil)},
		// The Harmoniemesse's long title over its long movement titles, near
		// their end, in the smallest window.
		frameScreen{name: "now-playing-title-min", width: windowMinWidth, height: windowMinHeight, setup: nowPlayingScreen(albumBox, -2, nil)},
		// A cover wider than high.
		frameScreen{name: "now-playing-wide-cover", width: windowWidth, height: windowHeight, setup: nowPlayingScreen(albumQuartets, 1, nil)},
		frameScreen{name: "now-playing-wide-cover-large", width: 1728, height: 1117, setup: nowPlayingScreen(albumQuartets, 1, nil)},
		// A cover higher than wide, narrower than the controls in the smallest
		// window.
		frameScreen{name: "now-playing-tall-cover", width: windowWidth, height: windowHeight, setup: nowPlayingScreen(albumLondon, 1, nil)},
		frameScreen{name: "now-playing-tall-cover-min", width: windowMinWidth, height: windowMinHeight, setup: nowPlayingScreen(albumLondon, 1, nil)},
		// Playback stopped with an error, whose strip stands at the foot, and
		// the volume under the pointer, its value over the knob.
		frameScreen{name: "now-playing-error", width: windowWidth, height: windowHeight, setup: nowPlayingError},
		frameScreen{name: "now-playing-error-min", width: windowMinWidth, height: windowMinHeight, setup: nowPlayingError, act: hoverVolume},
		// Shuffle and repeat on, their plates reaching past the cover's edge.
		frameScreen{name: "now-playing-modes", width: windowWidth, height: windowHeight,
			setup: func(t *testing.T) (*testApp, func()) {
				a, view := nowPlayingScreen(albumConcerto, 1, nil)(t)
				st := a.play.state.Peek()
				st.Shuffle, st.Repeat = true, player.RepeatOne
				a.setState(st)
				return a, view
			}},
		// The palette and Get info over Now playing, in the smallest window.
		frameScreen{name: "now-playing-palette-min", width: windowMinWidth, height: windowMinHeight, setup: nowPlayingScreen(albumConcerto, 1, nil),
			act: func(t *testing.T, a *testApp, tt *ui.Tester) {
				a.openPalette()
				tt.Frame()
				tt.Type("ber")
				tt.MoveTo(ui.Point{X: 1, Y: 1})
			}},
		frameScreen{name: "now-playing-info-min", width: windowMinWidth, height: windowMinHeight, setup: nowPlayingScreen(albumConcerto, 1, nil),
			act: func(t *testing.T, a *testApp, tt *ui.Tester) { a.showInfoShown() }},
	)
}

var (
	albumQuartets = snapshotAlbum{"Beethoven: The Late String Quartets", "Quartetto Italiano"} // a cover wider than high
	albumLondon   = snapshotAlbum{"Haydn: The London Symphonies, Vol. 1", "Colin Davis"}       // a cover higher than wide
)

// stopped stops playback with an error.
func stopped(s *player.State) {
	s.Status, s.Error = player.Stopped, "The server stopped sending the track."
}

// sidebarCoverScreen is the window showing the album grid, the cover in
// the sidebar, playing the second track of the snapshot's album s, its
// state changed by change if given.
func sidebarCoverScreen(s snapshotAlbum, change func(s *player.State)) func(t *testing.T) (*testApp, func()) {
	return func(t *testing.T) (*testApp, func()) {
		a := newLibraryTestApp(t)
		a.nav.Peek().Replace("/albums")
		st := queueState(s.find(t, a.lib.Peek()).Tracks, 1)
		if change != nil {
			change(&st)
		}
		a.setState(st)
		cur := a.settings.current.Peek()
		cur.SidebarCover = true
		a.settings.current.Set(cur)
		return a, withTrafficLights(a.view)
	}
}

// nowPlayingScreen is the window showing Now playing over the album page,
// playing track i of the snapshot's album s, its record changed by change
// if given: -1 plays the middle of the album's longest work, and -2 the
// last but one movement of its Harmoniemesse.
func nowPlayingScreen(s snapshotAlbum, i int, change func(al *library.Album)) func(t *testing.T) (*testApp, func()) {
	return func(t *testing.T) (*testApp, func()) {
		a := newLibraryTestApp(t)
		al := s.find(t, a.lib.Peek())
		switch i {
		case -1:
			g := slices.MaxFunc(al.Groups, func(x, y *library.WorkGroup) int { return len(x.Tracks) - len(y.Tracks) })
			i = slices.Index(al.Tracks, g.Tracks[len(g.Tracks)/2])
		case -2:
			j := slices.IndexFunc(al.Groups, func(g *library.WorkGroup) bool { return strings.Contains(g.Work, "Harmoniemesse") })
			g := al.Groups[j]
			i = slices.Index(al.Tracks, g.Tracks[len(g.Tracks)-2])
		}
		if change != nil {
			change(al)
		}
		a.nav.Peek().Replace("/album/" + al.ID)
		a.setState(queueState(al.Tracks, i))
		a.setNowPlaying(true, false)
		return a, withTrafficLights(a.view)
	}
}

// nowPlayingError is Now playing of the concerto's slow movement, stopped
// by an error.
func nowPlayingError(t *testing.T) (*testApp, func()) {
	a, view := nowPlayingScreen(albumConcerto, 1, nil)(t)
	st := a.play.state.Peek()
	stopped(&st)
	a.setState(st)
	return a, view
}

// Frames of Now playing on its way: growing out of the player bar's cover
// and out of the sidebar's, a quarter, half and three quarters of the way,
// and shrinking into the bar's cover half of the way. Its large cover and
// the page's covers have loaded before, as in the app they have once
// shown. TestFrames
// lets motions end, so these have a test of their own, which its -run
// pattern takes too:
//
//	ATTACCA_FRAMES="$PWD/build/frames" go test ./internal/app -run TestFramesNowPlayingMotion
//
// writes now-playing-<way>-<percent>-<appearance>.png.
func TestFramesNowPlayingMotion(t *testing.T) {
	dir := os.Getenv("ATTACCA_FRAMES")
	if dir == "" {
		t.Skip("set ATTACCA_FRAMES to a directory to render frames")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	playing := func(*player.State) {}
	ways := []struct {
		name     string
		setup    func(t *testing.T) (*testApp, func())
		percents []int
	}{
		{"open-bar", playerScreen(albumConcerto, playing), []int{25, 50, 75}},
		{"open-sidebar", sidebarCoverScreen(albumConcerto, nil), []int{25, 50, 75}},
		{"open-bar-wide", playerScreen(albumQuartets, playing), []int{25, 50, 75}},
		{"close-bar", playerScreen(albumConcerto, playing), []int{50}},
	}
	for _, w := range ways {
		for _, percent := range w.percents {
			name := fmt.Sprintf("now-playing-%s-%d", w.name, percent)
			t.Run(name, func(t *testing.T) {
				for _, dark := range []bool{false, true} {
					a, view := w.setup(t)
					tt := a.tester(t, view, windowWidth, windowHeight, ui.TesterOptions{Dark: dark})
					tt.SetScale(frameScale)
					a.settleCovers(t, tt)
					a.setNowPlaying(true, false)
					a.settleCovers(t, tt)
					button := "Cover"
					if strings.HasPrefix(w.name, "open") {
						a.setNowPlaying(false, false)
						a.settleCovers(t, tt)
						button = "Now playing"
					}
					tt.MoveTo(ui.Point{X: 1, Y: 1})
					if err := tt.Click(button); err != nil {
						t.Fatal(err)
					}
					// The click and Advance each end with a frame, a
					// refresh of 16 ms later.
					tt.Advance(motionNowPlaying*time.Duration(percent)/100 - 2*16*time.Millisecond)
					file := name + "-light.png"
					if dark {
						file = name + "-dark.png"
					}
					writePNG(t, filepath.Join(dir, file), tt.Image())
				}
			})
		}
	}
}
