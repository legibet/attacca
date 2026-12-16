package app

import (
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func init() {
	addFrames(
		frameScreen{name: "home", width: windowWidth, height: windowHeight, setup: homeScreen},
		frameScreen{name: "home-unplayed", width: windowWidth, height: windowHeight, setup: func(t *testing.T) (*testApp, func()) {
			a, view := homeScreen(t)
			for _, al := range a.lib.Peek().Albums {
				al.LastPlayed = time.Time{}
			}
			a.playsRev.Set(a.playsRev.Peek() + 1)
			return a, view
		}},
		frameScreen{name: "home-min", width: windowMinWidth, height: windowMinHeight, setup: func(t *testing.T) (*testApp, func()) {
			a, view := homeScreen(t)
			a.setState(queueState(mixedQueue(t, a.lib.Peek())))
			a.toggleQueue()
			return a, view
		}},
	)
}

// homeScreen is the window showing Home of the snapshot.
func homeScreen(t *testing.T) (*testApp, func()) {
	a := newLibraryTestApp(t)
	a.nav.Peek().Replace("/home")
	return a, withTrafficLights(a.view)
}

// Home leaves out Recently played until an album has been played, then
// shows it first.
func TestHomeRecentlyPlayed(t *testing.T) {
	a, tt := browseApp(t, "/home")
	if tt.HasText("Recently played") || !tt.HasText("Recently added") || !tt.HasText("Explore") {
		t.Fatalf("Home before any play shows %v", tt.Texts())
	}
	a.recordPlay("soal1", time.Now())
	a.settle(tt)
	if !tt.HasText("Recently played") {
		t.Fatal("Recently played does not show after a play")
	}
	if got := albumNames(a.home.played.Peek()); !slices.Equal(got, []string{"Sonatas B"}) {
		t.Errorf("Recently played holds %v", got)
	}
}

// homeWindow mounts the window on Home with a library of n albums.
func homeWindow(t *testing.T, n int) (*testApp, *ui.Tester) {
	t.Helper()
	a := newTestApp(t)
	a.libState.Set(libraryState{configured: true})
	a.setLibrary(fakeLibrary(n))
	a.nav.Peek().Replace("/home")
	tt := a.window(t)
	a.settle(tt)
	return a, tt
}

// Explore keeps its selection as a refresh brings a new copy of the
// library, and its button draws another.
func TestExploreKeepsSelection(t *testing.T) {
	a, tt := homeWindow(t, 60)
	before := a.home.explored.Peek()
	a.setLibrary(fakeLibrary(60))
	a.settle(tt)
	if got, want := albumNames(a.home.explored.Peek()), albumNames(before); !slices.Equal(got, want) {
		t.Errorf("after a refresh Explore holds %v, held %v", got[:4], want[:4])
	}
	if slices.Equal(albumNames(before), albumNames(fakeLibrary(60).Albums)) {
		t.Error("Explore is in the library's order")
	}
	if err := tt.Click("Draw another selection"); err != nil {
		t.Fatal(err)
	}
	a.settle(tt)
	if slices.Equal(albumNames(a.home.explored.Peek()), albumNames(before)) {
		t.Error("the button did not draw another selection")
	}
}

// A row holds as many cards as fit the page, a little smaller than the
// grid's, and is one stop of Tab, the arrows moving along it.
func TestHomeRowCardsAndKeys(t *testing.T) {
	a, tt := homeWindow(t, 60)
	added := a.home.added.Peek()
	cols, _ := gridColumns(windowWidth-sidebarDefaultWidth-2*pagePadding, homeCardMinWidth)
	// Explore may show any album, so the row is told by where its first
	// card is.
	first, _ := tt.Find(added[0].Name)
	inRow := func(name string) bool {
		r, ok := tt.Find(name)
		return ok && r.Y == first.Y
	}
	if !inRow(added[cols-1].Name) || inRow(added[cols].Name) {
		t.Errorf("Recently added does not show %d albums", cols)
	}
	if grid, _ := gridColumns(windowWidth-sidebarDefaultWidth-2*pagePadding, cardWidthMedium); cols <= grid {
		t.Errorf("Home shows %d cards a row, the grid %d", cols, grid)
	}

	tabTo(t, tt, added[0].Name)
	press(tt, ui.KeyRight, ui.KeyRight)
	if !tt.Focused(added[2].Name) {
		t.Errorf("Right twice does not reach %s", added[2].Name)
	}
	press(tt, ui.KeyEnd)
	if !tt.Focused(added[cols-1].Name) {
		t.Errorf("End does not reach %s", added[cols-1].Name)
	}
	press(tt, ui.KeyTab)
	if !tt.Focused("Draw another selection") {
		t.Error("Tab does not leave the row")
	}
	tt.Key(ui.Shift, ui.KeyTab)
	tt.Frame()
	if !tt.Focused(added[cols-1].Name) {
		t.Error("Shift+Tab does not return to the card focused last")
	}
	press(tt, ui.KeyEnter)
	a.settle(tt)
	if got := a.nav.Peek().Path(); got != "/album/"+added[cols-1].ID {
		t.Errorf("Return opened %s", got)
	}
}

// Home's links open the grid in their order with its filters and filter
// field cleared, its albums sorted as they stand.
func TestShowAllOpensGrid(t *testing.T) {
	a, tt := browseApp(t, "/albums")
	chooseMenu(t, tt, "All albums", "Period", "Romantic")
	typeFilter("sym")(t, a, tt)
	a.nav.Peek().Push("/home")
	a.settle(tt)
	if err := tt.Click("Show all"); err != nil {
		t.Fatal(err)
	}
	a.settle(tt)
	if got := shown(tt, "Symphony A", "Sonatas B", "Symphony C"); len(got) != 3 {
		t.Errorf("Show all shows %v", got)
	}
	if got := filterText(t, tt); got != "" {
		t.Errorf("the field holds %q", got)
	}
	if a.albums.sort.Peek() != sortRecentlyAdded {
		t.Errorf("Show all of Recently added sorts by %v", a.albums.sort.Peek())
	}

	// The grid sorted by Recently played does not follow a play, but the
	// link shows it. The plays are a second apart: two readings of the
	// clock in a row can be equal on Windows.
	start := time.Now()
	for i, track := range []string{"soal1", "soal2"} {
		a.nav.Peek().Push("/home")
		a.recordPlay(track, start.Add(time.Duration(i)*time.Second))
		a.settle(tt)
		if err := tt.Click("Show all"); err != nil {
			t.Fatal(err)
		}
		a.settle(tt)
		if got := a.albums.shown.Peek()[0].ID; "so"+got != track {
			t.Errorf("after a play of %s the grid starts with %s", track, got)
		}
	}
}
