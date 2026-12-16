package app

import (
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/legibet/attacca/internal/library"
)

// Home is the front page: rows of albums, each as many as fit the width,
// under a heading. Recently played shows once an album has been played,
// and Recently added always; each has a link to the album grid in that
// order. Explore is a random selection, with a button that draws another.

// homePage is Home's state, which every visit shows: the albums of each
// row, in their order.
type homePage struct {
	// played are the albums played, the most recently first, and added
	// the library's albums, the most recently added first.
	played, added *ui.Memo[[]*library.Album]
	// explore is Explore's random order, drawn as the first library shows
	// and by its button, which a refresh keeps; explored is the library's
	// albums in it.
	explore  albumOrder
	explored *ui.Memo[[]*library.Album]
}

func newHomePage(lib *ui.Signal[*library.Library], playsRev *ui.Signal[int]) homePage {
	h := homePage{explore: newAlbumOrder(sortRandom)}
	h.played = ui.NewMemoFunc(func() []*library.Album {
		playsRev.Get()
		l := lib.Get()
		if l == nil {
			return nil
		}
		var played []*library.Album
		for _, al := range l.Albums {
			if !al.LastPlayed.IsZero() {
				played = append(played, al)
			}
		}
		library.SortByRecentlyPlayed(played)
		return played
	}, slices.Equal)
	sorted := func(arrange func([]*library.Album)) *ui.Memo[[]*library.Album] {
		return ui.NewMemoFunc(func() []*library.Album {
			l := lib.Get()
			if l == nil {
				return nil
			}
			albums := slices.Clone(l.Albums)
			arrange(albums)
			return albums
		}, slices.Equal)
	}
	h.added = sorted(library.SortByRecentlyAdded)
	h.explored = sorted(h.explore.arrange)
	return h
}

// showAlbums opens the album grid with all the albums in order o, from the
// top, as Home's links do.
func (a *App) showAlbums(o albumSort) {
	a.albums.sort.Set(o)
	a.showSeries("")
}

// homeView is Home, its rows of cards a little smaller than the grid's,
// as many as fit width, the page area's. Each row is one stop of Tab, the
// arrows moving along it.
func (a *App) homeView(width *ui.Memo[float32]) {
	h := &a.home
	a.page(pageBar{title: func() string { return "Home" }}, func() {
		ui.Show(func() bool {
			l := a.lib.Get()
			return l != nil && len(l.Albums) > 0
		}, func() {
			layout := ui.NewMemo(func() gridLayout {
				cols, card := gridColumns(width.Get()-2*pagePadding, homeCardMinWidth)
				return gridLayout{cols, card}
			})
			cardW := func() float32 { return layout.Get().card }
			row := func(title string, albums *ui.Memo[[]*library.Album], action func()) {
				ids := ui.NewMemoFunc(func() []string {
					all := albums.Get()
					ids := make([]string, 0, layout.Get().cols)
					for _, al := range all[:min(layout.Get().cols, len(all))] {
						ids = append(ids, al.ID)
					}
					return ids
				}, slices.Equal)
				ui.Column().Children(func() {
					ui.Row().Style(s.Align(s.Baseline), s.MarginBottom(homeHeadingGap)).Children(func() {
						typeSectionTitle.text(title).Style(s.TextColor(textPrimary), s.Grow(1), s.Shrink(1), s.MinWidth(0))
						action()
					})
					ui.Row().Style(s.Gap(gridGapX), s.Align(s.Start)).FocusGroup(ui.Horizontal).Children(func() {
						ui.For(ids, func(id string) string { return id }, func(id string) {
							a.albumCard(a.lib.Peek().Album(id), cardW)
						})
					})
				})
			}
			showAll := func(o albumSort) func() {
				return func() {
					textLink("Show all", "", textSecondary).Style(typeBody.look).OnClick(func() { a.showAlbums(o) })
				}
			}
			ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Padding(pagePadding)).Children(func() {
				ui.Column().Style(s.Gap(homeRowGap)).Children(func() {
					ui.Show(func() bool { return len(h.played.Get()) > 0 }, func() {
						row("Recently played", h.played, showAll(sortRecentlyPlayed))
					})
					row("Recently added", h.added, showAll(sortRecentlyAdded))
					row("Explore", h.explored, func() {
						// Its icon, not its plate, lines up with the cards' edge.
						iconButton(iconRedraw, iconSize, "Draw another selection").
							Style(s.TextColor(textSecondary), s.AlignSelf(s.Center), s.MarginEnd(-(controlHeight-iconSize)/2)).
							Tooltip("Draw another selection").
							OnClick(func() { h.explore.set(sortRandom, a.lib.Peek().Albums) })
					})
				})
			})
		}, func() { message("No albums", "The library has no albums.") })
	})
}
