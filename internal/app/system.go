package app

import (
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"
	"github.com/egoist/mygo/ui"

	"github.com/legibet/attacca/internal/library"
	"github.com/legibet/attacca/internal/player"
)

// The parts of the app that belong to the system: the menu bar, Now
// Playing, through which the media keys arrive, and sleep, which pauses
// playback. Run starts them; tests have none.

// volumeStep is how much Increase Volume and Decrease Volume change the
// volume.
const volumeStep = 5

// system keeps the menu bar and Now Playing in step with the app.
type system struct {
	a    *App
	menu *mygo.Menu
	// entry is the queue entry Now Playing shows, 0 for none; info and
	// state are what it was last given, and pos the position, at posAt.
	entry player.EntryID
	info  mygo.NowPlayingInfo
	state mygo.PlaybackState
	pos   time.Duration
	posAt time.Time
}

// startSystem sets the menu bar, takes the commands of Now Playing, and
// pauses playback as the system goes to sleep. Main thread, before the
// window's view runs.
func (a *App) startSystem() {
	sy := &system{a: a, menu: appMenu(a)}
	mygo.App.SetMenu(sy.menu)
	mygo.NowPlaying.OnCommand(func(cmd mygo.MediaCommand, pos time.Duration) {
		switch cmd {
		case mygo.MediaPlay:
			a.player.Resume()
		case mygo.MediaPause:
			a.player.Pause()
		case mygo.MediaNext:
			a.player.Next()
		case mygo.MediaPrevious:
			a.player.Previous()
		case mygo.MediaSeek:
			a.player.Seek(pos)
		}
	})
	mygo.Power.OnSuspend(a.player.Pause)
	a.sys = sy
	sy.update(a.play.state.Peek())
}

// appMenu returns the menu bar: the standard menus of a Mac app, and the
// Playback menu. Its keys are written with CmdOrCtrl, the platform's
// modifier: Cmd alone is the Super key off macOS. Only macOS has the
// application menu, so elsewhere Settings and Quit are File's and Check for
// Updates is Help's. An item is not a handler of the window: what changes
// signals goes through post.
func appMenu(a *App) *mygo.Menu {
	do := func(fn func()) func(*mygo.MenuItem, *mygo.Window) {
		return func(*mygo.MenuItem, *mygo.Window) { fn() }
	}
	posted := func(fn func()) func(*mygo.MenuItem, *mygo.Window) {
		return func(*mygo.MenuItem, *mygo.Window) { a.post(fn) }
	}
	repeat := func(r player.Repeat, label string) *mygo.MenuItem {
		return &mygo.MenuItem{ID: "repeat-" + r.String(), Label: label, Type: mygo.MenuItemRadio,
			Click: do(func() { a.player.SetRepeat(r) })}
	}
	settings := &mygo.MenuItem{Label: "Settings…", Accelerator: "CmdOrCtrl+,", Click: posted(a.openSettings)}
	getInfo := &mygo.MenuItem{Label: "Get Info", Accelerator: "CmdOrCtrl+I", Click: posted(a.showInfoShown)}
	refreshLibrary := &mygo.MenuItem{ID: "refresh-library", Label: "Refresh Library", Accelerator: "CmdOrCtrl+R", Disabled: true, Click: posted(a.refreshLibrary)}
	rescanLibrary := &mygo.MenuItem{ID: "rescan-library", Label: "Rescan Library", Disabled: true, Click: posted(a.rescanLibrary)}
	var app, file []*mygo.MenuItem
	help := &mygo.MenuItem{Role: mygo.RoleHelp}
	if onMac {
		// The app menu's standard items, with Check for Updates
		// and Settings after About.
		app = []*mygo.MenuItem{{Role: mygo.RoleAppMenu, Submenu: []*mygo.MenuItem{
			{Role: mygo.RoleAbout},
			updater.MenuItem(),
			mygo.Separator(),
			settings,
			mygo.Separator(),
			{Role: mygo.RoleServices},
			mygo.Separator(),
			{Role: mygo.RoleHide},
			{Role: mygo.RoleHideOthers},
			{Role: mygo.RoleUnhide},
			mygo.Separator(),
			{Role: mygo.RoleQuit},
		}}}
		file = []*mygo.MenuItem{getInfo, mygo.Separator(), refreshLibrary, rescanLibrary, mygo.Separator(), {Role: mygo.RoleClose}}
	} else {
		file = []*mygo.MenuItem{getInfo, mygo.Separator(), refreshLibrary, rescanLibrary, mygo.Separator(), settings, mygo.Separator(), {Role: mygo.RoleClose}, {Role: mygo.RoleQuit}}
		help = &mygo.MenuItem{Label: "Help", Submenu: []*mygo.MenuItem{updater.MenuItem()}}
	}
	// Space plays and pauses from the window (playbackKeys), not as the
	// Play item's key: a menu takes its keys before a text field could
	// type them.
	return mygo.NewMenu(append(app, []*mygo.MenuItem{
		{Role: mygo.RoleFileMenu, Submenu: file},
		// The standard editing items, Search, which opens the command
		// palette, and Filter, enabled while the page shown has a filter
		// field (followMenus).
		{Role: mygo.RoleEditMenu, Submenu: []*mygo.MenuItem{
			{Role: mygo.RoleUndo},
			{Role: mygo.RoleRedo},
			mygo.Separator(),
			{Role: mygo.RoleCut},
			{Role: mygo.RoleCopy},
			{Role: mygo.RolePaste},
			{Role: mygo.RoleDelete},
			{Role: mygo.RoleSelectAll},
			mygo.Separator(),
			{Label: "Search…", Accelerator: "CmdOrCtrl+K", Click: posted(a.openPalette)},
			{ID: "filter", Label: "Filter", Accelerator: "CmdOrCtrl+F", Disabled: true, Click: posted(a.focusFilter)},
		}},
		{Label: "View", Submenu: []*mygo.MenuItem{
			// Checked while open (followMenus).
			{ID: "now-playing", Label: "Now Playing", Accelerator: "Shift+CmdOrCtrl+F", Type: mygo.MenuItemCheckbox,
				Click: posted(a.toggleNowPlaying)},
			mygo.Separator(),
			{Role: mygo.RoleToggleFullScreen},
		}},
		{Label: "Playback", Submenu: []*mygo.MenuItem{
			{ID: "play", Label: "Play", Click: do(a.player.Toggle)},
			mygo.Separator(),
			{ID: "next", Label: "Next", Accelerator: "CmdOrCtrl+Right", Click: do(a.player.Next)},
			{ID: "previous", Label: "Previous", Accelerator: "CmdOrCtrl+Left", Click: do(a.player.Previous)},
			mygo.Separator(),
			{Label: "Increase Volume", Accelerator: "CmdOrCtrl+Up", Click: do(func() { a.setVolume(a.play.volume.Peek() + volumeStep) })},
			{Label: "Decrease Volume", Accelerator: "CmdOrCtrl+Down", Click: do(func() { a.setVolume(a.play.volume.Peek() - volumeStep) })},
			mygo.Separator(),
			{ID: "shuffle", Label: "Shuffle", Type: mygo.MenuItemCheckbox,
				Click: do(func() { a.player.SetShuffle(!a.play.shuffle.Peek()) })},
			{ID: "repeat", Label: "Repeat", Submenu: []*mygo.MenuItem{
				repeat(player.RepeatOff, "Off"),
				repeat(player.RepeatAll, "All"),
				repeat(player.RepeatOne, "One"),
			}},
			mygo.Separator(),
			// Checked while the panel is open, as MyGo's own Show Sidebar
			// item is (followMenus).
			{ID: "queue", Label: "Show Queue", Accelerator: "Alt+CmdOrCtrl+U", Type: mygo.MenuItemCheckbox,
				Click: posted(a.toggleQueue)},
		}},
		{Role: mygo.RoleWindowMenu},
		help,
	}...))
}

// update follows a change of the player's state to s: the Playback menu
// and Now Playing. Main thread.
func (sy *system) update(s player.State) {
	empty := s.Current.ID == 0
	label := "Play"
	if sy.a.play.playing.Peek() {
		label = "Pause"
	}
	sy.menu.ItemByID("play").SetLabel(label)
	for _, id := range []string{"play", "next", "previous", "shuffle", "repeat", "now-playing"} {
		sy.menu.ItemByID(id).SetEnabled(!empty)
	}
	sy.menu.ItemByID("shuffle").SetChecked(s.Shuffle)
	for _, r := range []player.Repeat{player.RepeatOff, player.RepeatAll, player.RepeatOne} {
		sy.menu.ItemByID("repeat-" + r.String()).SetChecked(s.Repeat == r)
	}
	sy.nowPlaying(s)
}

// menuMarks is the state of the items that follow what the views change.
type menuMarks struct {
	queue, nowPlaying, filter, refresh bool
}

// followMenus keeps Show Queue and Now Playing checked while their views
// are open, Edit › Filter enabled while the page shown has a filter field,
// and Refresh Library and Rescan Library enabled while a server is
// configured and the library is neither reading nor syncing. Views open
// and close the panels and change the page themselves, so the window's
// root view follows those signals, as no model method sees every change.
func (a *App) followMenus() {
	if a.sys == nil {
		return
	}
	ui.Watch(func() menuMarks {
		st := a.libState.Get()
		return menuMarks{
			queue:      a.queue.open.Get(),
			nowPlaying: a.nowPlaying.open.Get(),
			filter:     a.filterShown.Get(),
			refresh:    st.configured && !st.reading && !st.syncing,
		}
	}, func(m, _ menuMarks) {
		a.sys.menu.ItemByID("queue").SetChecked(m.queue)
		a.sys.menu.ItemByID("now-playing").SetChecked(m.nowPlaying)
		a.sys.menu.ItemByID("filter").SetEnabled(m.filter)
		a.sys.menu.ItemByID("refresh-library").SetEnabled(m.refresh)
		a.sys.menu.ItemByID("rescan-library").SetEnabled(m.refresh)
	})
}

// nowPlaying shows the current track in Now Playing: all of it when the
// track changes, and then only the state and the position when playback
// plays, pauses or jumps, as the system advances the position itself.
// Attacca shows nothing there until it first plays, so that its launch
// takes no media keys from another app.
func (sy *system) nowPlaying(s player.State) {
	t := sy.a.play.track.Peek()
	if t == nil || sy.entry == 0 && s.Status == player.Stopped {
		if sy.entry != 0 {
			mygo.NowPlaying.Clear()
			sy.entry = 0
		}
		return
	}
	// Loading keeps the state shown: it lasts a moment at a gapless change
	// of track, and a track loaded while paused stays paused.
	state := sy.state
	switch s.Status {
	case player.Playing:
		state = mygo.PlaybackPlaying
		if !s.Anchor.Advancing {
			state = mygo.PlaybackPaused // buffering
		}
	case player.Paused, player.Stopped:
		state = mygo.PlaybackPaused
	}
	now := time.Now()
	pos := s.PositionAt(now)
	if s.Current.ID != sy.entry {
		sy.entry, sy.state, sy.pos, sy.posAt = s.Current.ID, state, pos, now
		d := describeTrack(t)
		title := d.work
		if t.Work != "" && t.Movement != "" {
			title += ": " + t.Movement
		}
		sy.info = mygo.NowPlayingInfo{
			Title: title, Artist: d.names, Album: t.Album.Name,
			Duration: t.Duration, Position: pos, State: state,
			Commands: mygo.MediaPlay | mygo.MediaPause | mygo.MediaNext | mygo.MediaPrevious | mygo.MediaSeek,
		}
		mygo.NowPlaying.Set(sy.info)
		sy.loadArtwork(s.Current.ID, t.Album.Cover)
		return
	}
	// A jump: the position is away from where Now Playing has it by more
	// than the drift the player corrects as it plays.
	jumped := (sy.shown(now) - pos).Abs() > time.Second
	if state != sy.state || jumped {
		sy.state, sy.pos, sy.posAt = state, pos, now
		mygo.NowPlaying.SetPlayback(state, pos)
	}
}

// shown returns where Now Playing has the position at now: where it was
// last given, which the system advances while playing.
func (sy *system) shown(now time.Time) time.Duration {
	if sy.state == mygo.PlaybackPlaying {
		return sy.pos + now.Sub(sy.posAt)
	}
	return sy.pos
}

// loadArtwork gives Now Playing the cover, at the size of a cover
// systemArtworkSize DIPs long, once its bytes are at hand, if entry is
// still the one shown.
func (sy *system) loadArtwork(entry player.EntryID, cover library.Cover) {
	size := coverRequest(cover, systemArtworkSize)
	go func() {
		data, _, err := sy.a.covers.bytes(cover, size)
		if err != nil {
			return // Now Playing shows no artwork
		}
		sy.a.post(func() {
			if sy.entry != entry {
				return
			}
			now := time.Now()
			sy.pos, sy.posAt = sy.a.play.state.Peek().PositionAt(now), now
			sy.info.Artwork = data
			sy.info.State, sy.info.Position = sy.state, sy.pos
			mygo.NowPlaying.Set(sy.info)
		})
	}()
}

// What the menus ask of the app.

// setVolume sets the volume, unmuting.
func (a *App) setVolume(volume int) {
	a.player.SetVolume(volume)
	if a.play.muted.Peek() {
		a.player.SetMuted(false)
	}
}

// toggleQueue opens or closes the queue panel. Over Now playing, which
// shows no queue, it closes Now playing and leaves the panel open.
func (a *App) toggleQueue() {
	a.queue.open.Set(!a.queue.open.Peek() || a.nowPlaying.open.Peek())
	a.setNowPlaying(false, false)
}

// toggleNowPlaying opens Now playing, or closes it, at once. With an
// empty queue it has nothing to show.
func (a *App) toggleNowPlaying() { a.setNowPlaying(!a.nowPlaying.open.Peek(), false) }

// hasFilterField reports whether the page at path has a filter field:
// Albums and the indexes while a library is shown, an index's entry while
// the library has it, and Favorites while it holds albums. The pages make
// their field by it, and Edit › Filter is enabled by it.
func (a *App) hasFilterField(path string) bool {
	lib := a.lib.Get()
	switch {
	case lib == nil:
		return false
	case path == "/albums":
		return true
	case path == "/favorites":
		return len(a.favorites.Get()) > 0
	}
	for _, ix := range browseIndexes {
		if path == ix.path {
			return true
		}
		if key, ok := strings.CutPrefix(path, ix.entry); ok {
			key, err := url.PathUnescape(key)
			return err == nil && slices.ContainsFunc(ix.facets(lib), func(f *library.Facet) bool { return facetKey(f) == key })
		}
	}
	return false
}

// focusFilter asks the filter field of the page shown to take the focus,
// its text selected, as Edit › Filter does. A page without one, or Now
// playing over the page, leaves the focus where it is. The field follows
// filterFocus (filterField).
func (a *App) focusFilter() {
	if a.filterShown.Peek() {
		a.filterFocus.Set(a.filterFocus.Peek() + 1)
	}
}
