package app

import (
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/legibet/attacca/internal/library"
)

// favoritesView is the Favorites page: the grid of the favorite albums,
// the most recently added first, narrowed by its filter field, which
// stands while there are favorites. The text of the field and where the
// grid is are the visit's.
func (a *App) favoritesView() {
	text := ui.NewSignal("")
	shown := ui.NewMemoFunc(func() []*library.Album { return matching(a.favorites.Get(), text.Get()) }, slices.Equal)
	has := func() bool { return len(a.favorites.Get()) > 0 }
	sizes := a.coverSizeMenu()
	sizes.visible = has
	bar := pageBar{
		title: func() string { return "Favorites" },
		detail: func() string {
			if !has() {
				return ""
			}
			return plural(len(shown.Get()), "album")
		},
		menus:       []barMenu{sizes},
		filter:      text,
		filterShown: func() bool { return a.hasFilterField("/favorites") },
	}
	a.page(bar, func() {
		const (
			gridShown = iota
			noFavorites
			noMatch
		)
		state := ui.NewMemo(func() int {
			switch {
			case len(shown.Get()) > 0:
				return gridShown
			case has():
				return noMatch
			}
			return noFavorites
		})
		grid := a.albumGrid(shown, &gridPlace{})
		grid.Style(s.Grow(1), s.MinHeight(0)).Hidden(func() bool { return state.Get() != gridShown })
		// New text shows the grid from its top.
		made := false
		ui.Watch(text.Get, func(string, string) {
			if made {
				grid.ScrollTo(0, s.Start)
			}
			made = true
		})
		ui.DynamicOn(state.Get, func(st int) {
			switch st {
			case noFavorites:
				message("No favorites", "Albums you mark with the heart on their page appear here.")
			case noMatch:
				noMatchMessage("favorites", text.Get)
			}
		})
	})
}
