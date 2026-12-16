package app

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/legibet/attacca/internal/library"
	"github.com/legibet/attacca/internal/navidrome"
	"github.com/legibet/attacca/internal/player"
)

func init() {
	addFrames(
		frameScreen{name: "palette-empty", width: windowWidth, height: windowHeight, setup: albumsScreen, act: searchFor("")},
		frameScreen{name: "palette-kinds", width: windowWidth, height: windowHeight, setup: albumsScreen, act: searchFor("haydn")},
		frameScreen{name: "palette-all-kinds", width: windowWidth, height: windowHeight, setup: albumsScreen, act: searchFor("ber")},
		// The work the most albums hold.
		frameScreen{name: "palette-recordings", width: windowWidth, height: windowHeight, setup: albumsScreen,
			act: func(t *testing.T, a *testApp, tt *ui.Tester) { searchFor(mostRecorded(a.lib.Peek()))(t, a, tt) }},
		frameScreen{name: "palette-none", width: windowWidth, height: windowHeight, setup: albumsScreen, act: searchFor("xyzzy")},
		// The selection moved down by keys to the second work, with its
		// buttons.
		frameScreen{name: "palette-actions", width: windowWidth, height: windowHeight, setup: albumsScreen,
			act: func(t *testing.T, a *testApp, tt *ui.Tester) {
				searchFor("haydn")(t, a, tt)
				i := slices.IndexFunc(a.palette.results.Peek(), func(r library.SearchResult) bool { return r.Kind == library.SearchWork })
				if i < 0 {
					t.Fatal("no work for haydn")
				}
				for range i + 1 {
					tt.Key(0, ui.KeyDown)
				}
			}},
		frameScreen{name: "palette-min", width: windowMinWidth, height: windowMinHeight, setup: albumScreen(albumConcerto), act: searchFor("ber")},
	)
}

// searchFor opens the palette, as Edit › Search does, types query, and
// moves the pointer away.
func searchFor(query string) func(t *testing.T, a *testApp, tt *ui.Tester) {
	return func(t *testing.T, a *testApp, tt *ui.Tester) {
		t.Helper()
		a.openPalette()
		tt.Frame()
		tt.Type(query)
		tt.MoveTo(ui.Point{X: 1, Y: 1})
	}
}

// mostRecorded returns the name of the work the most albums hold.
func mostRecorded(lib *library.Library) string {
	albums := map[string]int{}
	best := ""
	for _, al := range lib.Albums {
		seen := map[string]bool{}
		for _, g := range al.Groups {
			if g.Work != "" && !seen[g.Work] {
				seen[g.Work] = true
				if albums[g.Work]++; albums[g.Work] > albums[best] {
					best = g.Work
				}
			}
		}
	}
	return best
}

// openPaletteWith returns an app showing paletteLibrary with the palette
// opened, as Edit › Search does, and query typed in it.
func openPaletteWith(t *testing.T, query string) (*testApp, *ui.Tester) {
	t.Helper()
	a, tt := menuApp(t, "/albums")
	a.openPalette()
	tt.Frame()
	if !a.palette.open.Peek() || !tt.Focused("Search") {
		t.Fatal("the palette does not open with the focus in its field")
	}
	tt.Type(query)
	return a, tt
}

// selectKind moves the palette's selection with Down to its first result
// of kind.
func selectKind(t *testing.T, a *testApp, tt *ui.Tester, kind library.SearchKind) {
	t.Helper()
	i := slices.IndexFunc(a.palette.results.Peek(), func(r library.SearchResult) bool { return r.Kind == kind })
	if i < 0 {
		t.Fatalf("no result of kind %d for %q", kind, a.palette.query.Peek())
	}
	for range i {
		tt.Key(0, ui.KeyDown)
	}
}

// Enter opens the page of the result selected: the album of an album, a
// work or a track, with the work or the track in view, and the entry's
// page of a person or a label.
func TestPaletteEnterOpensResult(t *testing.T) {
	for _, tc := range []struct {
		query string
		kind  library.SearchKind
		path  string
		// row is a text the opened page shows
		row string
	}{
		{"soirees", library.SearchAlbum, "/album/al2", "Toccatina"},
		{"romances", library.SearchWork, "/album/al1", "Three Romances, Op. 22"},
		{"scherzo", library.SearchTrack, "/album/al1", "II. Scherzo"},
		{"clara", library.SearchComposer, "/composer/cm", ""},
		{"haebler", library.SearchPerformer, "/performer/pf", ""},
		{"hyper", library.SearchLabel, "/label/Hyperion", ""},
	} {
		t.Run(tc.query, func(t *testing.T) {
			a, tt := openPaletteWith(t, tc.query)
			selectKind(t, a, tt, tc.kind)
			tt.Key(0, ui.KeyEnter)
			a.settle(tt)
			if got := a.nav.Peek().Path(); got != tc.path {
				t.Errorf("Enter opened %q, want %q", got, tc.path)
			}
			if a.palette.open.Peek() {
				t.Error("the palette stays open")
			}
			if tc.row != "" && !tt.HasText(tc.row) {
				t.Errorf("the page does not show %q", tc.row)
			}
		})
	}
}

// A click on a result opens it.
func TestPaletteClickOpensResult(t *testing.T) {
	a, tt := openPaletteWith(t, "soirees")
	if err := tt.Click("Soirées musicales"); err != nil {
		t.Fatal(err)
	}
	a.settle(tt)
	if got := a.nav.Peek().Path(); got != "/album/al2" || a.palette.open.Peek() {
		t.Errorf("a click opened %q, palette open %v", got, a.palette.open.Peek())
	}
}

// Cmd+Enter plays the result selected: a work queues its album from the
// work's first track, as a click on its heading does.
func TestPaletteCmdEnterPlays(t *testing.T) {
	a, tt := openPaletteWith(t, "romances")
	selectKind(t, a, tt, library.SearchWork)
	tt.Key(ui.Cmd, ui.KeyEnter)
	a.waitState(t, func(s player.State) bool { return len(s.Rows) == 4 })
	if got := a.play.state.Peek().Current.TrackID; got != "al1-2" {
		t.Errorf("playing %s, want the work's first track al1-2", got)
	}
	if a.palette.open.Peek() {
		t.Error("the palette stays open")
	}
}

// The selected result's buttons queue it, and the palette stays open
// with the focus in its field.
func TestPaletteButtonsQueue(t *testing.T) {
	a, tt := openPaletteWith(t, "notturno")
	if err := tt.Click("Add to queue"); err != nil {
		t.Fatal(err)
	}
	a.waitState(t, func(s player.State) bool { return len(s.Rows) == 1 })
	if got := a.queuedTracks(); !slices.Equal(got, []string{"al2-5"}) {
		t.Errorf("queued %v", got)
	}
	if !a.palette.open.Peek() || !tt.Focused("Search") {
		t.Error("the palette closed, or its field lost the focus")
	}
}

// The pointer selects the result it moves over, and typing selects the
// first result again.
func TestPalettePointerSelects(t *testing.T) {
	a, tt := openPaletteWith(t, "op")
	if len(a.palette.results.Peek()) < 2 {
		t.Fatalf("%d results", len(a.palette.results.Peek()))
	}
	name, _ := resultText(a.palette.results.Peek()[1], func(string) bool { return true })
	pointAt(t, tt, name)
	tt.Frame()
	if a.palette.selected.Peek() != 1 || !hasLabel(tt, "Play next") {
		t.Errorf("selected %d under the pointer, want 1", a.palette.selected.Peek())
	}
	tt.Type(".")
	if a.palette.selected.Peek() != 0 {
		t.Errorf("selected %d after typing, want 0", a.palette.selected.Peek())
	}
}

// Space types a space in the palette's field, rather than playing.
func TestPaletteSpaceTypes(t *testing.T) {
	a, tt := openPaletteWith(t, "three")
	a.player.Add([]string{"al1-0"})
	a.flush(t)
	tt.Key(0, ui.KeySpace)
	tt.Type(" rom")
	a.flush(t)
	if got := a.palette.query.Peek(); got != "three rom" {
		t.Errorf("query %q, want %q", got, "three rom")
	}
	if st := a.play.state.Peek(); st.Status != player.Stopped || st.Error != "" {
		t.Errorf("Space in the field started playback: %v, %q", st.Status, st.Error)
	}
}

// Escape and a click outside close the palette, which opens again with
// its query.
func TestPaletteCloses(t *testing.T) {
	a, tt := openPaletteWith(t, "op")
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.palette.open.Peek() {
		t.Error("Escape leaves the palette open")
	}
	a.openPalette()
	tt.Frame()
	if !tt.Focused("Search") || !tt.HasText("Three Romances, Op. 22") {
		t.Error("the palette opens again without its query")
	}
	tt.ClickAt(ui.Point{X: windowWidth - 20, Y: windowHeight - 20})
	tt.Frame()
	if a.palette.open.Peek() {
		t.Error("a click outside leaves the palette open")
	}
}

// The palette, opened from the menu, gives the focus back as it closes:
// the next Tab moves on from where it was. With nothing focused before,
// Space plays again once it closed.
func TestPaletteGivesFocusBack(t *testing.T) {
	a, tt := menuApp(t, "/albums")
	tabTo(t, tt, "Composers")
	a.openPalette() // as Edit › Search does
	tt.Frame()
	if !tt.Focused("Search") {
		t.Fatal("the palette's field does not have the focus")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.palette.open.Peek() || !tt.Focused("Composers") {
		t.Fatalf("closing the palette leaves the focus elsewhere (open %v)", a.palette.open.Peek())
	}
	tt.Key(0, ui.KeyTab)
	if !tt.Focused("Performers") {
		t.Error("Tab after the palette closed does not move on from where the focus was")
	}

	a.player.Add([]string{"al1-0"})
	tt.Key(0, ui.KeyEscape) // nothing focused
	a.openPalette()
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	a.flush(t)
	tt.Key(0, ui.KeySpace)
	if !a.triedToPlay(t) {
		t.Error("Space after the palette closed does not play")
	}
}

// Search in the sidebar opens the palette, from the pointer and from the
// keys, and is never the current page; closing the palette gives the
// focus back to it when the keys opened it.
func TestSidebarSearchOpensPalette(t *testing.T) {
	a, tt := menuApp(t, "/albums")
	search := func() ui.AccessInfo {
		for _, n := range tt.AccessAll() {
			if n.Name == "Search" && n.KeyShortcuts != "" {
				return n
			}
		}
		t.Fatal("no Search in the sidebar")
		return ui.AccessInfo{}
	}
	row := search()
	tt.ClickAt(ui.Point{X: row.Bounds.X + row.Bounds.W/2, Y: row.Bounds.Y + row.Bounds.H/2})
	tt.Frame()
	if !a.palette.open.Peek() || a.nav.Peek().Path() != "/albums" {
		t.Fatalf("a click on Search: palette open %v, on %s", a.palette.open.Peek(), a.nav.Peek().Path())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if row := search(); row.Current != ui.CurrentNone {
		t.Error("Search shows as the current page")
	}

	tt.Key(0, ui.KeyEscape) // nothing focused
	tt.Key(0, ui.KeyTab)
	if row := search(); !row.Focused {
		t.Fatal("Tab does not start at Search")
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if !a.palette.open.Peek() {
		t.Fatal("Return on Search does not open the palette")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if row := search(); a.palette.open.Peek() || !row.Focused {
		t.Errorf("closing the palette leaves the focus elsewhere (open %v)", a.palette.open.Peek())
	}
}

// The results grow with what the query finds: each shows whole.
func TestPaletteResultsGrow(t *testing.T) {
	a, tt := openPaletteWith(t, "toccatina")
	a.palette.query.Set("op")
	tt.Frame()
	list, _ := tt.Find("Results")
	for _, r := range a.palette.results.Peek() {
		name, _ := resultText(r, func(string) bool { return true })
		if row, ok := tt.Find(name); !ok || row.Y+row.H > list.Y+list.H {
			t.Errorf("%q does not show whole in %+v: %+v", name, list, row)
		}
	}
}

// The results follow a new copy of the library under the open palette.
func TestPaletteFollowsLibrary(t *testing.T) {
	a, tt := openPaletteWith(t, "notturno")
	albums, songs := paletteEntries()
	songs[5].Title, songs[5].Tags = "Nocturne", navidrome.Tags{"work": {"Nocturne"}}
	a.setLibrary(library.New(albums, songs, nil))
	tt.Frame()
	if tt.HasText("Notturno") || !tt.HasText("No results for “notturno”") {
		t.Errorf("the palette shows %v", tt.Texts())
	}
}

// A result's line shortens to whole names, keeping the count of the rest
// and the year: first naming fewer performers, then leaving out the
// composer, which recordings of one work share.
func TestResultLineShortens(t *testing.T) {
	credits := []library.Credit{
		{Name: "Wiener Philharmoniker"},
		{Name: "Karl Böhm"},
		{Name: "Walter Barylli"},
	}
	g := &library.WorkGroup{
		Work:     "Variations on a Theme by Joseph Haydn",
		Tracks:   []*library.Track{{Composers: []library.Artist{{Name: "Johannes Brahms"}}}},
		Credits:  credits,
		Recorded: library.YearRange{From: 1977, To: 1977},
	}
	r := library.SearchResult{Kind: library.SearchWork, Group: g}
	for _, tc := range []struct {
		width int
		want  string
	}{
		{100, "Johannes Brahms · Wiener Philharmoniker, Karl Böhm +1 more · 1977"},
		{60, "Johannes Brahms · Wiener Philharmoniker +2 more · 1977"},
		{47, "Wiener Philharmoniker, Karl Böhm +1 more · 1977"},
		{36, "Wiener Philharmoniker +2 more · 1977"},
	} {
		_, got := resultText(r, func(s string) bool { return len([]rune(s)) <= tc.width })
		if got != tc.want {
			t.Errorf("in %d: %q, want %q", tc.width, got, tc.want)
		}
	}
}

// Space plays and pauses on a result's button, which Return clicks.
func TestPaletteSpaceOnButtonPlays(t *testing.T) {
	a, tt := openPaletteWith(t, "notturno")
	a.player.Add([]string{"al1-0"})
	a.flush(t)
	tabTo(t, tt, "Add to queue")
	tt.Key(0, ui.KeySpace)
	played := a.triedToPlay(t)
	if got := a.queuedTracks(); !slices.Equal(got, []string{"al1-0"}) {
		t.Errorf("Space on Add to queue queued %v", got)
	}
	if !played {
		t.Error("Space on Add to queue does not reach the player")
	}
}
