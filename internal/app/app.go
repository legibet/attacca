// Package app is Attacca's user interface: the window, its views and the
// covers they show.
package app

import (
	"context"
	"log"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"
	"github.com/egoist/mygo/ui"

	"github.com/legibet/attacca/internal/library"
	"github.com/legibet/attacca/internal/navidrome"
	"github.com/legibet/attacca/internal/player"
)

// onMac tells the platform Attacca is designed on from the others
// (docs/architecture.md "Platform Differences").
const onMac = runtime.GOOS == "darwin"

// onWindows tells the few differences of Windows from Linux.
const onWindows = runtime.GOOS == "windows"

// App is Attacca's state. What the views show is signals and memos of
// them, made in newApp; the views read them in bindings, and the model's
// methods write them on the main thread.
type App struct {
	win *mygo.Window
	// nav is the router of the window's pages. A change of account resets
	// it to the start page, without history (leaveServer).
	nav    *ui.Router
	covers *coverCache

	// client is the server the library, covers, streams, play reports and
	// favorites go through, nil while none is set up. Connecting in
	// Settings replaces it; the player's goroutine, the cover fetches and
	// favorite changes read it off the main thread too.
	client atomic.Pointer[navidrome.Client]
	// appCtx is cancelled when the app quits; serverCtx is derived from it
	// and rotated with a monotonic serverGen on every server switch or
	// reconnect (rotateServer).
	appCtx       context.Context
	appCancel    context.CancelFunc
	serverMu     sync.Mutex
	serverCtx    context.Context
	serverCancel context.CancelFunc
	serverGen    uint64
	// cacheSaveMu serializes background library.cache writes, cacheSaveSeq
	// drops superseded saves, and cacheSaveWG lets tests wait for writes.
	cacheSaveMu  sync.Mutex
	cacheSaveSeq atomic.Uint64
	cacheSaveWG  sync.WaitGroup
	// settings are the saved settings and the Settings window (settings.go).
	settings settingsModel

	// lib is the library shown, nil until one is loaded; a refresh sets
	// another. The app also changes two things inside the library shown,
	// plays and favorites, and bumps playsRev and favoritesRev as it does:
	// what shows that data reads lib and the revision.
	lib          *ui.Signal[*library.Library]
	playsRev     *ui.Signal[int]
	favoritesRev *ui.Signal[int]
	// libState says where the library stands: whether a server is
	// configured, and whether the latest refresh failed.
	libState *ui.Signal[libraryState]
	// favorites are the favorite albums, the most recently added first.
	favorites *ui.Memo[[]*library.Album]
	// playerLib is lib for the player's goroutine, which reads the
	// durations of tracks.
	playerLib atomic.Pointer[library.Library]
	// libraryPath is the file that keeps a copy of the library, "" for
	// none.
	libraryPath string
	// scanned is the time of the server's last scan read before the
	// library shown was downloaded, zero when unknown, and checking is set
	// while a check asks the server whether it has scanned since
	// (checkLibrary). A check does not set libState.syncing, which records
	// the plays and favorite changes for a refresh to apply again.
	scanned  time.Time
	checking bool

	// section is the sidebar's entry of the page shown (pages.go).
	section *ui.Memo[section]
	// albums is the Albums page's state (albums.go).
	albums albumsPage
	// home is Home's rows (home.go).
	home homePage
	// indexes are the states of the indexes, by ixComposers and the rest
	// (index.go).
	indexes [len(browseIndexes)]indexPage
	// opening is the token of the card whose cover flies to the album page
	// being opened, while a click opens it, 0 otherwise (openAlbumFrom).
	opening uint64
	// reveal is a track the album page shown is to bring into view, ""
	// for none (showAlbum).
	reveal *ui.Signal[string]

	// player plays the queue, and play is its state as the views show it
	// (playback.go).
	player *player.Controller
	play   playback
	// plays are the plays counted while a refresh of the library runs, and
	// favoriteChanges the changes to the favorites.
	plays           []play
	favoriteChanges []favoriteChange
	// favoriteWrites are the changes to the favorites to send, in the
	// order they were made; the first is being sent.
	favoriteWrites []favoriteWrite
	// notices wait to show as toasts, which the window takes from here.
	notices *ui.Signal[[]ui.Toast]

	// sessionPath is the file that keeps the session, "" for none, and
	// session is where saving it stands (playback.go). restoring is the
	// queue the restored session comes back with; saveTimer is the save
	// waiting, due at saveAt.
	sessionPath string
	session     sessionStage
	restoring   []player.EntryID
	saveTimer   *time.Timer
	saveAt      time.Time

	// The panels over or beside the pages.
	queue      queuePanel
	nowPlaying nowPlayingState
	enlarged   enlargedState
	palette    paletteState
	info       infoState

	// filterShown is whether the page shown has a filter field
	// (hasFilterField) that Now playing does not cover, and filterFocus a
	// request to that field to take the focus, counted (focusFilter).
	filterShown *ui.Memo[bool]
	filterFocus *ui.Signal[int]

	// sys keeps the menu bar and the system's Now Playing in step with the
	// app (system.go); nil in tests.
	sys *system

	// postFn runs a function on the main thread as a handler of the
	// window. Tests replace it, as a ui.Tester has no window to post to.
	postFn func(func())
}

// newApp returns the app's state, its covers fetched with fetch and cached
// in coverDir ("" for no disk cache). It has no player yet (startPlayer).
func newApp(fetch fetchFunc, coverDir string) *App {
	appCtx, appCancel := context.WithCancel(context.Background())
	serverCtx, serverCancel := context.WithCancel(appCtx)
	a := &App{
		nav:          newRouter(),
		appCtx:       appCtx,
		appCancel:    appCancel,
		serverCtx:    serverCtx,
		serverCancel: serverCancel,
		lib:          ui.NewSignal[*library.Library](nil),
		playsRev:     ui.NewSignal(0),
		favoritesRev: ui.NewSignal(0),
		libState:     ui.NewSignal(libraryState{}),
		notices:      ui.NewSignalFunc[[]ui.Toast](nil, nil),
		settings:     newSettingsModel(),
		queue:        queuePanel{open: ui.NewSignal(false)},
		nowPlaying:   nowPlayingState{open: ui.NewSignal(false), shown: ui.NewSignal(false)},
		enlarged:     enlargedState{open: ui.NewSignal(false), album: ui.NewSignal("")},
		info:         infoState{open: ui.NewSignal(false), target: ui.NewSignal(infoTarget{})},
		filterFocus:  ui.NewSignal(0),
		reveal:       ui.NewSignal(""),
	}
	a.albums = newAlbumsPage(a.lib)
	a.home = newHomePage(a.lib, a.playsRev)
	for i := range a.indexes {
		a.indexes[i] = newIndexPage(a.lib, &browseIndexes[i])
	}
	a.palette = newPalette(a.lib)
	a.covers = newCoverCache(fetch, coverDir, a.post)
	a.covers.ctx = a.serverContext
	a.favorites = ui.NewMemoFunc(func() []*library.Album {
		a.favoritesRev.Get()
		if lib := a.lib.Get(); lib != nil {
			return lib.Favorites()
		}
		return nil
	}, nil)
	a.section = ui.NewMemo(func() section { return sectionOf(a.nav.Path()) })
	a.filterShown = ui.NewMemo(func() bool { return !a.nowPlaying.open.Get() && a.hasFilterField(a.nav.Location()) })
	a.play = newPlayback(a.lib)
	return a
}

// newRouter returns a router at the start page, with no history. Pages
// replace each other at once, as in other Mac apps. Opening an album
// moves its cover from the card clicked, which the album page sets up.
func newRouter() *ui.Router {
	r := ui.NewRouter(startPage)
	r.Transition = ui.PageNone
	return r
}

// post runs fn on the main thread, as a handler of the window. All results
// of background work reach the views through it.
func (a *App) post(fn func()) { a.postFn(fn) }

// serverScope returns the active server context and its generation.
func (a *App) serverScope() (context.Context, uint64) {
	a.serverMu.Lock()
	defer a.serverMu.Unlock()
	return a.serverCtx, a.serverGen
}

// serverContext returns the active server context.
func (a *App) serverContext() context.Context {
	ctx, _ := a.serverScope()
	return ctx
}

// currentServerGen returns the active server generation.
func (a *App) currentServerGen() uint64 {
	_, gen := a.serverScope()
	return gen
}

// rotateServer cancels the current server context, derives a new one from
// appCtx, advances serverGen, and drops per-server in-flight state. Main thread.
func (a *App) rotateServer() {
	a.serverMu.Lock()
	if a.serverCancel != nil {
		a.serverCancel()
	}
	a.serverCtx, a.serverCancel = context.WithCancel(a.appCtx)
	a.serverGen++
	a.serverMu.Unlock()
	a.checking = false
	a.favoriteWrites = nil
}

// close cancels background work, stops cover cache timers, saves the session
// a last time, and closes the player. Called as the app quits. Main thread.
func (a *App) close() {
	a.appCancel()
	a.covers.close()
	a.endSession()
	if a.player != nil {
		a.player.Close()
	}
}

// setLibrary shows lib in place of the library shown. A library shown
// after none draws Explore's selection, which a refresh keeps. The first
// library shown restores the saved session; each later one removes from
// the queue the tracks it no longer has. Main thread.
func (a *App) setLibrary(lib *library.Library) {
	if a.lib.Peek() == nil {
		a.home.explore.set(sortRandom, lib.Albums)
	}
	a.lib.Set(lib)
	a.albums.dropFilters(lib)
	a.indexes[ixPerformers].dropKind(lib)
	a.playerLib.Store(lib)
	if a.session == sessionUnread {
		a.restoreSession()
		return
	}
	a.removeMissing(entriesOf(a.play.state.Peek().Rows))
}

// entriesOf returns the entries of rows.
func entriesOf(rows []player.Row) []player.Entry {
	entries := make([]player.Entry, len(rows))
	for i, r := range rows {
		entries[i] = r.Entry
	}
	return entries
}

// Run shows Attacca's window and runs the app until it quits.
func Run() error {
	// Most of the live heap is the decoded pixels of covers, which hold no
	// pointers and cost the collector almost nothing to mark. Letting the heap
	// grow to twice its live size before a collection, the default, would
	// spend memory to save little work.
	debug.SetGCPercent(50)
	// The interface is in English only, so the update window is too.
	mygo.Use(updater.New(updater.Options{Language: "en"}))
	mygo.App.WhenReady(func() {
		a := newApp(nil, appDir(mygo.PathCache, "covers"))
		a.covers.fetch = a.fetchCover // reads a.client, so made once a is
		a.settings.path = appDir(mygo.PathUserData, "settings.json")
		a.settings.secrets = mygo.Secrets
		a.loadSettings()
		client, err := a.settings.current.Peek().client(a.settings.password)
		if err != nil {
			log.Printf("attacca: %v", err)
			a.libState.Set(libraryState{configured: true, err: err})
		}
		a.client.Store(client)
		a.startPlayer(player.Config{Output: a.settings.current.Peek().outputOptions()})
		a.startSystem()
		a.sessionPath = appDir(mygo.PathUserData, "session.json")
		a.libraryPath = appDir(mygo.PathUserData, "library.cache")
		width, height := windowWidth, windowHeight
		if onWindows {
			// Windows opens a window at the size asked on a screen too
			// small for it, with its top edge above the screen's.
			work := mygo.Screen.PrimaryDisplay().WorkArea
			width, height = min(width, work.Width), min(height, work.Height)
		}
		a.win = mygo.NewWindow(mygo.WindowOptions{
			Title:                "Attacca",
			Width:                width,
			Height:               height,
			MinWidth:             windowMinWidth,
			MinHeight:            windowMinHeight,
			StateKey:             "main",
			TitleBarStyle:        mygo.TitleBarHiddenInset,
			TrafficLightPosition: &mygo.Point{X: trafficLightX, Y: trafficLightY},
			BackgroundColor:      windowBackground(),
			Content:              ui.View(a.view),
		})
		a.postFn = a.win.Update
		a.startLibrary()
		a.win.OnFocus(a.checkLibrary)
		mygo.App.OnQuit(a.close)
	})
	return mygo.App.Run()
}

// appDir returns the path of name in one of the app's directories, or ""
// when the system has none.
func appDir(kind mygo.PathName, name string) string {
	dir, err := mygo.App.Path(kind)
	if err != nil {
		log.Printf("attacca: %v", err)
		return ""
	}
	return filepath.Join(dir, name)
}
