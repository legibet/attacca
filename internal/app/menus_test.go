package app

import (
	"fmt"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/legibet/attacca/internal/library"
	"github.com/legibet/attacca/internal/navidrome"
	"github.com/legibet/attacca/internal/player"
)

// paletteEntries are two albums of Clara Schumann's music played by Ingrid
// Haebler: al1 her trio's two movements and two of her romances, al2 two
// single pieces and a barcode.
func paletteEntries() ([]navidrome.Album, []navidrome.Song) {
	composer := navidrome.Participant{ID: "cm", Name: "Clara Schumann"}
	pianist := navidrome.Participant{ID: "pf", Name: "Ingrid Haebler", SubRole: "Piano"}
	people := navidrome.Participants{"albumartist": {pianist}, "composer": {composer}, "performer": {pianist}}
	albums := []navidrome.Album{
		{ID: "al1", Name: "Piano Trio and Romances", Participants: people,
			Tags: navidrome.Tags{"recordlabel": {"Hyperion"}}},
		{ID: "al2", Name: "Soirées musicales", Participants: people,
			Tags: navidrome.Tags{"recordlabel": {"Hyperion"}, "barcode": {"0034571281234"}}},
	}
	var songs []navidrome.Song
	add := func(album, work, title string) {
		songs = append(songs, navidrome.Song{
			ID: fmt.Sprintf("%s-%d", album, len(songs)), AlbumID: album, Title: title, TrackNumber: len(songs) + 1,
			Duration: 60, Suffix: "flac", Tags: navidrome.Tags{"work": {work}}, Participants: people,
		})
	}
	add("al1", "Piano Trio in G minor, Op. 17", "Piano Trio in G minor, Op. 17: I. Allegro moderato")
	add("al1", "Piano Trio in G minor, Op. 17", "Piano Trio in G minor, Op. 17: II. Scherzo")
	add("al1", "Three Romances, Op. 22", "Three Romances, Op. 22: I. Andante molto")
	add("al1", "Three Romances, Op. 22", "Three Romances, Op. 22: II. Allegretto")
	add("al2", "Toccatina", "Toccatina")
	add("al2", "Notturno", "Notturno")
	return albums, songs
}

func paletteLibrary() *library.Library {
	albums, songs := paletteEntries()
	return library.New(albums, songs, nil)
}

// menuApp returns an app showing paletteLibrary at path.
func menuApp(t *testing.T, path string) (*testApp, *ui.Tester) {
	t.Helper()
	a := newTestApp(t)
	a.libState.Set(libraryState{configured: true})
	a.setLibrary(paletteLibrary())
	a.nav.Peek().Replace(path)
	tt := a.window(t)
	a.settle(tt)
	return a, tt
}

// choose opens the context menu of the element named target and chooses
// item.
func choose(t *testing.T, tt *ui.Tester, target, item string) {
	t.Helper()
	if err := tt.RightClick(target); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem(item); err != nil {
		t.Fatalf("%s in %q: %v", item, tt.Menu(), err)
	}
}

// An album's menu queues it and makes it a favorite.
func TestAlbumMenu(t *testing.T) {
	a, tt := menuApp(t, "/albums")
	choose(t, tt, "Soirées musicales", "Play Next")
	a.waitState(t, func(s player.State) bool { return len(s.Rows) == 2 })
	if got := a.queuedTracks(); !slices.Equal(got, []string{"al2-4", "al2-5"}) {
		t.Errorf("queued %v", got)
	}
	choose(t, tt, "Soirées musicales", "Add to Favorites")
	if !a.starred("al2") {
		t.Error("Add to Favorites leaves the album out of the favorites")
	}
	choose(t, tt, "Soirées musicales", "Remove from Favorites")
	if a.starred("al2") {
		t.Error("Remove from Favorites leaves the album a favorite")
	}
}

// The album page's More button opens the album's menu, and its heart says
// what it does.
func TestMoreMenuIsAlbumMenu(t *testing.T) {
	a, tt := menuApp(t, "/album/al1")
	if err := tt.Click("More"); err != nil {
		t.Fatal(err)
	}
	want := []string{"Play", "Play Next", "Add to Queue", "-", "Add to Favorites", "Get Info"}
	if got := tt.Menu(); !slices.Equal(got, want) {
		t.Errorf("More shows %q, want %q", got, want)
	}
	tt.Key(0, ui.KeyEscape)
	if err := tt.Click("Add to favorites"); err != nil {
		t.Fatal(err)
	}
	a.settle(tt)
	if !a.starred("al1") || !hasLabel(tt, "Remove from favorites") {
		t.Error("the heart does not make the album a favorite, or does not say it removes it now")
	}
}

// hasLabel reports whether an element of the window is named name.
func hasLabel(tt *ui.Tester, name string) bool {
	_, ok := tt.AccessNamed(name)
	return ok
}

// A work heading's Play queues the album from the work, and a movement's
// Add to Queue appends that movement.
func TestTrackMenus(t *testing.T) {
	a, tt := menuApp(t, "/album/al1")
	choose(t, tt, "II. Scherzo", "Add to Queue")
	a.waitState(t, func(s player.State) bool { return len(s.Rows) == 1 })
	if got := a.queuedTracks(); !slices.Equal(got, []string{"al1-1"}) {
		t.Errorf("queued %v", got)
	}
	choose(t, tt, "Play Three Romances, Op. 22", "Play")
	a.waitState(t, func(s player.State) bool { return len(s.Rows) == 4 })
	if got := a.play.state.Peek().Current.TrackID; got != "al1-2" {
		t.Errorf("playing %s, want the work's first track al1-2", got)
	}
}

// Add to Favorites, chosen after the album became a favorite while the
// menu showed, does not remove it.
func TestFavoriteItemKeepsItsMeaning(t *testing.T) {
	a, tt := menuApp(t, "/albums")
	if err := tt.RightClick("Soirées musicales"); err != nil {
		t.Fatal(err)
	}
	a.heart("al2")
	if err := tt.ChooseMenuItem("Add to Favorites"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.starred("al2") {
		t.Error("Add to Favorites removed the album from the favorites")
	}
}

// A choice in a movement's menu acts on that movement when a new copy of
// the library moves its row while the menu shows.
func TestTrackMenuFollowsItsRow(t *testing.T) {
	a, tt := menuApp(t, "/album/al1")
	if err := tt.RightClick("II. Scherzo"); err != nil {
		t.Fatal(err)
	}
	// A piece now opens the album, before the trio.
	albums, songs := paletteEntries()
	prelude := songs[0]
	prelude.ID, prelude.Title, prelude.TrackNumber = "al1-prelude", "Prelude", 0
	prelude.Tags = navidrome.Tags{"work": {"Prelude"}}
	a.setLibrary(library.New(albums, append([]navidrome.Song{prelude}, songs...), nil))
	if err := tt.ChooseMenuItem("Add to Queue"); err != nil {
		t.Fatal(err)
	}
	a.waitState(t, func(s player.State) bool { return len(s.Rows) > 0 })
	if got := a.queuedTracks(); !slices.Equal(got, []string{"al1-1"}) {
		t.Errorf("queued %v, want the Scherzo al1-1", got)
	}
}
