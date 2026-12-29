package app

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"github.com/legibet/attacca/internal/library"
	"github.com/legibet/attacca/internal/navidrome"
)

func init() {
	addFrames(
		frameScreen{name: "composers", width: windowWidth, height: windowHeight, setup: indexScreen("/composers")},
		frameScreen{name: "composers-filter", width: windowWidth, height: windowHeight, setup: indexScreen("/composers"), act: typeFilter("jo")},
		frameScreen{name: "composers-filter-none", width: windowWidth, height: windowHeight, setup: indexScreen("/composers"), act: typeFilter("xyzzy")},
		frameScreen{name: "composers-by-albums", width: windowWidth, height: windowHeight, setup: indexScreen("/composers"),
			act: func(t *testing.T, a *testApp, tt *ui.Tester) { chooseMenu(t, tt, "Sort by Name", "Number of albums") }},
		frameScreen{name: "performers", width: windowWidth, height: windowHeight, setup: indexScreen("/performers")},
		frameScreen{name: "performers-wide", width: 1728, height: 1000, setup: indexScreen("/performers")},
		frameScreen{name: "performers-conductors", width: windowWidth, height: windowHeight, setup: indexScreen("/performers"),
			act: func(t *testing.T, a *testApp, tt *ui.Tester) { chooseMenu(t, tt, "All performers", "Conductors") }},
		// The smallest window with the queue open, where the kind control
		// shrinks to "All", and, a kind chosen, to its icon.
		frameScreen{name: "performers-min", width: windowMinWidth, height: windowMinHeight, setup: indexQueueScreen("/performers")},
		frameScreen{name: "performers-filter-min", width: windowMinWidth, height: windowMinHeight, setup: indexQueueScreen("/performers"),
			act: func(t *testing.T, a *testApp, tt *ui.Tester) {
				chooseMenu(t, tt, "All performers", "Conductors")
				typeFilter("karl")(t, a, tt)
			}},
		frameScreen{name: "genres", width: windowWidth, height: windowHeight, setup: indexScreen("/genres")},
		frameScreen{name: "labels", width: windowWidth, height: windowHeight, setup: indexScreen("/labels")},
	)
}

// indexScreen is the window showing the snapshot's index at path.
func indexScreen(path string) func(t *testing.T) (*testApp, func()) {
	return func(t *testing.T) (*testApp, func()) {
		a := newLibraryTestApp(t)
		a.nav.Replace(path)
		return a, withTrafficLights(a.view)
	}
}

// indexQueueScreen is indexScreen with the queue panel open, playing
// mixedQueue.
func indexQueueScreen(path string) func(t *testing.T) (*testApp, func()) {
	return func(t *testing.T) (*testApp, func()) {
		a, view := indexScreen(path)(t)
		a.setState(queueState(mixedQueue(t, a.lib.Peek())))
		a.toggleQueue()
		return a, view
	}
}

// labelsWindow mounts the window on Labels, with a library of n albums,
// each of its own label, "Label 000" on.
func labelsWindow(t *testing.T, n int) (*testApp, *ui.Tester) {
	t.Helper()
	a := newTestApp(t)
	a.libState.Set(libraryState{configured: true})
	a.setLibrary(labelsLibrary(n))
	a.nav.Replace("/labels")
	tt := a.window(t)
	a.settle(tt)
	return a, tt
}

// labelsLibrary returns a library of n albums, each of its own label.
func labelsLibrary(n int) *library.Library {
	names := make([]string, n)
	for i := range names {
		names[i] = fmt.Sprintf("Album %03d", i)
	}
	albums, songs := fakeEntries(names...)
	for i := range albums {
		albums[i].Tags = navidrome.Tags{"recordlabel": {fmt.Sprintf("Label %03d", i)}}
	}
	return library.New(albums, songs, nil)
}

// kindLabel names the Performers page's kind control as it is.
func (ta *testApp) kindLabel() string {
	for _, k := range performerKinds {
		if k.kind == ta.indexes[ixPerformers].kind.Peek() {
			return k.label
		}
	}
	return "All performers"
}

// The kind control of Performers shows exactly the performers of that
// kind.
func TestPerformersFilterByKind(t *testing.T) {
	a, tt := browseApp(t, "/performers")
	all := []string{"Karl Böhm", "Wiener Philharmoniker", "Emil Gilels"}
	if got := shown(tt, all...); !slices.Equal(got, all) {
		t.Fatalf("Performers shows %v", got)
	}
	for _, tc := range []struct{ kind, want, count string }{
		{"Conductors", "Karl Böhm", "1 conductor"},
		{"Ensembles", "Wiener Philharmoniker", "1 ensemble"},
		{"Soloists", "Emil Gilels", "1 soloist"},
		{"All performers", "", "3 performers"},
	} {
		chooseMenu(t, tt, a.kindLabel(), tc.kind)
		a.settle(tt)
		want := all
		if tc.want != "" {
			want = []string{tc.want}
		}
		if got := shown(tt, all...); !slices.Equal(got, want) {
			t.Errorf("%s: Performers shows %v", tc.kind, got)
		}
		if !tt.HasText(tc.count) {
			t.Errorf("%s: the count is not %s", tc.kind, tc.count)
		}
	}
}

// A library that offers fewer than two kinds of performer has no kind
// control, and a kind it no longer offers shows all the performers.
func TestKindControlFollowsLibrary(t *testing.T) {
	a, tt := browseApp(t, "/performers")
	chooseMenu(t, tt, "All performers", "Conductors")
	a.settle(tt)
	a.setLibrary(fakeLibrary(3))
	a.settle(tt)
	if a.indexes[ixPerformers].kind.Peek() != 0 {
		t.Error("the kind chosen outlives the library")
	}
	if _, ok := tt.AccessNamed("All performers"); ok {
		t.Error("a library without kinds has a kind control")
	}
	if !tt.HasText("An Artist") {
		t.Errorf("Performers shows %v", tt.Texts())
	}
}

// An index files people under their sort names and shows their names:
// both composers under B, Beethoven first, and among performers Böhm
// under B before Emil Gilels' E and the orchestra's W, which have none.
func TestIndexFilesBySortName(t *testing.T) {
	for _, tc := range []struct{ path, want string }{
		{"/composers", "B, Ludwig van Beethoven, Anton Bruckner"},
		{"/performers", "B, Karl Böhm, E, Emil Gilels, W, Wiener Philharmoniker"},
	} {
		_, tt := browseApp(t, tc.path)
		// The letters and names of the index in reading order; an entry
		// shows its name as text and as label.
		var read []string
		for _, s := range tt.Texts() {
			if r, n := utf8.DecodeRuneInString(s); n == len(s) && unicode.IsLetter(r) || strings.Contains(tc.want, s+",") || strings.HasSuffix(tc.want, s) {
				read = append(read, s)
			}
		}
		if got := strings.Join(slices.Compact(read), ", "); got != tc.want {
			t.Errorf("%s reads %q, want %q", tc.path, got, tc.want)
		}
	}
}

func TestInitial(t *testing.T) {
	for name, want := range map[string]string{
		"Böhm, Karl": "B", "Édouard Lalo": "E", "ludwig": "L", "1685": "#", "俞丽拿": "#", "": "#",
	} {
		if got := initial(name); got != want {
			t.Errorf("initial(%q) = %q, want %q", name, got, want)
		}
	}
}

// Sorted by number of albums, the entries with the most come first, and
// no letters show.
func TestIndexByAlbums(t *testing.T) {
	a, tt := browseApp(t, "/composers")
	chooseMenu(t, tt, "Sort by Name", "Number of albums")
	a.settle(tt)
	var read []string
	for _, s := range tt.Texts() {
		if s == "B" || s == "Anton Bruckner" || s == "Ludwig van Beethoven" {
			read = append(read, s)
		}
	}
	if got := strings.Join(slices.Compact(read), ", "); got != "Ludwig van Beethoven, Anton Bruckner" {
		t.Errorf("by number of albums, Composers reads %q", got)
	}
}

// A name in an index opens the entry's page, and Back returns to the
// index.
func TestIndexOpensEntry(t *testing.T) {
	a, tt := browseApp(t, "/composers")
	if err := tt.Click("Ludwig van Beethoven"); err != nil {
		t.Fatal(err)
	}
	a.settle(tt)
	if got := a.nav.Path(); got != entryPath(ixComposers, "beethoven") {
		t.Errorf("the name opened %s", got)
	}
	if !titled(tt, "Ludwig van Beethoven") {
		t.Error("the entry page is not titled with the name")
	}
	if err := tt.Click("Back"); err != nil {
		t.Fatal(err)
	}
	a.settle(tt)
	if !titled(tt, "Composers") {
		t.Errorf("Back went to %s", a.nav.Path())
	}
}

// An index is read down each column and then the next: its items in
// order, no column longer than a block's lines unless an item is, and no
// letter last in a column.
func TestFlowIndex(t *testing.T) {
	var items []indexItem
	for i := range 40 {
		if i%7 == 0 {
			items = append(items, indexItem{letter: fmt.Sprint(i), lines: 1})
		}
		items = append(items, indexItem{key: fmt.Sprint(i), lines: 1 + i%3/2})
	}
	for _, cols := range []int{1, 2, 4} {
		for _, lines := range []int{3, 8, 20} {
			var read []indexItem
			for _, b := range flowIndex(items, cols, lines) {
				if len(b) > cols {
					t.Fatalf("%d columns of %d lines: a block of %d columns", cols, lines, len(b))
				}
				for _, col := range b {
					n := 0
					for _, it := range col {
						n += it.lines
						if it.gap {
							n++
						}
					}
					if n > lines && len(col) > 1 {
						t.Errorf("%d columns of %d lines: a column of %d lines", cols, lines, n)
					}
					if col[len(col)-1].key == "" {
						t.Errorf("%d columns of %d lines: a column ends with a letter", cols, lines)
					}
					read = append(read, col...)
				}
			}
			if !slices.EqualFunc(read, items, func(x, y indexItem) bool { return x.key == y.key && x.letter == y.letter }) {
				t.Errorf("%d columns of %d lines: items out of order or lost", cols, lines)
			}
		}
	}
}

// In an index longer than the page, Up and Down go through the entries in
// reading order, from one column and one block to the next, and Home and
// End reach the first and the last entry, though the list has not built
// them; Return opens the entry with the focus.
func TestIndexKeys(t *testing.T) {
	a, tt := labelsWindow(t, 400)
	tabTo(t, tt, "Label 000")
	press(tt, ui.KeyEnd)
	if !tt.Focused("Label 399") {
		t.Error("End does not reach the last label")
	}
	press(tt, ui.KeyUp)
	if !tt.Focused("Label 398") {
		t.Error("Up from the last label does not reach the one before")
	}
	press(tt, ui.KeyHome)
	if !tt.Focused("Label 000") {
		t.Error("Home does not reach the first label")
	}
	// Down through the first block and on into the second.
	l := a.indexes[ixLabels].shown.Peek()
	for i := 1; i < 120; i++ {
		press(tt, ui.KeyDown)
		if !tt.Focused(l[i].Name) {
			t.Fatalf("Down %d times does not reach %s", i, l[i].Name)
		}
	}
	press(tt, ui.KeyEnter)
	a.settle(tt)
	if got, want := a.nav.Path(), "/label/Label 119"; got != want {
		t.Errorf("Return opened %s", got)
	}
}

// The index ends where its last block does: at its end, the lowest entry
// of the balanced last block stands at the bottom of the page's content.
func TestIndexEndsWithLastBlock(t *testing.T) {
	a, tt := labelsWindow(t, 400)
	tabTo(t, tt, "Label 000")
	press(tt, ui.KeyEnd)
	a.settle(tt)
	keys := a.indexes[ixLabels].shown.Peek()
	bottom := float32(0)
	for _, f := range keys[300:] {
		if r, ok := tt.Find(f.Name); ok {
			bottom = max(bottom, r.Y+r.H)
		}
	}
	if want := float32(windowHeight - playerBarHeight - pagePadding); bottom < want-indexLine/2 || bottom > want+1 {
		t.Errorf("at its end the index's last entry ends at %v, the content at %v", bottom, want)
	}
}

// An index's filter field narrows it by the entries' names, with the kind
// of performer, and says when nothing matches.
func TestFilterFieldNarrowsIndex(t *testing.T) {
	a, tt := browseApp(t, "/performers")
	typeFilter("wien")(t, a, tt)
	a.settle(tt)
	if got := shown(tt, "Karl Böhm", "Wiener Philharmoniker", "Emil Gilels"); !slices.Equal(got, []string{"Wiener Philharmoniker"}) {
		t.Errorf("wien shows %v", got)
	}
	if !tt.HasText("1 performer") {
		t.Error("the count is not of the performers listed")
	}
	chooseMenu(t, tt, "All performers", "Conductors")
	a.settle(tt)
	if !tt.HasText("No conductors match “wien”") {
		t.Errorf("no conductor matches, and the page shows %v", tt.Texts())
	}
}

// The text, the order and the kind belong to the index: a fresh visit
// finds them as the last left them, and starts where it was scrolled.
// Back finds its own visit as it was.
func TestIndexKeepsState(t *testing.T) {
	a, tt := labelsWindow(t, 2000)
	tabTo(t, tt, "Label 000")
	// The end, and then a place between two blocks, reached with the last
	// block measured, which is lower than the others.
	press(tt, ui.KeyEnd)
	revisit := func(label string) {
		t.Helper()
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("%s does not show", label)
		}
		a.nav.Push("/home")
		a.settle(tt)
		a.nav.Push("/labels")
		a.settle(tt)
		if got, ok := tt.Find(label); !ok || !near(got.Y, r.Y) {
			t.Errorf("a fresh visit shows %s at %v, the last at %v", label, got, r)
		}
	}
	labels := a.indexes[ixLabels].shown.Peek()
	revisit(labels[len(labels)-1].Name)
	tt.Scroll(ui.Point{X: 600, Y: 400}, 0, -900)
	a.settle(tt)
	if top := a.indexes[ixLabels].top; top.off == 0 {
		t.Fatalf("the wheel leaves the index at %v", top)
	}
	revisit(a.indexes[ixLabels].top.key)

	typeFilter("label 01")(t, a, tt)
	a.settle(tt)
	a.nav.Push("/albums")
	a.settle(tt)
	if err := tt.Click("Back"); err != nil {
		t.Fatal(err)
	}
	a.settle(tt)
	if got := filterText(t, tt); got != "label 01" {
		t.Errorf("Back finds the field holding %q", got)
	}
	if got := shown(tt, "Label 009", "Label 010", "Label 019", "Label 020"); !slices.Equal(got, []string{"Label 010", "Label 019"}) {
		t.Errorf("Back shows %v", got)
	}
}

// A refresh under the index shows the new library's entries and counts in
// place.
func TestIndexFollowsRefresh(t *testing.T) {
	a, tt := browseApp(t, "/composers")
	albums, songs, artists := browseEntries()
	albums[0].Participants["composer"][0] = navidrome.Participant{ID: "beethoven", Name: "Ludwig van Beethoven"}
	songs[0].Participants = albums[0].Participants
	a.setLibrary(library.New(albums, songs, artists))
	a.settle(tt)
	if tt.HasText("Anton Bruckner") {
		t.Error("a composer the library no longer has stays")
	}
	if !tt.HasText("3") || !tt.HasText("1 composer") {
		t.Errorf("after the refresh Composers shows %v", tt.Texts())
	}
}

// A window of another size sets the index anew, in other columns and
// blocks, keeping the entry with the focus in view and the focus on it.
func TestIndexResizeKeepsFocus(t *testing.T) {
	a, tt := labelsWindow(t, 400)
	tabTo(t, tt, "Label 000")
	press(tt, ui.KeyEnd, ui.KeyUp)
	for _, size := range []ui.Size{{Width: windowMinWidth, Height: windowMinHeight}, {Width: 1728, Height: 1000}} {
		tt.Resize(size.Width, size.Height)
		a.settle(tt)
		if !tt.Focused("Label 398") {
			t.Errorf("at %v, the focus left Label 398", size)
		}
		if r, ok := tt.Find("Label 398"); !ok || r.Y < topBarHeight || r.Y+r.H > size.Height-playerBarHeight {
			t.Errorf("at %v, Label 398 shows at %v", size, r)
		}
	}
}

// Long Latin and CJK names split into a first line that fits nameW and an
// indented remainder whose line count matches shaping at nameW - indexRunoverIndent.
func TestMeasureIndexWrap(t *testing.T) {
	var ctx *ui.Context
	tt := newTester(t, func() { ctx = ui.Current() }, windowWidth, windowHeight, ui.TesterOptions{})
	_ = tt

	facets := []*library.Facet{
		{Name: "Short Name", SortName: "Short Name", Albums: make([]*library.Album, 1)},
		{Name: "Orchestre Révolutionnaire et Romantique and Monteverdi Choir", SortName: "Orchestre", Albums: make([]*library.Album, 12)},
		{Name: "维也纳爱乐乐团交响音乐会纪念全集录音室典藏版本", SortName: "维也纳", Albums: make([]*library.Album, 3)},
	}
	countW := indexCountWidth(ctx, facets)
	geom := indexGeometryFor(indexColumnMin, countW)
	widths := make(map[string]float32, len(facets))

	m := measureIndex(ctx, facets, indexQuery{sort: indexByAlbums}, geom, widths)
	if len(m.items) != len(facets) {
		t.Fatalf("got %d items, want %d", len(m.items), len(facets))
	}

	// Short name stays on one line.
	if it := m.items[0]; it.first != facets[0].Name || it.rest != "" || it.lines != 1 {
		t.Errorf("short name = %+v, want single line", it)
	}

	// Long Latin and CJK names split cleanly into first + rest with matching line counts.
	for _, i := range []int{1, 2} {
		it := m.items[i]
		if it.first == "" || it.rest == "" {
			t.Fatalf("item %d (%q) did not split: first=%q rest=%q", i, facets[i].Name, it.first, it.rest)
		}
		if got := textLines(ctx, it.first, geom.nameW); got != 1 {
			t.Errorf("item %d first line %q takes %d lines at %v DIPs", i, it.first, got, geom.nameW)
		}
		wantLines := 1 + textLines(ctx, it.rest, geom.nameW-indexRunoverIndent)
		if it.lines != wantLines {
			t.Errorf("item %d lines = %d, want %d", i, it.lines, wantLines)
		}
		strip := func(s string) string { return strings.Join(strings.Fields(s), "") }
		if got, want := strip(it.first+it.rest), strip(facets[i].Name); got != want {
			t.Errorf("item %d rejoined %q != %q", i, got, want)
		}
	}

	// Re-measuring at a wider nameW that fits Short Name should not shape Short Name again.
	before := ctx.TextSystem().LayoutsMade()
	wider := indexGeometryFor(indexColumnMax, countW)
	measureIndex(ctx, facets[:1], indexQuery{sort: indexByAlbums}, wider, widths)
	if got := ctx.TextSystem().LayoutsMade() - before; got != 0 {
		t.Errorf("short name shaped %d new layouts on resize, want 0", got)
	}
}

// Resizing across widths where column width remains clamped at indexColumnMax
// does not invoke text shaping.
func TestIndexResizeClampedSkipsShaping(t *testing.T) {
	a, tt := labelsWindow(t, 400)
	a.toggleQueue()
	// With default sidebar (216), queue (320), and padding (2*32), window widths
	// 1280..1310 give content widths 680..710 -> 2 columns clamped at indexColumnMax (320).
	tt.Resize(1280, windowHeight)
	a.settle(tt)

	before := a.ctx.TextSystem().LayoutsMade()
	for _, w := range []float32{1290, 1300, 1310} {
		tt.Resize(w, windowHeight)
		a.settle(tt)
	}
	if got := a.ctx.TextSystem().LayoutsMade() - before; got != 0 {
		t.Errorf("clamped-width resizes shaped %d new layouts, want 0", got)
	}
}

// BenchmarkMeasureIndex measures warm-cache resize measurement across changing
// column widths for 500 and 1,500 facets.
func BenchmarkMeasureIndex(b *testing.B) {
	for _, n := range []int{500, 1500} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			var ctx *ui.Context
			tt := ui.NewTesterWith(func() { ctx = ui.Current() }, windowWidth, windowHeight, ui.TesterOptions{Now: testEpoch})
			defer tt.Close()

			facets := make([]*library.Facet, n)
			album := []*library.Album{{}}
			for i := range facets {
				name := fmt.Sprintf("Performer %04d", i)
				if i%10 == 0 {
					name = fmt.Sprintf("Royal Concertgebouw Philharmonic Chamber Orchestra %04d", i)
				}
				facets[i] = &library.Facet{Name: name, SortName: name, Albums: album}
			}
			q := indexQuery{sort: indexByName}
			countW := indexCountWidth(ctx, facets)
			geoms := []indexGeometry{
				indexGeometryFor(750, countW),
				indexGeometryFor(780, countW),
				indexGeometryFor(810, countW),
				indexGeometryFor(840, countW),
			}
			widths := make(map[string]float32, n)
			// Warm unwrapped width cache as on initial page open.
			measureIndex(ctx, facets, q, geoms[0], widths)

			b.ReportAllocs()
			b.ResetTimer()
			for i := range b.N {
				measureIndex(ctx, facets, q, geoms[i%len(geoms)], widths)
			}
		})
	}
}
