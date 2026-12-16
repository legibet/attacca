package app

import (
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/legibet/attacca/internal/library"
)

func init() {
	addFrames(
		// Four albums added a day apart, the latest first.
		frameScreen{name: "favorites", width: windowWidth, height: windowHeight, setup: func(t *testing.T) (*testApp, func()) {
			a, view := favoritesScreen(t)
			clearFavorites(a)
			day := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
			for i, al := range a.home.added.Peek()[:4] {
				a.setFavorite(al.ID, true, day.AddDate(0, 0, i))
			}
			return a, view
		}},
		// The snapshot's favorites and twelve more, added at once.
		frameScreen{name: "favorites-filter", width: windowWidth, height: windowHeight, setup: func(t *testing.T) (*testApp, func()) {
			a, view := favoritesScreen(t)
			for _, al := range a.home.added.Peek()[:12] {
				a.setFavorite(al.ID, true, testEpoch)
			}
			return a, view
		}, act: typeFilter("b")},
		frameScreen{name: "favorites-empty", width: windowWidth, height: windowHeight, setup: func(t *testing.T) (*testApp, func()) {
			a, view := favoritesScreen(t)
			clearFavorites(a)
			return a, view
		}},
	)
}

// favoritesScreen is the window showing Favorites of the snapshot.
func favoritesScreen(t *testing.T) (*testApp, func()) {
	a := newLibraryTestApp(t)
	a.nav.Peek().Replace("/favorites")
	return a, withTrafficLights(a.view)
}

// clearFavorites removes every album from the favorites.
func clearFavorites(a *testApp) {
	for _, al := range a.lib.Peek().Favorites() {
		a.setFavorite(al.ID, false, time.Time{})
	}
}

// Favorites is the grid of the favorite albums, the most recently added
// first, with a filter field while it has any, and follows the hearts and
// the library shown.
func TestFavoritesPage(t *testing.T) {
	a, tt := browseApp(t, "/favorites")
	all := []string{"Symphony A", "Sonatas B", "Symphony C"}
	if !tt.HasText("No favorites") || tt.HasText("Sort by") {
		t.Errorf("Favorites without any shows %v", tt.Texts())
	}
	if _, ok := tt.AccessNamed("Filter"); ok || a.filterShown.Peek() {
		t.Error("Favorites without any has a filter field")
	}

	a.setFavorite("al0", true, testEpoch)
	a.setFavorite("al2", true, testEpoch.Add(time.Hour))
	a.settle(tt)
	if got := shown(tt, all...); !slices.Equal(got, []string{"Symphony A", "Symphony C"}) || !tt.HasText("2 albums") {
		t.Fatalf("Favorites shows %v", tt.Texts())
	}
	latest, _ := tt.Find("Symphony C")
	earlier, _ := tt.Find("Symphony A")
	if latest.X >= earlier.X {
		t.Error("the album added last does not come first")
	}
	typeFilter("symphony c")(t, a, tt)
	a.settle(tt)
	if got := shown(tt, all...); !slices.Equal(got, []string{"Symphony C"}) || !tt.HasText("1 album") {
		t.Errorf("the field narrows Favorites to %v", got)
	}

	// A refresh brings the server's favorites; the visit keeps its text.
	albums, songs, artists := browseEntries()
	albums[2].Starred, albums[2].StarredAt = true, testEpoch
	albums[1].Starred, albums[1].StarredAt = true, testEpoch
	a.setLibrary(library.New(albums, songs, artists))
	a.settle(tt)
	if got := shown(tt, all...); !slices.Equal(got, []string{"Symphony C"}) || filterText(t, tt) != "symphony c" {
		t.Errorf("after a refresh Favorites shows %v", got)
	}
	tt.Key(0, ui.KeyEscape)
	a.settle(tt)
	if got := shown(tt, all...); !slices.Equal(got, []string{"Sonatas B", "Symphony C"}) {
		t.Errorf("after a refresh Favorites holds %v", got)
	}

	a.setFavorite("al1", false, time.Time{})
	a.setFavorite("al2", false, time.Time{})
	a.settle(tt)
	if !tt.HasText("No favorites") || len(shown(tt, all...)) > 0 {
		t.Errorf("Favorites emptied shows %v", tt.Texts())
	}
	if _, ok := tt.AccessNamed("Filter"); ok || a.filterShown.Peek() {
		t.Error("Favorites emptied keeps its filter field")
	}
}
