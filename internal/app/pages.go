package app

import (
	"cmp"
	"net/url"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/legibet/attacca/internal/library"
)

// section is an entry of the sidebar and the page it opens.
type section struct {
	path  string
	title string
	icon  *ui.SVG
}

var sections = []section{
	{"/home", "Home", iconHome},
	{"/albums", "Albums", iconAlbums},
	{"/composers", "Composers", iconComposers},
	{"/performers", "Performers", iconPerformers},
	{"/genres", "Genres", iconGenres},
	{"/labels", "Labels", iconLabels},
	{"/favorites", "Favorites", iconFavorites},
}

const startPage = "/home"

// browseIndex is one of the indexes of composers, performers, genres and
// labels.
type browseIndex struct {
	path  string // the index's page
	entry string // an entry's page, before the entry's key
	title string
	noun  string // what an entry is, to count them
	// facets returns the entries of the index in a library.
	facets func(l *library.Library) []*library.Facet
}

const (
	ixComposers = iota
	ixPerformers
	ixGenres
	ixLabels
)

var browseIndexes = [...]browseIndex{
	ixComposers:  {"/composers", "/composer/", "Composers", "composer", func(l *library.Library) []*library.Facet { return l.Composers }},
	ixPerformers: {"/performers", "/performer/", "Performers", "performer", func(l *library.Library) []*library.Facet { return l.Performers }},
	ixGenres:     {"/genres", "/genre/", "Genres", "genre", func(l *library.Library) []*library.Facet { return l.Genres }},
	ixLabels:     {"/labels", "/label/", "Labels", "label", func(l *library.Library) []*library.Facet { return l.Labels }},
}

// entryPath returns the path of the page of the entry of index ix with
// key.
func entryPath(ix int, key string) string { return browseIndexes[ix].entry + url.PathEscape(key) }

// facetKey identifies an entry in its index: a person by ID, a tag value
// by itself.
func facetKey(f *library.Facet) string { return cmp.Or(f.ID, f.Name) }

// sectionOf returns the section the page at path belongs to, or none. An
// album page belongs to Albums, wherever it was opened from, and an entry
// of an index to that index.
func sectionOf(path string) section {
	if strings.HasPrefix(path, "/album/") {
		path = "/albums"
	}
	for _, ix := range browseIndexes {
		if strings.HasPrefix(path, ix.entry) {
			path = ix.path
		}
	}
	for _, sec := range sections {
		if path == sec.path {
			return sec
		}
	}
	return section{}
}

// showPage opens the page at path, closing Now playing and the enlarged
// cover, as a link outside the router's pages does; the page shown, it
// leaves as it is.
func (a *App) showPage(path string) {
	a.setNowPlaying(false, false)
	a.enlarged.open.Set(false)
	a.nav.Peek().Push(path)
}

// pages shows the pages of router r, in a page area width DIPs wide.
func (a *App) pages(r *ui.Router, width *ui.Memo[float32]) ui.Element {
	return r.View(func(rt *ui.Route) {
		switch {
		case rt.Match("/home"):
			rt.Title("Home")
			a.homeView(width)
			return
		case rt.Match("/favorites"):
			rt.Title("Favorites")
			a.favoritesView()
			return
		case rt.Match("/albums"):
			rt.Title("Albums")
			a.albumsView()
			return
		case rt.Match("/album/{id}"):
			id := rt.Param("id")
			rt.Title(func() string {
				if lib := a.lib.Get(); lib != nil {
					if al := lib.Album(id); al != nil {
						return al.Name
					}
				}
				return ""
			})
			a.albumPage(id, rt.Page(), width)
			return
		default:
			for i, ix := range browseIndexes {
				if rt.Match(ix.path) {
					rt.Title(ix.title)
					a.indexView(i, width)
					return
				}
			}
			for ix := range browseIndexes {
				if rt.Match(browseIndexes[ix].entry + "{key}") {
					a.entryPage(rt, ix, rt.Param("key"))
					return
				}
			}
		}
	})
}
