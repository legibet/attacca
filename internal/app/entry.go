package app

import (
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/legibet/attacca/internal/library"
)

// entryPage is the page of the entry of index ix with key, as the library
// shown has it: its name as the title, a performer's roles and its number
// of albums, and the grid of its albums, newest first, narrowed by its filter
// field; or that the library lacks it. The
// order and the text of the field are the visit's, whatever record a
// refresh brings.
func (a *App) entryPage(rt *ui.Route, ix int, key string) {
	index := browseIndexes[ix]
	facet := ui.NewMemo(func() *library.Facet {
		if l := a.lib.Get(); l != nil {
			facets := index.facets(l)
			if i := slices.IndexFunc(facets, func(f *library.Facet) bool { return facetKey(f) == key }); i >= 0 {
				return facets[i]
			}
		}
		return nil
	})
	order := newAlbumOrder(sortYear)
	text := ui.NewSignal("")
	albums := ui.NewMemoFunc(func() []*library.Album {
		f := facet.Get()
		if f == nil {
			return nil
		}
		albums := slices.Clone(f.Albums)
		order.arrange(albums)
		return albums
	}, slices.Equal)
	shown := ui.NewMemoFunc(func() []*library.Album { return matching(albums.Get(), text.Get()) }, slices.Equal)

	name := func() string {
		if f := facet.Get(); f != nil {
			return f.Name
		}
		return ""
	}
	rt.Title(name)
	has := func() bool { return facet.Get() != nil }
	sizes := a.coverSizeMenu()
	sizes.visible = has
	path := entryPath(ix, key)
	bar := pageBar{
		title: name,
		detail: func() string {
			f := facet.Get()
			if f == nil {
				return ""
			}
			d := plural(len(shown.Get()), "album")
			if len(f.Roles) > 0 {
				d = strings.Join(f.Roles, ", ") + " · " + d
			}
			return d
		},
		menus: []barMenu{sortMenu(order, func() []*library.Album {
			if f := facet.Peek(); f != nil {
				return f.Albums
			}
			return nil
		}, has), sizes},
		filter:      text,
		filterShown: func() bool { return a.hasFilterField(path) },
	}
	a.page(bar, func() {
		ui.Show(has, func() {
			grid := a.albumGrid(shown, &gridPlace{})
			grid.Style(s.Grow(1), s.MinHeight(0)).Hidden(func() bool { return len(shown.Get()) == 0 })
			// A new order or text shows the grid from its top.
			made := false
			ui.WatchFunc(func() struct{} {
				order.sort.Get()
				order.places.Get()
				text.Get()
				return struct{}{}
			}, func(struct{}, struct{}) {
				if made {
					grid.ScrollTo(0, s.Start)
				}
				made = true
			}, nil)
			ui.Show(func() bool { return len(shown.Get()) == 0 }, func() { noMatchMessage("albums", text.Get) })
		}, func() { message("Not in the library", "This "+index.noun+" is not on any album in the library.") })
	})
}
