package app

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/legibet/attacca/internal/library"
	"github.com/legibet/attacca/internal/navidrome"
	"github.com/legibet/attacca/internal/player"
)

func init() {
	addFrames(
		frameScreen{name: "albums", width: windowWidth, height: windowHeight, setup: albumsScreen},
		frameScreen{name: "albums-small", width: windowWidth, height: windowHeight, setup: albumsScreen, act: chooseCoverSize("Small")},
		frameScreen{name: "albums-large", width: windowWidth, height: windowHeight, setup: albumsScreen, act: chooseCoverSize("Large")},
		frameScreen{name: "albums-min", width: windowMinWidth, height: windowMinHeight, setup: albumsScreen},
		frameScreen{name: "albums-wide", width: 1728, height: 1000, setup: albumsScreen},
		frameScreen{name: "albums-wide-small", width: 1728, height: 1000, setup: albumsScreen, act: chooseCoverSize("Small")},
		// The smallest window with the queue open keeps two columns of the
		// large covers.
		frameScreen{name: "albums-large-min", width: windowMinWidth, height: windowMinHeight, setup: queueScreen(snapshotAlbum{}, mixedQueue), act: chooseCoverSize("Large")},
		// The second card of the first row under the pointer.
		frameScreen{name: "albums-hover", width: windowWidth, height: windowHeight, setup: albumsScreen,
			act: func(t *testing.T, a *testApp, tt *ui.Tester) { pointAt(t, tt, a.albums.shown.Peek()[1].Name) }},
		// The albums of the period and of the series with the most albums.
		frameScreen{name: "albums-period", width: windowWidth, height: windowHeight, setup: albumsScreen, act: chooseFilters("Period")},
		frameScreen{name: "albums-series", width: windowWidth, height: windowHeight, setup: albumsScreen, act: chooseFilters("Series")},
		// Both filters on; the filter menu open over the grid is the system's
		// menu, which a frame cannot show.
		frameScreen{name: "albums-filters", width: windowWidth, height: windowHeight, setup: albumsScreen, act: chooseFilters("Period", "Series")},
		frameScreen{name: "albums-filters-min", width: windowMinWidth, height: windowMinHeight, setup: queueScreen(snapshotAlbum{}, mixedQueue), act: chooseFilters("Period")},
		frameScreen{name: "albums-filters-both-min", width: windowMinWidth, height: windowMinHeight, setup: queueScreen(snapshotAlbum{}, mixedQueue), act: chooseFilters("Period", "Series")},
		// Text in the filter field, which has the focus, and text nothing
		// matches.
		frameScreen{name: "albums-filter-text", width: windowWidth, height: windowHeight, setup: albumsScreen, act: typeFilter("beethoven")},
		frameScreen{name: "albums-filter-none", width: windowWidth, height: windowHeight, setup: albumsScreen, act: typeFilter("xyzzy")},
		frameScreen{name: "albums-filter-text-min", width: windowMinWidth, height: windowMinHeight, setup: queueScreen(snapshotAlbum{}, mixedQueue), act: typeFilter("beethoven sym")},
	)
}

// albumsScreen is the window showing the album grid of the snapshot.
func albumsScreen(t *testing.T) (*testApp, func()) {
	a := newLibraryTestApp(t)
	a.nav.Peek().Replace("/albums")
	return a, withTrafficLights(a.view)
}

// largestFacet returns the entry with the most albums.
func largestFacet(fs []*library.Facet) *library.Facet {
	return slices.MaxFunc(fs, func(x, y *library.Facet) int { return cmp.Compare(len(x.Albums), len(y.Albums)) })
}

// chooseMenu opens the menu of the button named button, chooses the item
// at path, through its submenus, and moves the pointer away.
func chooseMenu(t *testing.T, tt *ui.Tester, button string, path ...string) {
	t.Helper()
	if err := tt.Click(button); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem(path...); err != nil {
		t.Fatalf("%v in %q: %v", path, tt.Menu(), err)
	}
	tt.MoveTo(ui.Point{X: 1, Y: 1})
}

// chooseFilters chooses, in the Albums page's filter menu, the value of
// each tag with the most albums.
func chooseFilters(tags ...string) func(t *testing.T, a *testApp, tt *ui.Tester) {
	return func(t *testing.T, a *testApp, tt *ui.Tester) {
		t.Helper()
		lib := a.lib.Peek()
		for _, tag := range tags {
			facets := lib.Periods
			if tag == "Series" {
				facets = lib.Series
			}
			chooseMenu(t, tt, a.filterMenu().label(), tag, largestFacet(facets).Name)
			tt.Frame()
		}
	}
}

// chooseCoverSize chooses a size of the album grids' covers.
func chooseCoverSize(size string) func(t *testing.T, a *testApp, tt *ui.Tester) {
	return func(t *testing.T, a *testApp, tt *ui.Tester) {
		t.Helper()
		chooseMenu(t, tt, "Cover size", size)
	}
}

// typeFilter puts the focus in the page's filter field, as Edit › Filter
// does, and types text over what it holds.
func typeFilter(text string) func(t *testing.T, a *testApp, tt *ui.Tester) {
	return func(t *testing.T, a *testApp, tt *ui.Tester) {
		t.Helper()
		a.focusFilter()
		tt.Frame()
		if !tt.Focused("Filter") {
			t.Fatal("Edit › Filter does not put the focus in the filter field")
		}
		tt.Type(text)
		tt.MoveTo(ui.Point{X: 1, Y: 1})
	}
}

// near reports whether a and b are equal but for rounding.
func near(a, b float32) bool { return a-b < 1e-3 && b-a < 1e-3 }

// tabTo presses Tab until the focus is on the element showing text, or
// around it.
func tabTo(t *testing.T, tt *ui.Tester, text string) {
	t.Helper()
	for range 60 {
		tt.Key(0, ui.KeyTab)
		tt.Frame()
		if tt.Focused(text) {
			return
		}
	}
	t.Fatalf("Tab does not reach %q", text)
}

// press presses the keys one after the other.
func press(tt *ui.Tester, keys ...ui.Key) {
	for _, k := range keys {
		tt.Key(0, k)
		tt.Frame()
	}
}

// gridWindow mounts the window on Albums with a library of n albums.
func gridWindow(t *testing.T, n int) (*testApp, *ui.Tester) {
	t.Helper()
	a := newTestApp(t)
	a.libState.Set(libraryState{configured: true})
	a.setLibrary(fakeLibrary(n))
	a.nav.Peek().Replace("/albums")
	tt := a.window(t)
	a.settle(tt)
	return a, tt
}

// gridTop returns the first album the grid shows whole, and where.
func gridTop(t *testing.T, a *testApp, tt *ui.Tester) (string, ui.Rect) {
	t.Helper()
	for _, al := range a.albums.shown.Peek() {
		if r, ok := tt.Find(al.Name); ok && r.Y > topBarHeight {
			return al.Name, r
		}
	}
	t.Fatal("the grid shows no album")
	return "", ui.Rect{}
}

func TestGridColumns(t *testing.T) {
	// One more card fits once the width holds it, its gap and the others,
	// and a grid has two columns however narrow.
	const card = cardWidthMedium
	for _, tc := range []struct {
		width float32
		cols  int
	}{
		{100, 2},
		{2*card + gridGapX - 0.5, 2},
		{3*card + 2*gridGapX - 0.5, 2},
		{3*card + 2*gridGapX, 3},
		{5*card + 4*gridGapX - 0.5, 4},
		{5*card + 4*gridGapX, 5},
	} {
		cols, w := gridColumns(tc.width, card)
		if cols != tc.cols {
			t.Errorf("gridColumns(%v) = %d columns, want %d", tc.width, cols, tc.cols)
		}
		if !near(float32(cols)*w+float32(cols-1)*gridGapX, tc.width) {
			t.Errorf("gridColumns(%v): cards %v wide do not fill the row", tc.width, w)
		}
		if tc.width >= 2*card+gridGapX && w < card-1e-3 {
			t.Errorf("gridColumns(%v): cards %v wide, narrower than %v", tc.width, w, card)
		}
	}
}

// A name or an artists line cut short on its card shows whole in its
// tooltip, and a line that fits shows none.
func TestCardTooltips(t *testing.T) {
	const long = "Symphonies Nos. 1–9, the Overtures, the Concertos and the Complete Incidental Music"
	a := newTestApp(t)
	a.libState.Set(libraryState{configured: true})
	albums, songs := fakeEntries("Quartets", long)
	var quartet []navidrome.Participant
	for i, name := range []string{"Amadeus Quartet", "Norbert Brainin", "Siegmund Nissel", "Peter Schidlof", "Martin Lovett"} {
		quartet = append(quartet, navidrome.Participant{ID: fmt.Sprint("ar", i), Name: name})
	}
	albums[0].Participants = navidrome.Participants{"albumartist": quartet}
	a.setLibrary(library.New(albums, songs, nil))
	a.nav.Peek().Replace("/albums")
	tt := a.window(t)
	a.settle(tt)

	// tip moves the pointer over text and returns the tooltip shown.
	tip := func(text string) string {
		t.Helper()
		pointAt(t, tt, text)
		a.settle(tt)
		nodes := tt.AccessAll()
		for _, tip := range nodes {
			if tip.Role != ui.RoleTooltip {
				continue
			}
			b := tip.Bounds
			for _, n := range nodes {
				if r := n.Bounds; n.Role == ui.RoleText && r.X >= b.X && r.Y >= b.Y && r.X+r.W <= b.X+b.W && r.Y+r.H <= b.Y+b.H {
					return n.Name
				}
			}
		}
		return ""
	}
	if s := tip("An Artist"); s != "" {
		t.Errorf("an artists line that fits shows the tooltip %q", s)
	}
	whole := "Amadeus Quartet, Norbert Brainin, Siegmund Nissel, Peter Schidlof, Martin Lovett"
	if s := tip(whole); !strings.Contains(s, whole) {
		t.Errorf("the cut artists line shows the tooltip %q, want the whole line", s)
	}
	if s := tip(title(long)); !strings.Contains(s, "Incidental Music") {
		t.Errorf("the cut name shows the tooltip %q, want the whole name", s)
	}
}

func TestSortControlOrdersAlbums(t *testing.T) {
	a, tt := gridWindow(t, 40)
	choose := func(label string) []string {
		t.Helper()
		chooseMenu(t, tt, "Sort by "+a.albums.sort.Peek().String(), label)
		a.settle(tt)
		return albumNames(a.albums.shown.Peek())
	}

	// fakeLibrary releases its albums a year apart, in name order.
	if got := choose("Year"); got[0] != "Album 039" || got[39] != "Album 000" {
		t.Errorf("by year: %s … %s, want the newest first", got[0], got[39])
	}
	if !tt.HasText("Album 039") || tt.HasText("Album 000") {
		t.Error("the grid does not show the newest albums first")
	}
	shuffled := choose("Random")
	if slices.Equal(choose("Random"), shuffled) {
		t.Error("choosing Random again did not shuffle the albums anew")
	}
	if got := choose("Name"); !slices.IsSorted(got) {
		t.Errorf("by name: %s", strings.Join(got, ", "))
	}
}

// Going back from an album finds the grid scrolled where it was.
func TestBackRestoresGridScroll(t *testing.T) {
	a, tt := gridWindow(t, 120)
	tt.Scroll(ui.Point{X: windowWidth / 2, Y: windowHeight / 2}, 0, 1500)
	a.settle(tt)
	name, before := gridTop(t, a, tt)
	if name == "Album 000" {
		t.Fatal("the grid did not scroll")
	}
	if err := tt.Click(name); err != nil {
		t.Fatal(err)
	}
	a.settle(tt)
	if p := a.nav.Peek().Path(); !strings.HasPrefix(p, "/album/") {
		t.Fatalf("clicking an album went to %q", p)
	}
	if err := tt.Click("Back"); err != nil {
		t.Fatal(err)
	}
	a.settle(tt)
	if after, ok := tt.Find(name); !ok || !near(after.Y, before.Y) {
		t.Errorf("%s shows at %v after going back, was at %v", name, after, before)
	}
}

// A fresh visit of Albums, from the sidebar, starts where the page was
// last left, while Back to the visit before finds it as it left it.
func TestFreshVisitStartsWhereLeft(t *testing.T) {
	a, tt := gridWindow(t, 120)
	center := ui.Point{X: windowWidth / 2, Y: windowHeight / 2}
	tt.Scroll(center, 0, 1500)
	a.settle(tt)
	first, firstAt := gridTop(t, a, tt)
	if err := tt.Click("Home"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Albums"); err != nil {
		t.Fatal(err)
	}
	a.settle(tt)
	if name, r := gridTop(t, a, tt); name != first || !near(r.Y, firstAt.Y) {
		t.Errorf("the fresh visit starts at %s %v, was left at %s %v", name, r, first, firstAt)
	}
	tt.Scroll(center, 0, 1500)
	a.settle(tt)
	second, _ := gridTop(t, a, tt)
	if second == first {
		t.Fatal("the second visit did not scroll")
	}
	a.nav.Peek().Back()
	a.nav.Peek().Back()
	a.settle(tt)
	if name, r := gridTop(t, a, tt); name != first || !near(r.Y, firstAt.Y) {
		t.Errorf("Back finds the first visit at %s %v, it was left at %s", name, r, first)
	}
}

// A sync that brings a new copy of the library keeps the grid's order and
// place, a random order included.
func TestGridKeepsPlaceAcrossLibrarySwap(t *testing.T) {
	a, tt := gridWindow(t, 120)
	chooseMenu(t, tt, "Sort by Name", "Random")
	tt.Scroll(ui.Point{X: windowWidth / 2, Y: windowHeight / 2}, 0, 1500)
	a.settle(tt)
	name, before := gridTop(t, a, tt)
	order := albumNames(a.albums.shown.Peek())

	a.setLibrary(fakeLibrary(120))
	a.settle(tt)
	if after, ok := tt.Find(name); !ok || !near(after.Y, before.Y) || !near(after.X, before.X) {
		t.Errorf("%s shows at %v after the library changed, was at %v", name, after, before)
	}
	if !slices.Equal(albumNames(a.albums.shown.Peek()), order) {
		t.Error("the grid's order changed")
	}
}

// As the window narrows and the grid loses a column, the albums at the
// top stay in view.
func TestGridKeepsPlaceAcrossColumns(t *testing.T) {
	a, tt := gridWindow(t, 200)
	// Far enough down that rows keeping their index would show albums
	// rows away.
	tt.Scroll(ui.Point{X: windowWidth / 2, Y: windowHeight / 2}, 0, 8000)
	a.settle(tt)
	top, _ := gridTop(t, a, tt)
	tt.Resize(windowWidth-cardWidthMedium, windowHeight)
	a.settle(tt)
	if !tt.HasText(top) {
		t.Errorf("%s left the view as the grid lost a column", top)
	}
}

// columns returns how many cards the grid's first row in view shows.
func columns(t *testing.T, a *testApp, tt *ui.Tester) int {
	t.Helper()
	_, first := gridTop(t, a, tt)
	n := 0
	for _, al := range a.albums.shown.Peek() {
		if r, ok := tt.Find(al.Name); ok && near(r.Y, first.Y) {
			n++
		}
	}
	return n
}

// The album grid is one stop of Tab: the arrows move the focus from card
// to card, a row at a time with Up and Down, Home and End reach cards not
// built yet, Return opens the album, and Tab leaves the grid.
func TestGridKeyboard(t *testing.T) {
	a, tt := gridWindow(t, 120)
	order := a.albums.shown.Peek()
	focused := func(want int) {
		t.Helper()
		a.settle(tt)
		if name := order[want].Name; !tt.Focused(name) {
			t.Fatalf("%s does not have the focus", name)
		}
	}
	tabTo(t, tt, order[0].Name)
	cols := columns(t, a, tt)
	press(tt, ui.KeyRight)
	focused(1)
	press(tt, ui.KeyDown)
	focused(1 + cols)
	press(tt, ui.KeyUp)
	focused(1)
	press(tt, ui.KeyEnd)
	focused(119)
	press(tt, ui.KeyHome)
	focused(0)

	press(tt, ui.KeyTab)
	if slices.ContainsFunc(order, func(al *library.Album) bool { return tt.Focused(al.Name) }) {
		t.Error("Tab moved to another card")
	}
	tabTo(t, tt, order[0].Name)
	press(tt, ui.KeyEnter)
	if want := "/album/" + order[0].ID; a.nav.Peek().Path() != want {
		t.Errorf("Return opened %q, want %q", a.nav.Peek().Path(), want)
	}
}

// With the filter field narrowing it, the grid's keys go through the
// albums it shows.
func TestGridKeyboardFiltered(t *testing.T) {
	a, tt := gridWindow(t, 120)
	typeFilter("album 1")(t, a, tt) // Album 100 to Album 119
	a.settle(tt)
	shown := a.albums.shown.Peek()
	if len(shown) != 20 {
		t.Fatalf("the filter shows %d albums", len(shown))
	}
	tabTo(t, tt, shown[0].Name)
	press(tt, ui.KeyEnd)
	a.settle(tt)
	if last := shown[len(shown)-1].Name; !tt.Focused(last) {
		t.Errorf("End does not reach %s", last)
	}
}

// Two visits of Albums mounted at once keep their own focus: the keys move
// it in the visit shown, and Back finds the other's where it was.
func TestTwoVisitsKeepTheirFocus(t *testing.T) {
	a, tt := gridWindow(t, 40)
	order := a.albums.shown.Peek()
	tabTo(t, tt, order[0].Name)
	press(tt, ui.KeyRight, ui.KeyRight)
	a.settle(tt)
	if !tt.Focused(order[2].Name) {
		t.Fatalf("%s does not have the focus", order[2].Name)
	}
	press(tt, ui.KeyEnter)
	a.settle(tt)
	if err := tt.Click("Albums"); err != nil {
		t.Fatal(err)
	}
	a.settle(tt)
	tabTo(t, tt, order[0].Name)
	press(tt, ui.KeyRight, ui.KeyDown, ui.KeyEnd)
	a.settle(tt)
	if !tt.Focused(order[len(order)-1].Name) {
		t.Fatalf("End in the second visit does not reach %s", order[len(order)-1].Name)
	}
	r := a.nav.Peek()
	r.Back()
	r.Back()
	a.settle(tt)
	if !tt.Focused(order[2].Name) {
		t.Errorf("Back does not find the focus on %s", order[2].Name)
	}
}

// The cover size chosen is kept in the settings file and applies to every
// album grid, which keeps two columns at the largest size beside the
// queue in the smallest window.
func TestCoverSizeKept(t *testing.T) {
	a, _ := newSettingsTestApp(t)
	a.libState.Set(libraryState{configured: true})
	a.setLibrary(fakeLibrary(40))
	a.nav.Peek().Replace("/albums")
	tt := a.window(t)
	a.settle(tt)
	medium := columns(t, a, tt)
	chooseMenu(t, tt, "Cover size", "Large")
	a.settle(tt)
	large := columns(t, a, tt)
	if large >= medium {
		t.Errorf("Large shows %d columns, Medium %d", large, medium)
	}
	data, err := os.ReadFile(a.settings.path)
	if err != nil || !strings.Contains(string(data), `"coverSize": "large"`) {
		t.Errorf("the settings file holds %s (%v)", data, err)
	}

	// Another visit shows the same size.
	a.nav.Peek().Push("/home")
	a.nav.Peek().Push("/albums")
	a.settle(tt)
	if n := columns(t, a, tt); n != large {
		t.Errorf("another visit shows %d columns, the first %d", n, large)
	}

	a.toggleQueue()
	tt.Resize(windowMinWidth, windowMinHeight)
	a.settle(tt)
	if n := columns(t, a, tt); n != gridMinColumns {
		t.Errorf("the smallest window shows %d columns", n)
	}
}

// A keystroke in the filter field makes anew only the rows whose albums
// change, and the pointer crossing the grid runs no binding.
func TestGridCosts(t *testing.T) {
	a, tt := gridWindow(t, 40)
	pointAt(t, tt, "Album 000")
	tt.Frame()
	before := tt.Stats()
	pointAt(t, tt, "Album 001")
	tt.Frame()
	pointAt(t, tt, "Album 005")
	tt.Frame()
	if ran := tt.Stats().Bindings - before.Bindings; ran > 0 {
		t.Errorf("the pointer crossing cards ran %d bindings", ran)
	}

	// made returns how many elements typing text made.
	made := func(text string) int {
		t.Helper()
		before := tt.Stats()
		tt.Type(text)
		a.settle(tt)
		return tt.Stats().Made - before.Made
	}
	typeFilter("album 0")(t, a, tt)
	a.settle(tt)
	// Album 000 to 009 keep their places, and only the row after them
	// changes; Album 010 to 019 then take every place.
	kept := made("0")
	tt.Key(0, ui.KeyBackspace)
	a.settle(tt)
	moved := made("1")
	if kept == 0 || kept*2 > moved {
		t.Errorf("a keystroke that keeps the first rows made %d elements, one that changes every row %d", kept, moved)
	}
}

// solidCovers is a fetchFunc that gives the album id a magenta cover and
// the others a green one.
func solidCovers(id string) fetchFunc {
	cover := func(c color.RGBA) []byte {
		img := image.NewRGBA(image.Rect(0, 0, 600, 600))
		draw.Draw(img, img.Bounds(), image.NewUniform(c), image.Point{}, draw.Src)
		var b bytes.Buffer
		if err := png.Encode(&b, img); err != nil {
			panic(err)
		}
		return b.Bytes()
	}
	magenta, green := cover(color.RGBA{255, 0, 255, 255}), cover(color.RGBA{40, 160, 60, 255})
	return func(_ context.Context, cover library.Cover, _ int) ([]byte, error) {
		if cover.ID == "al-"+id {
			return magenta, nil
		}
		return green, nil
	}
}

// magentaCovers returns where img shows an opaque magenta cover, top to
// bottom, one box for those that share rows of pixels.
func magentaCovers(img *image.RGBA) []image.Rectangle {
	var boxes []image.Rectangle
	var box image.Rectangle
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		var row image.Rectangle
		for x := b.Min.X; x < b.Max.X; x++ {
			if p := img.RGBAAt(x, y); p.R > 200 && p.G < 90 && p.B > 200 {
				row = row.Union(image.Rect(x, y, x+1, y+1))
			}
		}
		switch {
		case !row.Empty():
			box = box.Union(row)
		case !box.Empty():
			boxes = append(boxes, box)
			box = image.Rectangle{}
		}
	}
	if !box.Empty() {
		boxes = append(boxes, box)
	}
	return boxes
}

// coverWindow mounts the window on Albums with n albums, al002's cover
// magenta, and shows the covers.
func coverWindow(t *testing.T, n int, o ui.TesterOptions) (*testApp, *ui.Tester) {
	t.Helper()
	a := newCoverTestApp(t, solidCovers("al002"))
	a.libState.Set(libraryState{configured: true})
	a.setLibrary(fakeLibrary(n))
	a.nav.Peek().Replace("/albums")
	tt := a.tester(t, a.view, windowWidth, windowHeight, o)
	a.settleCovers(t, tt)
	return a, tt
}

// A click on an album's card moves its cover from that card to the album
// page, while the grid fades out under the page.
func TestCardClickMovesCoverFromCard(t *testing.T) {
	a, tt := coverWindow(t, 12, ui.TesterOptions{})
	cards := magentaCovers(tt.Image())
	if len(cards) != 1 {
		t.Fatalf("the grid shows the album's cover at %v", cards)
	}
	from := cards[0]
	at := from.Min.Add(from.Size().Div(2))
	// The middle of the card under the one clicked, which the album page
	// leaves blank.
	below := at.Add(image.Pt(0, from.Dy()))
	green := func() bool { p := tt.Image().RGBAAt(below.X, below.Y); return int(p.G) > int(p.R)+8 }
	if !green() {
		t.Fatalf("the grid shows no green cover at %v", below)
	}
	tt.ClickAt(ui.Point{X: float32(at.X), Y: float32(at.Y)})
	tt.Advance(motionOpenAlbum / 4)
	tt.Frame()
	moving := magentaCovers(tt.Image())
	if !green() {
		t.Errorf("a quarter of the way, the grid is gone: %v", tt.Image().RGBAAt(below.X, below.Y))
	}
	a.settleCovers(t, tt)
	to := magentaCovers(tt.Image())
	if p := a.nav.Peek().Path(); p != "/album/al002" || len(to) != 1 {
		t.Fatalf("the click shows %s, the cover at %v", p, to)
	}
	if green() {
		t.Error("once the cover lands, the grid still shows")
	}
	// On its way, the cover's centre is between the card's and the album
	// page's, past neither.
	if len(moving) != 1 {
		t.Fatalf("a quarter of the way, the cover shows at %v", moving)
	}
	between := func(v, a, b int) bool { return min(a, b) < v && v < max(a, b) }
	c, c1 := moving[0].Min.Add(moving[0].Size().Div(2)), to[0].Min.Add(to[0].Size().Div(2))
	if !between(c.X, at.X, c1.X) || !between(c.Y, at.Y, c1.Y) {
		t.Errorf("a quarter of the way from %v to %v, the cover is at %v", from, to[0], moving)
	}
}

// still reports whether the page area shows the same pixels just after
// change as once everything settled.
func still(t *testing.T, a *testApp, tt *ui.Tester, change func()) bool {
	t.Helper()
	page := image.Rect(sidebarDefaultWidth, topBarHeight, windowWidth, windowHeight-playerBarHeight)
	change()
	tt.Frame()
	tt.Advance(motionOpenAlbum / 4)
	tt.Frame()
	first := bytes.Clone(tt.Image().SubImage(page).(*image.RGBA).Pix)
	a.settleCovers(t, tt)
	return bytes.Equal(first, tt.Image().SubImage(page).(*image.RGBA).Pix)
}

// Only a click on its card moves a cover. The keyboard opening an album,
// Back, a new order, the filter field, a resize and the sidebar changing
// the page show the covers in their new places at once.
func TestCoversStayAsGridChanges(t *testing.T) {
	a, tt := coverWindow(t, 12, ui.TesterOptions{})
	if err := tt.Click("Album 002"); err != nil {
		t.Fatal(err)
	}
	a.settleCovers(t, tt)
	for _, c := range []struct {
		what   string
		change func()
	}{
		{"Back returns to the grid", func() { a.nav.Peek().Back() }},
		{"the keyboard opens the album", func() {
			tabTo(t, tt, "Album 002") // the card clicked, where the focus came back
			press(tt, ui.KeyRight, ui.KeyLeft, ui.KeyEnter)
		}},
		{"Back returns again", func() { a.nav.Peek().Back() }},
		{"the order changes", func() { chooseMenu(t, tt, "Sort by Name", "Year") }},
		{"the filter field narrows the grid", func() { typeFilter("002")(t, a, tt) }},
		{"the window narrows", func() { tt.Resize(windowMinWidth, windowHeight) }},
		{"Home replaces Albums", func() { a.nav.Peek().Push("/home") }},
		{"Albums replaces Home", func() { a.nav.Peek().Push("/albums") }},
	} {
		if !still(t, a, tt, c.change) {
			t.Errorf("the covers move as %s", c.what)
		}
	}
}

// Where the desktop asks for less motion, a click on a card fades the
// album page in, its cover in place.
func TestCardClickUnderReduceMotion(t *testing.T) {
	a, tt := coverWindow(t, 12, ui.TesterOptions{ReduceMotion: true})
	from := magentaCovers(tt.Image())[0]
	at := from.Min.Add(from.Size().Div(2))
	tt.ClickAt(ui.Point{X: float32(at.X), Y: float32(at.Y)})
	tt.Advance(motionOpenAlbum / 4)
	tt.Frame()
	moving := magentaCovers(tt.Image())
	a.settleCovers(t, tt)
	to := magentaCovers(tt.Image())
	if len(to) != 1 || len(moving) > 1 || len(moving) == 1 && moving[0] != to[0] {
		t.Errorf("the cover shows at %v on the way and at %v after", moving, to)
	}
}

// Switching account in the Settings window, with the main window on an
// album of the old server, shows the start page of the new library there,
// with no way back and the queue cleared.
func TestAccountSwitchWithBothWindows(t *testing.T) {
	a, _ := newSettingsTestApp(t)
	connectTo(t, a, fakeServer(t, false, "Old A", "Old B"))
	tt := a.window(t)
	prefs := a.tester(t, a.settingsView, settingsWidth, settingsHeight, ui.TesterOptions{})
	if err := tt.Click("Albums"); err != nil {
		t.Fatal(err)
	}
	a.settle(tt)
	if err := tt.Click("Old A"); err != nil {
		t.Fatal(err)
	}
	a.settle(tt)

	next := fakeServer(t, false, "New A", "New B")
	typeServer(t, prefs, next.ServerURL(), "listener", "secret")
	a.waitDrained(t, func() bool { return !a.settings.connecting.Peek() })
	if f := a.settings.failure.Peek(); f != "" {
		t.Fatalf("Connect failed: %s", f)
	}
	a.waitDrained(t, func() bool { return a.lib.Peek() != nil && !a.libState.Peek().syncing })
	a.settle(tt)
	if r := a.nav.Peek(); r.Path() != startPage || r.CanGoBack() {
		t.Errorf("the main window shows %s after the switch, with a way back %v", r.Path(), r.CanGoBack())
	}
	if tt.HasText("Old A") {
		t.Error("the main window still shows the old server's album")
	}
	a.waitState(t, func(s player.State) bool { return len(s.Rows) == 0 })
	if err := tt.Click("Albums"); err != nil {
		t.Fatal(err)
	}
	a.settle(tt)
	if got := shown(tt, "Old A", "New A", "New B"); !slices.Equal(got, []string{"New A", "New B"}) {
		t.Errorf("Albums shows %v after the switch", got)
	}
}

// As the window narrows and the grid loses a column, the card with the
// focus keeps it.
func TestGridKeepsFocusAcrossColumns(t *testing.T) {
	a, tt := gridWindow(t, 200)
	tabTo(t, tt, "Album 000")
	press(tt, ui.KeyRight, ui.KeyRight)
	if !tt.Focused("Album 002") {
		t.Fatal("Right does not move the focus to the third card")
	}
	tt.Resize(windowWidth-cardWidthMedium, windowHeight)
	a.settle(tt)
	if !tt.Focused("Album 002") {
		t.Error("the focus left the card as the grid lost a column")
	}
}
