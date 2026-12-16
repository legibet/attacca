package app

import (
	"fmt"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/legibet/attacca/internal/library"
	"github.com/legibet/attacca/internal/navidrome"
)

// browseEntries are three albums with composers, performers of each kind,
// periods and a series:
//
//	al0 "Symphony A", 1970: Bruckner; Karl Böhm conducting the Wiener Philharmoniker; Romantic; The Originals
//	al1 "Sonatas B", 1980: Beethoven; Emil Gilels, piano; Classical Period
//	al2 "Symphony C", 1990: Beethoven; Karl Böhm conducting the Wiener Philharmoniker; Classical Period; The Originals
//
// The composers and Karl Böhm have sort names, family name first.
func browseEntries() ([]navidrome.Album, []navidrome.Song, []navidrome.Artist) {
	bruckner := navidrome.Participant{ID: "bruckner", Name: "Anton Bruckner"}
	beethoven := navidrome.Participant{ID: "beethoven", Name: "Ludwig van Beethoven"}
	bohm := navidrome.Participant{ID: "bohm", Name: "Karl Böhm"}
	vpo := navidrome.Participant{ID: "vpo", Name: "Wiener Philharmoniker", SubRole: "Orchestra"}
	gilels := navidrome.Participant{ID: "gilels", Name: "Emil Gilels", SubRole: "Piano"}
	orchestral := func(composer navidrome.Participant) navidrome.Participants {
		return navidrome.Participants{
			"albumartist": {bohm, vpo}, "composer": {composer},
			"conductor": {bohm}, "performer": {vpo},
		}
	}
	specs := []struct {
		name, period string
		series       []string
		participants navidrome.Participants
	}{
		{"Symphony A", "Romantic", []string{"The Originals"}, orchestral(bruckner)},
		{"Sonatas B", "Classical Period", nil, navidrome.Participants{
			"albumartist": {gilels}, "composer": {beethoven}, "performer": {gilels},
		}},
		{"Symphony C", "Classical Period", []string{"The Originals"}, orchestral(beethoven)},
	}
	var albums []navidrome.Album
	var songs []navidrome.Song
	for i, s := range specs {
		id := fmt.Sprintf("al%d", i)
		albums = append(albums, navidrome.Album{
			ID: id, Name: s.name,
			ReleaseDate:  fmt.Sprint(1970 + 10*i),
			Tags:         navidrome.Tags{"grouping": s.series},
			Participants: s.participants,
		})
		songs = append(songs, navidrome.Song{
			ID: "so" + id, AlbumID: id, Title: s.name, TrackNumber: 1, Duration: 60, Suffix: "flac",
			Tags: navidrome.Tags{"period": {s.period}}, Participants: s.participants,
		})
	}
	artists := []navidrome.Artist{
		{ID: "bruckner", Name: "Anton Bruckner", SortArtistName: "Bruckner, Anton"},
		{ID: "beethoven", Name: "Ludwig van Beethoven", SortArtistName: "Beethoven, Ludwig van"},
		{ID: "bohm", Name: "Karl Böhm", SortArtistName: "Böhm, Karl"},
		{ID: "vpo", Name: "Wiener Philharmoniker"},
	}
	return albums, songs, artists
}

// browseApp returns an app showing the library of browseEntries at path.
func browseApp(t *testing.T, path string) (*testApp, *ui.Tester) {
	t.Helper()
	a := newTestApp(t)
	a.libState.Set(libraryState{configured: true})
	a.setLibrary(library.New(browseEntries()))
	a.nav.Peek().Replace(path)
	tt := a.window(t)
	a.settle(tt)
	return a, tt
}

// shown reports which of names the window shows.
func shown(tt *ui.Tester, names ...string) []string {
	var out []string
	for _, n := range names {
		if tt.HasText(n) {
			out = append(out, n)
		}
	}
	return out
}

// filterText reads the filter field of the page shown.
func filterText(t *testing.T, tt *ui.Tester) string {
	t.Helper()
	f, ok := tt.AccessNamed("Filter")
	if !ok {
		t.Fatal("no filter field")
	}
	return f.Value
}

// The album page links its performers to their entries, and its series to
// the grid of the series.
func TestAlbumPageLinks(t *testing.T) {
	a, tt := browseApp(t, "/album/al1")
	if err := tt.Click("Emil Gilels"); err != nil {
		t.Fatal(err)
	}
	a.settle(tt)
	if got := a.nav.Peek().Path(); got != entryPath(ixPerformers, "gilels") {
		t.Errorf("the performer's link went to %s", got)
	}

	a.nav.Peek().Replace("/album/al0")
	a.settle(tt)
	// The series is a link within the value of its fact, which starts
	// where the value does.
	r, ok := tt.Find("The Originals")
	if !ok {
		t.Fatal("no series on the album page")
	}
	tt.ClickAt(ui.Point{X: r.X + 1, Y: r.Y + r.H/2})
	a.settle(tt)
	if a.nav.Peek().Path() != "/albums" || a.albums.series.Peek() != "The Originals" {
		t.Fatalf("the series link went to %s filtered by %q", a.nav.Peek().Path(), a.albums.series.Peek())
	}
	if got := shown(tt, "Symphony A", "Sonatas B", "Symphony C"); !slices.Equal(got, []string{"Symphony A", "Symphony C"}) {
		t.Errorf("the grid of the series shows %v", got)
	}
}

// A period filter and the sort apply together, in either order.
func TestAlbumFilterComposesWithSort(t *testing.T) {
	a, tt := browseApp(t, "/albums")
	chooseMenu(t, tt, "Sort by Name", "Year")
	chooseMenu(t, tt, "All albums", "Period", "Classical Period")
	a.settle(tt)
	if got := albumNames(a.albums.shown.Peek()); !slices.Equal(got, []string{"Symphony C", "Sonatas B"}) {
		t.Errorf("Classical Period by year: %v", got)
	}
	chooseMenu(t, tt, "Sort by Year", "Name")
	if got := albumNames(a.albums.shown.Peek()); !slices.Equal(got, []string{"Sonatas B", "Symphony C"}) {
		t.Errorf("Classical Period by name: %v", got)
	}
	if !tt.HasText("2 albums") {
		t.Error("the count is not of the albums filtered")
	}
}

// The filter field narrows the grid by the albums' names and people, with
// the sort and the filters; Escape empties it.
func TestFilterFieldNarrowsGrid(t *testing.T) {
	all := []string{"Symphony A", "Sonatas B", "Symphony C"}
	a, tt := browseApp(t, "/albums")
	for _, tc := range []struct {
		text  string
		want  []string
		count string
	}{
		{"symph", []string{"Symphony A", "Symphony C"}, "2 albums"},
		{"gilels", []string{"Sonatas B"}, "1 album"},
		{"bruckner bohm", []string{"Symphony A"}, "1 album"},
	} {
		typeFilter(tc.text)(t, a, tt)
		a.settle(tt)
		if got := shown(tt, all...); !slices.Equal(got, tc.want) {
			t.Errorf("%q shows %v, want %v", tc.text, got, tc.want)
		}
		if !tt.HasText(tc.count) {
			t.Errorf("%q: the count is not %s", tc.text, tc.count)
		}
		tt.Key(0, ui.KeyEscape)
		a.settle(tt)
		if got := shown(tt, all...); !slices.Equal(got, all) {
			t.Errorf("Escape after %q leaves %v", tc.text, got)
		}
	}

	typeFilter("beethoven")(t, a, tt)
	chooseMenu(t, tt, "Sort by Name", "Year")
	a.settle(tt)
	if got := albumNames(a.albums.shown.Peek()); !slices.Equal(got, []string{"Symphony C", "Sonatas B"}) {
		t.Errorf("beethoven by year: %v", got)
	}
	chooseMenu(t, tt, "All albums", "Period", "Romantic")
	a.settle(tt)
	if got := shown(tt, all...); len(got) != 0 || !tt.HasText("No albums match “beethoven”") {
		t.Errorf("beethoven in the Romantic period shows %v", got)
	}
	chooseMenu(t, tt, "Romantic", "Clear Filters")
	a.settle(tt)
	if got := shown(tt, all...); !slices.Equal(got, []string{"Sonatas B", "Symphony C"}) {
		t.Errorf("beethoven after Clear Filters shows %v", got)
	}
}

// Edit › Filter puts the focus in the field with its text selected, so
// that typing replaces it, also when the focus was there already.
func TestEditFilterSelectsText(t *testing.T) {
	a, tt := browseApp(t, "/albums")
	typeFilter("symph")(t, a, tt)
	tabTo(t, tt, "Symphony A")
	for _, text := range []string{"gilels", "sonatas"} {
		typeFilter(text)(t, a, tt)
		a.settle(tt)
		if got := filterText(t, tt); got != text {
			t.Errorf("typing %q gives %q", text, got)
		}
	}
}

// The text of the filter field is the page's: Back returns to it, while
// the album page has no field and Edit › Filter does nothing there.
func TestFilterFieldBelongsToPage(t *testing.T) {
	a, tt := browseApp(t, "/albums")
	typeFilter("sonatas")(t, a, tt)
	a.settle(tt)
	if err := tt.Click("Sonatas B"); err != nil {
		t.Fatal(err)
	}
	a.settle(tt)
	if a.nav.Peek().Path() != "/album/al1" {
		t.Fatalf("the card opened %s", a.nav.Peek().Path())
	}
	a.focusFilter()
	a.settle(tt)
	if a.filterShown.Peek() || tt.Focused("Filter") {
		t.Error("the album page has a filter field")
	}
	if err := tt.Click("Back"); err != nil {
		t.Fatal(err)
	}
	a.settle(tt)
	if got := filterText(t, tt); got != "sonatas" {
		t.Errorf("Back finds the field holding %q", got)
	}
	if got := shown(tt, "Sonatas B", "Symphony C"); !slices.Equal(got, []string{"Sonatas B"}) {
		t.Errorf("Back shows %v", got)
	}
}
