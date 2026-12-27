package app

import (
	"errors"
	"net/url"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/legibet/attacca/internal/navidrome"
	"github.com/legibet/attacca/internal/player"
)

func init() {
	addFrames(
		frameScreen{"shell", windowWidth, windowHeight, shellScreen, nil},
		frameScreen{"shell-min", windowMinWidth, windowMinHeight, shellScreen, nil},
		// The first download of a library, with no copy on disk.
		frameScreen{"shell-loading", windowWidth, windowHeight, func(t *testing.T) (*testApp, func()) {
			a, view := shellScreen(t)
			a.libState.Set(libraryState{configured: true, syncing: true})
			return a, view
		}, nil},
		// A failed initial load of the library, with recovery actions.
		frameScreen{"shell-failed", windowWidth, windowHeight, func(t *testing.T) (*testApp, func()) {
			a, view := shellScreen(t)
			a.libState.Set(libraryState{configured: true, err: &url.Error{Op: "Get", URL: "http://music.local", Err: errors.New("connection refused")}})
			return a, view
		}, nil},

		// The sidebar at its narrowest and widest, the widest giving way in
		// the smallest window, and Search under the pointer and with the
		// focus.
		frameScreen{"sidebar-180", windowWidth, windowHeight, withSidebar(sidebarMinWidth, albumsScreen), nil},
		frameScreen{"sidebar-320", windowWidth, windowHeight, withSidebar(sidebarMaxWidth, albumsScreen), nil},
		frameScreen{"sidebar-320-min", windowMinWidth, windowMinHeight, withSidebar(sidebarMaxWidth, albumsScreen), nil},
		frameScreen{"sidebar-search-hover", windowWidth, windowHeight, albumsScreen, func(t *testing.T, a *testApp, tt *ui.Tester) {
			if err := tt.Hover("Search"); err != nil {
				t.Fatal(err)
			}
		}},
		frameScreen{"sidebar-search-focus", windowWidth, windowHeight, albumsScreen, func(t *testing.T, a *testApp, tt *ui.Tester) {
			tt.MoveTo(ui.Point{X: 1, Y: 1})
			tt.Key(0, ui.KeyTab)
		}},

		// The strip that says why playback stopped, in the smallest window.
		frameScreen{"error-strip", windowMinWidth, windowMinHeight, func(t *testing.T) (*testApp, func()) {
			a, view := libraryScreen(t)
			a.play.state.Set(player.State{Status: player.Stopped, Error: "Couldn’t play the track: 5.1 audio is not supported."})
			return a, view
		}, nil},

		// A page's top bar with every part, filters off and on, in the widest
		// window and in the narrowest page area.
		frameScreen{"top-bar", windowWidth, 2 * topBarHeight, barScreen(false), nil},
		frameScreen{"top-bar-filtered", windowWidth, 2 * topBarHeight, barScreen(true), nil},
		frameScreen{"top-bar-narrow", windowMinWidth - queueWidth, 2 * topBarHeight, barScreen(true), nil},
	)
}

// barScreen is the sidebar beside a page's top bar, testBar(filtered).
func barScreen(filtered bool) func(t *testing.T) (*testApp, func()) {
	return func(t *testing.T) (*testApp, func()) {
		a := newTestApp(t)
		a.nav.Replace("/albums")
		bar := testBar(filtered)
		return a, withTrafficLights(func() {
			ui.Current().SetThemes(lightTheme, darkTheme)
			width := ui.NewMemo(func() float32 { return sidebarDefaultWidth })
			ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Stretch)).Children(func() {
				a.sidebar(width)
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Background(canvas)).Children(func() { a.topBar(bar) })
			})
		})
	}
}

// shellScreen is the window on Albums with no server set up.
func shellScreen(t *testing.T) (*testApp, func()) {
	a := newTestApp(t)
	a.nav.Replace("/albums")
	return a, withTrafficLights(a.view)
}

// libraryScreen is the window on Albums, a library shown.
func libraryScreen(t *testing.T) (*testApp, func()) {
	a, view := shellScreen(t)
	a.libState.Set(libraryState{configured: true})
	a.setLibrary(fakeLibrary(3))
	return a, view
}

// withSidebar is setup with the sidebar's edge dragged to w.
func withSidebar(w float32, setup func(t *testing.T) (*testApp, func())) func(t *testing.T) (*testApp, func()) {
	return func(t *testing.T) (*testApp, func()) {
		a, view := setup(t)
		cur := a.settings.current.Peek()
		cur.SidebarWidth = w
		a.settings.current.Set(cur)
		return a, view
	}
}

func TestSidebarDrivesRouter(t *testing.T) {
	a := newTestApp(t)
	tt := a.window(t)
	path := func() string { return a.nav.Path() }

	if err := tt.Click("Composers"); err != nil {
		t.Fatal(err)
	}
	if got := path(); got != "/composers" {
		t.Fatalf("path %q after choosing Composers", got)
	}
	if !titled(tt, "Composers") {
		t.Error("the top bar does not title the page Composers")
	}
	if n, _ := tt.AccessNamed("Composers"); n.Current != ui.CurrentPage {
		t.Error("the sidebar does not show Composers as the current page")
	}

	if err := tt.Click("Back"); err != nil {
		t.Fatal(err)
	}
	if got := path(); got != startPage {
		t.Errorf("path %q after Back, want %q", got, startPage)
	}
	if err := tt.Click("Forward"); err != nil {
		t.Fatal(err)
	}
	if got := path(); got != "/composers" {
		t.Errorf("path %q after Forward", got)
	}
}

// titled reports whether the top bar shows title.
func titled(tt *ui.Tester, title string) bool {
	for _, n := range tt.AccessAll() {
		b := n.Bounds
		if n.Name == title && b.X > sidebarDefaultWidth && b.Y+b.H <= topBarHeight {
			return true
		}
	}
	return false
}

// A page that lacks its record says so, and shows the record once a
// library has it.
func TestMissingRecordPage(t *testing.T) {
	a := newTestApp(t)
	a.libState.Set(libraryState{configured: true})
	a.setLibrary(fakeLibrary(1))
	a.nav.Replace("/album/al009")
	tt := a.window(t)
	if !tt.HasText("This album is not in the library.") {
		t.Errorf("the page says %v", tt.Texts())
	}
	a.setLibrary(fakeLibrary(10))
	tt.Frame()
	if tt.HasText("This album is not in the library.") || !tt.HasText("Album 009") {
		t.Errorf("with the album in the library the page says %v", tt.Texts())
	}
}

// barApp mounts a page's top bar with bar in a page area width DIPs wide,
// beside a sidebar as wide as its default, in a window as high as the
// smallest.
func barApp(t *testing.T, a *testApp, bar pageBar, width float32) *ui.Tester {
	t.Helper()
	return a.tester(t, func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Stretch)).Children(func() {
			ui.Box().Style(s.Width(sidebarDefaultWidth), s.NoShrink(true))
			ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() { a.topBar(bar) })
		})
	}, sidebarDefaultWidth+width, windowMinHeight, ui.TesterOptions{})
}

// testBar is a bar of Albums with a count, the filter menu off or on, the
// sort, the cover size and the filter field.
func testBar(filtered bool) pageBar {
	filterValue := func() string {
		if filtered {
			return "Romantic · Original Masters"
		}
		return "All albums"
	}
	return pageBar{
		title:  func() string { return "Albums" },
		detail: func() string { return "1,234 albums" },
		menus: []barMenu{
			{label: filterValue, value: filterValue, icon: iconFilter, shortAt: barShortFilters,
				on: func() bool { return filtered }, build: func(*ui.Menu) {}},
			{label: func() string { return "Sort by Recently added" }, prefix: "Sort by", value: func() string { return "Recently added" },
				icon: iconSort, shortAt: barSortIcon, build: func(*ui.Menu) {}},
			{label: func() string { return "Cover size" }, value: func() string { return "" }, icon: iconCovers, build: func(*ui.Menu) {}},
		},
		filter: ui.NewSignal(""),
	}
}

// The top bar keeps its title whole: where room is short, the filter
// field, the sort, the filter menu and the count give way first, with the
// filter off and on; and they give way only where room is short.
func TestTopBarKeepsTitle(t *testing.T) {
	titleWidth := func(width float32, filtered bool) (float32, *ui.Tester) {
		t.Helper()
		a := newTestApp(t)
		tt := barApp(t, a, testBar(filtered), width)
		a.settle(tt)
		r, ok := tt.Find("Albums")
		if !ok {
			t.Fatal("no title in the top bar")
		}
		return r.W, tt
	}
	whole, tt := titleWidth(1500, false)
	if !tt.HasText("All albums") || !tt.HasText("Recently added") || !tt.HasText("1,234 albums") {
		t.Errorf("a wide bar gives way: %v", tt.Texts())
	}
	// The smallest window, with the queue open.
	narrow := float32(windowMinWidth - sidebarDefaultWidth - queueWidth)
	for _, filtered := range []bool{false, true} {
		if w, _ := titleWidth(narrow, filtered); w < whole {
			t.Errorf("in the narrowest page area, filtered %v, the title is %v wide, not %v", filtered, w, whole)
		}
	}
}

// The sidebar's edge drags between the sidebar's narrowest and widest, the
// width outlasts a relaunch, and a double click returns it to its default.
func TestSidebarEdgeDrags(t *testing.T) {
	a, _ := newSettingsTestApp(t)
	tt := a.window(t)
	// width returns the sidebar's width, as its rows show it.
	width := func(tt *ui.Tester) float32 {
		t.Helper()
		r, ok := tt.Find("Home")
		if !ok {
			t.Fatal("no Home in the sidebar")
		}
		return r.X + r.W + space3
	}
	drag := func(from, to float32) {
		tt.Press(ui.Point{X: from, Y: 300}, 0)
		tt.MoveTo(ui.Point{X: to, Y: 300})
		tt.Release(ui.Point{X: to, Y: 300})
		tt.Frame()
	}
	tt.MoveTo(ui.Point{X: sidebarDefaultWidth, Y: 300})
	if tt.Cursor() != s.CursorResizeEW {
		t.Error("the edge does not show the resize cursor")
	}
	drag(sidebarDefaultWidth, sidebarDefaultWidth+40)
	if w := width(tt); w != sidebarDefaultWidth+40 {
		t.Fatalf("a drag of 40 makes the sidebar %v wide", w)
	}
	for _, tc := range []struct{ to, want float32 }{{600, sidebarMaxWidth}, {40, sidebarMinWidth}, {600, sidebarMaxWidth}} {
		drag(width(tt), tc.to)
		if w := width(tt); w != tc.want {
			t.Errorf("a drag to %v makes the sidebar %v wide, want %v", tc.to, w, tc.want)
		}
	}

	b := newTestApp(t)
	b.settings.path, b.settings.secrets = a.settings.path, fakeSecrets{}
	b.loadSettings()
	tb := b.window(t)
	if w := width(tb); w != sidebarMaxWidth {
		t.Errorf("after a relaunch the sidebar is %v wide", w)
	}
	// The smallest window keeps the page area its room.
	tb.Resize(windowMinWidth, windowMinHeight)
	tb.Frame()
	if w := width(tb); w != sidebarDefaultWidth {
		t.Errorf("in the smallest window the sidebar is %v wide", w)
	}

	tt.ClickCount(ui.Point{X: sidebarMaxWidth, Y: 300}, 2)
	tt.Frame()
	if w := width(tt); w != sidebarDefaultWidth || a.settings.file.SidebarWidth != sidebarDefaultWidth {
		t.Errorf("a double click makes the sidebar %v wide and saves %v", w, a.settings.file.SidebarWidth)
	}
}

// Tab starts at Search, which is never the current page.
func TestTabStartsAtSearch(t *testing.T) {
	a := newTestApp(t)
	tt := a.window(t)
	tt.Key(0, ui.KeyTab)
	if !tt.Focused("Search") {
		t.Error("Tab does not start at Search")
	}
	if n, _ := tt.AccessNamed("Search"); n.Current != ui.CurrentNone {
		t.Error("Search shows as the current page")
	}
}

// Where the desktop puts the window buttons at the right of the title
// bar, as GNOME does, the top bar ends clear of them.
func TestTopBarClearsWindowButtons(t *testing.T) {
	const buttons = 120
	a := newTestApp(t)
	tt := barApp(t, a, testBar(false), windowWidth-sidebarDefaultWidth)
	tt.SetTitleBar(ui.TitleBar{Height: 46, Right: buttons, Bottom: 46})
	a.settle(tt)
	found := false
	for _, n := range tt.AccessAll() {
		b := n.Bounds
		if b.Y+b.H > topBarHeight {
			continue
		}
		found = found || n.Name == "Filter"
		if b.X+b.W > windowWidth-buttons {
			t.Errorf("%q reaches under the window buttons, to %v", n.Name, b.X+b.W)
		}
	}
	if !found {
		t.Error("no filter field in the top bar")
	}
}

// Escape in the filter field clears its text, as does the button in it.
func TestFilterFieldClears(t *testing.T) {
	a := newTestApp(t)
	bar := testBar(false)
	tt := barApp(t, a, bar, windowWidth-sidebarDefaultWidth)
	if err := tt.Click("Filter"); err != nil {
		t.Fatal(err)
	}
	tt.Type("bach")
	tt.Key(0, ui.KeyEscape)
	if got := bar.filter.Peek(); got != "" || !tt.Focused("Filter") {
		t.Errorf("after Escape the field holds %q, focused %v", got, tt.Focused("Filter"))
	}
	tt.Type("bach")
	if err := tt.Click("Clear filter"); err != nil {
		t.Fatal(err)
	}
	if got := bar.filter.Peek(); got != "" || !tt.Focused("Filter") {
		t.Errorf("after Clear filter the field holds %q, focused %v", got, tt.Focused("Filter"))
	}
}

// Space plays and pauses wherever the focus is, also on a button, and
// while nothing has it, but not in a text field, which takes it as text
// until Escape, in the empty field, lets go of the focus.
func TestSpacePlaysAndPauses(t *testing.T) {
	a := newTestApp(t)
	a.setLibrary(fakeLibrary(1))
	a.player.Add([]string{"soal000"})
	a.flush(t)
	text := ui.NewSignal("")
	clicks := 0
	tt := a.tester(t, func() {
		root := ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill))
		a.playbackKeys(root)
		root.Children(func() {
			secondaryButton(nil, "Button").OnClick(func() { clicks++ })
			filterField(text, ui.NewSignal(0), func() float32 { return filterFieldWidth })
		})
	}, 400, 300, ui.TesterOptions{})
	// space reports whether Space reached the player, which tries to play
	// and fails without a server.
	space := func() bool {
		t.Helper()
		a.player.DismissError()
		a.flush(t)
		tt.Key(0, ui.KeySpace)
		return a.triedToPlay(t)
	}

	if !space() {
		t.Error("Space with nothing focused does not play")
	}
	if err := tt.Click("Button"); err != nil {
		t.Fatal(err)
	}
	clicks = 0
	if played := space(); !played || clicks > 0 {
		t.Errorf("Space on a button: played %v, clicked %d times", played, clicks)
	}
	if err := tt.Click("Filter"); err != nil {
		t.Fatal(err)
	}
	if space() {
		t.Error("Space in a text field plays")
	}
	tt.Type(" ")
	if text.Peek() != " " {
		t.Errorf("the field holds %q", text.Peek())
	}
	// Escape clears the field, and once more leaves it.
	tt.Key(0, ui.KeyEscape)
	tt.Key(0, ui.KeyEscape)
	if !space() {
		t.Error("Space after Escape left the field does not play")
	}
}

// On stageFailed, noLibrary formats auth and network errors with loginError,
// renders Try again and Open Settings buttons, and clicking Try again retries
// loading the library.
func TestFailedLibraryRecovery(t *testing.T) {
	s := newScanServer(t, firstScan, "Recovered Album")
	a := newTestApp(t)
	a.client.Store(s.client)
	a.libraryPath = filepath.Join(t.TempDir(), "library.cache")
	a.nav.Replace("/albums")
	a.libState.Set(libraryState{configured: true, err: navidrome.ErrUnauthorized})
	tt := a.window(t)

	if !tt.HasText("Couldn’t load the library") || !tt.HasText("Wrong user name or password.") {
		t.Fatalf("auth error not formatted with loginError: %v", tt.Texts())
	}
	if !hasLabel(tt, "Try again") || !hasLabel(tt, "Open Settings") {
		t.Fatalf("recovery buttons missing on stageFailed")
	}

	a.libState.Set(libraryState{configured: true, err: &url.Error{Op: "Get", URL: "http://music.local", Err: errors.New("dial tcp: refused")}})
	tt.Frame()
	if !tt.HasText("Can’t reach the server at this address.") {
		t.Fatalf("network error not formatted with loginError: %v", tt.Texts())
	}

	if err := tt.Click("Try again"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, a)
	tt.Frame()
	if got := albumNames(a.lib.Peek().Albums); !slices.Equal(got, []string{"Recovered Album"}) {
		t.Errorf("after Try again the app shows %v, want [Recovered Album]", got)
	}
}

var useUpdaterOnce sync.Once

// followMenus disables Refresh Library and Rescan Library when no server is
// configured or while reading or syncing, and enables them when idle.
func TestFollowMenusRefreshItems(t *testing.T) {
	useUpdaterOnce.Do(func() { mygo.Use(updater.New(updater.Options{Language: "en"})) })
	a := newTestApp(t)
	menu := appMenu(a.App)
	a.sys = &system{a: a.App, menu: menu}
	refreshItem := menu.ItemByID("refresh-library")
	rescanItem := menu.ItemByID("rescan-library")
	if refreshItem == nil || rescanItem == nil {
		t.Fatal("refresh-library or rescan-library missing from appMenu")
	}
	if refreshItem.Accelerator != "CmdOrCtrl+R" {
		t.Errorf("refresh-library accelerator = %q, want CmdOrCtrl+R", refreshItem.Accelerator)
	}

	tt := a.window(t)
	if !refreshItem.Disabled || !rescanItem.Disabled {
		t.Errorf("items enabled without a configured server: refresh=%v rescan=%v", !refreshItem.Disabled, !rescanItem.Disabled)
	}

	for _, tc := range []struct {
		name     string
		state    libraryState
		disabled bool
	}{
		{"reading", libraryState{configured: true, reading: true}, true},
		{"syncing", libraryState{configured: true, syncing: true}, true},
		{"idle", libraryState{configured: true}, false},
		{"failed", libraryState{configured: true, err: errors.New("boom")}, false},
		{"unconfigured", libraryState{}, true},
	} {
		a.libState.Set(tc.state)
		tt.Frame()
		if refreshItem.Disabled != tc.disabled || rescanItem.Disabled != tc.disabled {
			t.Errorf("%s: disabled refresh=%v rescan=%v, want %v", tc.name, refreshItem.Disabled, rescanItem.Disabled, tc.disabled)
		}
	}
}
