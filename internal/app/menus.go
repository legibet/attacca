package app

import (
	"slices"

	"github.com/egoist/mygo/ui"

	"github.com/legibet/attacca/internal/library"
)

// The context menus of albums and of the album page's works and tracks,
// which the album page's More button shares, are the system's menus. Their
// items are in title case, as the system's items are. A menu holds IDs,
// and each item acts on the records of the library shown as it is chosen.

// albumMenu is the menu of the album id: play it, queue it, add it to the
// favorites or remove it, and Get Info.
func (a *App) albumMenu(m *ui.Menu, id string) {
	album := func() *library.Album {
		if l := a.lib.Peek(); l != nil {
			return l.Album(id)
		}
		return nil
	}
	tracks := func() []*library.Track {
		if al := album(); al != nil {
			return al.Tracks
		}
		return nil
	}
	a.playItems(m, func() { a.playTracks(tracks(), 0) }, tracks)
	m.Separator()
	// The item adds or removes, as it said when the menu opened.
	add := !album().Starred
	label, itemID := "Add to Favorites", "favorite-add"
	if !add {
		label, itemID = "Remove from Favorites", "favorite-remove"
	}
	m.Item(label).ID(itemID).OnClick(func() {
		if al := album(); al != nil && al.Starred != add {
			a.toggleFavorite(al)
		}
	})
	m.Item("Get Info").OnClick(func() { a.showInfo(id, "") })
}

// tracksMenu is the menu of a work heading or a track row on the album
// page, of the tracks ids: Play does what a click on the heading or a
// double click on the row does, queuing the album from the first of the
// tracks, and Get Info shows that track.
func (a *App) tracksMenu(m *ui.Menu, ids []string) {
	tracks := func() []*library.Track {
		var tracks []*library.Track
		if l := a.lib.Peek(); l != nil {
			for _, id := range ids {
				if t := l.Track(id); t != nil {
					tracks = append(tracks, t)
				}
			}
		}
		return tracks
	}
	a.playItems(m, func() {
		if ts := tracks(); len(ts) > 0 {
			al := ts[0].Album
			a.playTracks(al.Tracks, slices.Index(al.Tracks, ts[0]))
		}
	}, tracks)
	m.Separator()
	m.Item("Get Info").OnClick(func() { a.showInfo("", ids[0]) })
}

// playItems adds the items every menu starts with: Play, which play does,
// then Play Next and Add to Queue, which take the tracks that tracks
// returns as they are chosen.
func (a *App) playItems(m *ui.Menu, play func(), tracks func() []*library.Track) {
	m.Item("Play").OnClick(play)
	m.Item("Play Next").OnClick(func() { a.playNext(tracks()) })
	m.Item("Add to Queue").OnClick(func() { a.addToQueue(tracks()) })
}

// showAlbum opens the album page of albumID at once, closing Now playing,
// and brings the track trackID into view there, unless it is "".
func (a *App) showAlbum(albumID, trackID string) {
	a.reveal.Set(trackID)
	a.openAlbum(albumID)
}
