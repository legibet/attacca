package app

import (
	"cmp"
	"slices"
	"testing"

	"github.com/legibet/attacca/internal/library"
	"github.com/legibet/attacca/internal/navidrome"
)

func init() {
	addFrames(
		// The composer with the most albums, and the performer with the most
		// roles.
		frameScreen{name: "composer", width: windowWidth, height: windowHeight,
			setup: entryScreen(ixComposers, func(l *library.Library) *library.Facet { return largestFacet(l.Composers) })},
		frameScreen{name: "composer-filter", width: windowWidth, height: windowHeight,
			setup: entryScreen(ixComposers, func(l *library.Library) *library.Facet { return largestFacet(l.Composers) }),
			act:   typeFilter("sym")},
		frameScreen{name: "performer", width: windowWidth, height: windowHeight,
			setup: entryScreen(ixPerformers, func(l *library.Library) *library.Facet {
				return slices.MaxFunc(l.Performers, func(x, y *library.Facet) int {
					return cmp.Or(cmp.Compare(len(x.Roles), len(y.Roles)), cmp.Compare(len(x.Albums), len(y.Albums)))
				})
			})},
		// The performer with the longest name and the most roles, with the
		// queue open in the smallest window.
		frameScreen{name: "performer-long-min", width: windowMinWidth, height: windowMinHeight,
			setup: func(t *testing.T) (*testApp, func()) {
				a, view := entryScreen(ixPerformers, func(l *library.Library) *library.Facet {
					return slices.MaxFunc(l.Performers, func(x, y *library.Facet) int {
						return cmp.Or(cmp.Compare(len(x.Name), len(y.Name)), cmp.Compare(len(x.Roles), len(y.Roles)))
					})
				})(t)
				a.setState(queueState(mixedQueue(t, a.lib.Peek())))
				a.toggleQueue()
				return a, view
			}},
	)
}

// entryScreen is the window showing the page of the snapshot's entry of
// index ix that pick chooses.
func entryScreen(ix int, pick func(l *library.Library) *library.Facet) func(t *testing.T) (*testApp, func()) {
	return func(t *testing.T) (*testApp, func()) {
		a := newLibraryTestApp(t)
		a.nav.Peek().Replace(entryPath(ix, facetKey(pick(a.lib.Peek()))))
		return a, withTrafficLights(a.view)
	}
}

// An entry's page is titled with its name, a performer's roles and its
// count, and shows its albums newest first. Its order and filter text are
// the visit's: a refresh and Back keep them, a fresh visit starts anew.
func TestEntryPage(t *testing.T) {
	path := entryPath(ixPerformers, "bohm")
	a, tt := browseApp(t, path)
	all := []string{"Symphony A", "Sonatas B", "Symphony C"}
	if !tt.HasText("Karl Böhm") || !tt.HasText("conductor · 2 albums") {
		t.Fatalf("Böhm's page shows %v", tt.Texts())
	}
	if got := shown(tt, all...); !slices.Equal(got, []string{"Symphony A", "Symphony C"}) {
		t.Errorf("Böhm's page shows %v", got)
	}
	newer, _ := tt.Find("Symphony C")
	older, _ := tt.Find("Symphony A")
	if newer.X >= older.X {
		t.Error("the page does not show the newest album first")
	}

	chooseMenu(t, tt, "Sort by Year", "Name")
	typeFilter("symphony c")(t, a, tt)
	a.settle(tt)
	if got := shown(tt, all...); !slices.Equal(got, []string{"Symphony C"}) || !tt.HasText("conductor · 1 album") {
		t.Errorf("the field narrows the page to %v", got)
	}

	a.setLibrary(library.New(browseEntries()))
	a.settle(tt)
	a.nav.Peek().Push("/album/al0")
	a.settle(tt)
	a.nav.Peek().Back()
	a.settle(tt)
	sortedBy := func(o string) bool { _, ok := tt.AccessNamed("Sort by " + o); return ok }
	if filterText(t, tt) != "symphony c" || !sortedBy("Name") || !slices.Equal(shown(tt, all...), []string{"Symphony C"}) {
		t.Errorf("after a refresh and Back the page shows %v", tt.Texts())
	}

	a.nav.Peek().Push("/home")
	a.nav.Peek().Push(path)
	a.settle(tt)
	if filterText(t, tt) != "" || !sortedBy("Year") || !slices.Equal(shown(tt, all...), []string{"Symphony A", "Symphony C"}) {
		t.Errorf("a fresh visit shows %v", tt.Texts())
	}
}

// An entry the library lacks, or loses in a refresh, says so, without a
// filter field.
func TestEntryNotInLibrary(t *testing.T) {
	a, tt := browseApp(t, entryPath(ixComposers, "bruckner"))
	if !tt.HasText("Anton Bruckner") || !slices.Equal(shown(tt, "Symphony A"), []string{"Symphony A"}) {
		t.Fatalf("Bruckner's page shows %v", tt.Texts())
	}
	albums, songs, artists := browseEntries()
	a.setLibrary(library.New(albums[1:], songs[1:], artists))
	a.settle(tt)
	if !tt.HasText("This composer is not on any album in the library.") || tt.HasText("Anton Bruckner") {
		t.Errorf("Bruckner's page without him shows %v", tt.Texts())
	}
	if _, ok := tt.AccessNamed("Filter"); ok || a.filterShown.Peek() {
		t.Error("the page of an entry the library lacks has a filter field")
	}
}

// An entry whose name holds a per cent sign has its filter field, and
// Edit › Filter knows it.
func TestEntryNameWithPercent(t *testing.T) {
	a := newTestApp(t)
	a.libState.Set(libraryState{configured: true})
	albums, songs, artists := browseEntries()
	albums[0].Genres = []navidrome.Genre{{Name: "100% Classics"}}
	a.setLibrary(library.New(albums, songs, artists))
	a.nav.Peek().Replace(entryPath(ixGenres, "100% Classics"))
	tt := a.window(t)
	a.settle(tt)
	if !tt.HasText("100% Classics") {
		t.Fatalf("the entry's page shows %v", tt.Texts())
	}
	if _, ok := tt.AccessNamed("Filter"); !ok || !a.filterShown.Peek() {
		t.Errorf("filter field %v, Edit › Filter enabled %v", ok, a.filterShown.Peek())
	}
}
