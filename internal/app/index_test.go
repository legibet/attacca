package app

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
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

// flowIndexReference is the original remaining-lines rescan algorithm, kept
// in tests to verify the O(N) implementation produces identical blocks.
func flowIndexReference(items []indexItem, cols, lines int) []indexBlock {
	var blocks []indexBlock
	for len(items) > 0 {
		total := 0
		for _, it := range items {
			total += it.lines
			if it.key == "" {
				total++
			}
		}
		n := lines
		if total < cols*lines {
			n = max(1, (total+cols-1)/cols)
		}
		block, used := fillColumns(items, cols, n)
		for used < len(items) && n < lines {
			n++
			block, used = fillColumns(items, cols, n)
		}
		blocks = append(blocks, block)
		items = items[used:]
	}
	return blocks
}

func TestFlowIndexMatchesReference(t *testing.T) {
	var items []indexItem
	for i := range 200 {
		if i%11 == 0 {
			items = append(items, indexItem{letter: fmt.Sprintf("L%d", i/11), lines: 1})
		}
		items = append(items, indexItem{key: fmt.Sprintf("k%d", i), lines: 1 + i%4})
	}
	for _, n := range []int{0, 1, 7, 40, len(items)} {
		sub := items[:n]
		for _, cols := range []int{1, 2, 3, 5} {
			for _, lines := range []int{3, 8, 15, 25} {
				got := flowIndex(sub, cols, lines)
				want := flowIndexReference(sub, cols, lines)
				if len(got) != len(want) {
					t.Fatalf("n=%d cols=%d lines=%d: got %d blocks, want %d", n, cols, lines, len(got), len(want))
				}
				for bi := range got {
					if len(got[bi]) != len(want[bi]) {
						t.Fatalf("n=%d cols=%d lines=%d block %d: got %d cols, want %d", n, cols, lines, bi, len(got[bi]), len(want[bi]))
					}
					for ci := range got[bi] {
						if !slices.Equal(got[bi][ci], want[bi][ci]) {
							t.Fatalf("n=%d cols=%d lines=%d block %d col %d differs:\ngot  %v\nwant %v", n, cols, lines, bi, ci, got[bi][ci], want[bi][ci])
						}
					}
				}
			}
		}
	}
}

func firstLineLinear(c *ui.Context, name string, width float32) (first, rest string) {
	words := strings.Fields(name)
	if len(words) == 0 {
		return "", ""
	}
	n := 1
	for n < len(words) && textLines(c, strings.Join(words[:n+1], " "), width) == 1 {
		n++
	}
	return strings.Join(words[:n], " "), strings.Join(words[n:], " ")
}

func TestFirstLineBinarySearch(t *testing.T) {
	var ctx *ui.Context
	newTester(t, func() {
		ctx = ui.Current()
		ctx.SetThemes(lightTheme, darkTheme)
	}, windowWidth, windowHeight, ui.TesterOptions{})

	names := []string{
		"",
		"Bach",
		"Supercalifragilisticexpialidocious",
		"Karl Böhm",
		"Ludwig van Beethoven",
		"Wiener Philharmoniker",
		"Orchestre Symphonique de Montréal",
		"The Academy of Ancient Music and Choir of King's College Cambridge",
		"Sinfonieorchester des Bayerischen Rundfunks und Chor des Bayerischen Rundfunks",
		"a b c d e f g h i j k l m n o p q r s t u v w x y z",
		"俞丽拿 小提琴 协奏曲 梁山伯与祝英台",
	}
	for _, w := range []float32{60, 120, 180, 240, 320} {
		for _, name := range names {
			gotFirst, gotRest := firstLine(ctx, name, w)
			wantFirst, wantRest := firstLineLinear(ctx, name, w)
			if gotFirst != wantFirst || gotRest != wantRest {
				t.Errorf("firstLine(%q, %v) = (%q, %q), want (%q, %q)", name, w, gotFirst, gotRest, wantFirst, wantRest)
			}
		}
	}
}

func benchmarkFacets(n int) []*library.Facet {
	templates := []string{
		"Ludwig van Beethoven",
		"Johann Sebastian Bach",
		"Wiener Philharmoniker",
		"Berliner Philharmoniker",
		"Orchestre Symphonique de Montréal",
		"The Academy of Ancient Music and Choir of King's College Cambridge",
		"Sinfonieorchester des Bayerischen Rundfunks",
		"Karl Böhm",
		"Emil Gilels",
		"Claudio Abbado",
	}
	facets := make([]*library.Facet, n)
	for i := range n {
		name := fmt.Sprintf("%s %04d", templates[i%len(templates)], i)
		albums := make([]*library.Album, 1+(i%12))
		facets[i] = &library.Facet{
			ID:       fmt.Sprintf("f%04d", i),
			Name:     name,
			SortName: name,
			Albums:   albums,
			Kinds:    library.Kind(1 << (i % 3)),
		}
	}
	return facets
}

func TestIndexMeasureCacheReusesShaping(t *testing.T) {
	var ctx *ui.Context
	newTester(t, func() {
		ctx = ui.Current()
		ctx.SetThemes(lightTheme, darkTheme)
	}, windowWidth, windowHeight, ui.TesterOptions{})

	all := benchmarkFacets(50)
	var cache indexMeasureCache
	q := indexQuery{sort: indexByName}
	const width = float32(960)

	m1 := measureIndex(ctx, &cache, all, all, q, width)
	if len(cache.buckets) != 1 {
		t.Fatalf("got %d width buckets, want 1", len(cache.buckets))
	}
	if len(cache.buckets[0].names) != len(all) {
		t.Fatalf("cached %d names, want %d", len(cache.buckets[0].names), len(all))
	}

	// Replace one cached entry with a sentinel to prove filter and sort at the
	// same nameW reuse the cached measurement without invoking c.ShapeText.
	target := all[0].Name
	sentinel := indexMeasuredName{first: "CACHED_FIRST", rest: "CACHED_REST", lines: 7}
	cache.buckets[0].names[target] = sentinel

	// Filter subset keeping max album count identical (same countW and nameW).
	filtered := []*library.Facet{all[0], all[11]}
	mFiltered := measureIndex(ctx, &cache, all, filtered, indexQuery{sort: indexByName, text: "000"}, width)
	if mFiltered.nameW != m1.nameW {
		t.Fatalf("filtered nameW = %v, want %v", mFiltered.nameW, m1.nameW)
	}
	foundSentinel := false
	for _, it := range mFiltered.items {
		if it.key == facetKey(all[0]) {
			foundSentinel = it.first == sentinel.first && it.rest == sentinel.rest && it.lines == sentinel.lines
		}
	}
	if !foundSentinel {
		t.Fatal("filter did not reuse cached measurement at the same nameW")
	}

	// Sort change at steady width reuses cached measurement.
	mSorted := measureIndex(ctx, &cache, all, all, indexQuery{sort: indexByAlbums}, width)
	if mSorted.items[0].first != sentinel.first || mSorted.items[0].lines != sentinel.lines {
		t.Fatalf("sort change did not reuse cached measurement: got %+v", mSorted.items[0])
	}

	// Library refresh (new all slice) invalidates the measurement cache.
	all2 := slices.Clone(all)
	mRefreshed := measureIndex(ctx, &cache, all2, all2, q, width)
	for _, it := range mRefreshed.items {
		if it.key == facetKey(all2[0]) && it.first == sentinel.first {
			t.Fatal("cache was not invalidated when all slice changed")
		}
	}

	// Font key change invalidates both buckets and count widths.
	cache.buckets[0].names[target] = sentinel
	cache.fontKey.fontSize = -1
	mFont := measureIndex(ctx, &cache, all2, all2, q, width)
	for _, it := range mFont.items {
		if it.key == facetKey(all2[0]) && it.first == sentinel.first {
			t.Fatal("cache was not invalidated when fontKey changed")
		}
	}

	// Cache bounds width buckets to indexMeasureCacheWidths.
	for i := range indexMeasureCacheWidths + 4 {
		measureIndex(ctx, &cache, all2, all2, q, width+float32(i*17))
	}
	if len(cache.buckets) != indexMeasureCacheWidths {
		t.Fatalf("got %d width buckets after %d distinct widths, want %d", len(cache.buckets), indexMeasureCacheWidths+4, indexMeasureCacheWidths)
	}
}

func TestIndexResizeAndSidebarDragCoalesce(t *testing.T) {
	a, tt := labelsWindow(t, 400)
	p := &a.indexes[ixLabels]
	tabTo(t, tt, "Label 000")
	press(tt, ui.KeyEnd, ui.KeyUp)
	if !tt.Focused("Label 398") {
		t.Fatal("expected Label 398 focused before resize")
	}

	// Window resize burst: intermediate widths coalesce and do not add cache
	// buckets before indexResizeDelay elapses.
	beforeResize := len(p.cache.buckets)
	for _, w := range []float32{1320, 1360, 1400, 1440, 1500} {
		tt.Resize(w, 900)
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	if got := len(p.cache.buckets); got != beforeResize {
		t.Fatalf("intermediate resizes added %d cache buckets before settle, want 0", got-beforeResize)
	}
	a.settle(tt)
	if got := len(p.cache.buckets); got != beforeResize+1 {
		t.Fatalf("settled resize added %d cache buckets, want 1", got-beforeResize)
	}
	wantResizeW := float32(1500) - sidebarDefaultWidth - 2*pagePadding
	wantResizeCols := max(1, int((wantResizeW+indexColumnGap)/(indexColumnMin+indexColumnGap)))
	wantResizeColW := min(indexColumnMax, (wantResizeW-float32(wantResizeCols-1)*indexColumnGap)/float32(wantResizeCols))
	wantCountW := a.ctx.ShapeText("1", typeSecondary.tabularFigures().style(""), 0).Width
	wantResizeNameW := wantResizeColW - indexCountGap - wantCountW
	if got := p.cache.buckets[len(p.cache.buckets)-1].nameW; got != wantResizeNameW {
		t.Fatalf("settled resize nameW = %v, want exact %v", got, wantResizeNameW)
	}
	if !tt.Focused("Label 398") {
		t.Fatal("focus left Label 398 after coalesced window resize")
	}

	// Sidebar drag: visual sidebar moves immediately on each PointerMove, while
	// index measurements coalesce until PointerRelease commits the exact width.
	sidebarWidth := func() float32 {
		t.Helper()
		r, ok := tt.Find("Home")
		if !ok {
			t.Fatal("no Home in sidebar")
		}
		return r.X + r.W + space3
	}
	beforeDrag := len(p.cache.buckets)
	tt.Press(ui.Point{X: sidebarDefaultWidth, Y: 300}, 0)
	for _, dx := range []float32{10, 20, 30, 40, 50} {
		x := sidebarDefaultWidth + dx
		tt.MoveTo(ui.Point{X: x, Y: 300})
		tt.Frame()
		if w := sidebarWidth(); w != x {
			t.Fatalf("sidebar visual width during drag = %v, want immediate %v", w, x)
		}
		if got := len(p.cache.buckets); got != beforeDrag {
			t.Fatalf("sidebar drag at dx=%v measured intermediate width (%d buckets, was %d)", dx, got, beforeDrag)
		}
	}
	finalSidebarW := float32(sidebarDefaultWidth + 50)
	tt.Release(ui.Point{X: finalSidebarW, Y: 300})
	tt.Frame()
	if got := len(p.cache.buckets); got != beforeDrag+1 {
		t.Fatalf("sidebar release added %d cache buckets, want 1", got-beforeDrag)
	}
	wantDragW := float32(1500) - finalSidebarW - 2*pagePadding
	wantDragCols := max(1, int((wantDragW+indexColumnGap)/(indexColumnMin+indexColumnGap)))
	wantDragColW := min(indexColumnMax, (wantDragW-float32(wantDragCols-1)*indexColumnGap)/float32(wantDragCols))
	wantDragNameW := wantDragColW - indexCountGap - wantCountW
	if got := p.cache.buckets[len(p.cache.buckets)-1].nameW; got != wantDragNameW {
		t.Fatalf("settled drag nameW = %v, want exact %v", got, wantDragNameW)
	}
	if !tt.Focused("Label 398") {
		t.Fatal("focus left Label 398 after sidebar drag")
	}
}

func BenchmarkIndexMeasureAndLayout(b *testing.B) {
	var ctx *ui.Context
	tt := ui.NewTesterWith(func() {
		ctx = ui.Current()
		ctx.SetThemes(lightTheme, darkTheme)
	}, windowWidth, windowHeight, ui.TesterOptions{Now: testEpoch})
	b.Cleanup(tt.Close)

	const width = float32(windowWidth - sidebarDefaultWidth - 2*pagePadding)
	const lines = 24

	for _, n := range []int{500, 2000, 5000} {
		all := benchmarkFacets(n)
		filtered := make([]*library.Facet, 0, n/4)
		for i, f := range all {
			if i%4 == 0 {
				filtered = append(filtered, f)
			}
		}
		// Keep the max album count in filtered so nameW matches the warm bucket.
		filtered = append(filtered, all[11])

		b.Run("N="+strconv.Itoa(n)+"/ColdWidth", func(b *testing.B) {
			q := indexQuery{sort: indexByName}
			b.ResetTimer()
			for b.Loop() {
				var cache indexMeasureCache
				m := measureIndex(ctx, &cache, all, all, q, width)
				_ = layoutIndex(m, lines)
			}
		})

		b.Run("N="+strconv.Itoa(n)+"/FilterWarm", func(b *testing.B) {
			var cache indexMeasureCache
			_ = measureIndex(ctx, &cache, all, all, indexQuery{sort: indexByName}, width)
			q := indexQuery{sort: indexByName, text: "beethoven"}
			b.ResetTimer()
			for b.Loop() {
				m := measureIndex(ctx, &cache, all, filtered, q, width)
				_ = layoutIndex(m, lines)
			}
		})

		b.Run("N="+strconv.Itoa(n)+"/SortWarm", func(b *testing.B) {
			var cache indexMeasureCache
			_ = measureIndex(ctx, &cache, all, all, indexQuery{sort: indexByName}, width)
			q := indexQuery{sort: indexByAlbums}
			b.ResetTimer()
			for b.Loop() {
				m := measureIndex(ctx, &cache, all, all, q, width)
				_ = layoutIndex(m, lines)
			}
		})

		b.Run("N="+strconv.Itoa(n)+"/MemoEqual", func(b *testing.B) {
			var cache indexMeasureCache
			q := indexQuery{sort: indexByName}
			m1 := measureIndex(ctx, &cache, all, all, q, width)
			m2 := measureIndex(ctx, &cache, all, all, q, width)
			l1 := layoutIndex(m1, lines)
			l2 := layoutIndex(m2, lines)
			b.ResetTimer()
			for b.Loop() {
				if !sameIndexMeasure(m1, m2) || !sameIndexLayout(l1, l2) {
					b.Fatal("expected equal")
				}
			}
		})
	}
}
