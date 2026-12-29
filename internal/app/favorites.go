package app

import (
	"log"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/legibet/attacca/internal/library"
	"github.com/legibet/attacca/internal/navidrome"
)

// Favorites apply to albums. The heart on the album page changes the
// library shown at once and sends the change to the server, one change
// after another in the order they were made; when the server refuses the
// latest change asked for an album, the heart goes back and a toast says
// why.

// favoriteChange is a change to the favorites made while a refresh of the
// library runs, to make again in the copy the refresh brings (refreshed).
type favoriteChange struct {
	albumID string
	on      bool
	at      time.Time
}

// favoriteWrite is a change to the favorites to send to the server of
// client. wasOn and was are the album's state before it as the server
// last took it, where a refusal goes back to: whether it was a favorite,
// and since when.
type favoriteWrite struct {
	client        *navidrome.Client
	gen           uint64
	albumID, name string
	on, wasOn     bool
	was           time.Time
}

// toggleFavorite adds the album to the favorites or removes it, and sends
// the change to the server. Main thread.
func (a *App) toggleFavorite(al *library.Album) {
	w := favoriteWrite{a.client.Load(), a.currentServerGen(), al.ID, al.Name, !al.Starred, al.Starred, al.StarredAt}
	a.setFavorite(w.albumID, w.on, time.Now())
	if w.client == nil {
		return
	}
	a.favoriteWrites = append(a.favoriteWrites, w)
	if len(a.favoriteWrites) == 1 {
		a.sendFavorite()
	}
}

// sendFavorite sends the first of the changes to the favorites waiting,
// and the next once it is done. Main thread.
func (a *App) sendFavorite() {
	w := a.favoriteWrites[0]
	ctx, gen := a.serverScope()
	go func() {
		var err error
		if w.on {
			err = w.client.Star(ctx, w.albumID)
		} else {
			err = w.client.Unstar(ctx, w.albumID)
		}
		if ctx.Err() != nil {
			return
		}
		a.post(func() {
			if ctx.Err() != nil || a.currentServerGen() != gen {
				return
			}
			if len(a.favoriteWrites) == 0 || a.favoriteWrites[0] != w {
				return
			}
			a.favoriteWrites = a.favoriteWrites[1:]
			if err != nil {
				log.Printf("attacca: %v", err)
				a.favoriteRefused(w, err)
			}
			if len(a.favoriteWrites) > 0 {
				a.sendFavorite()
			}
		})
	}()
}

// favoriteRefused undoes a change the server refused and says so, unless
// the app has left that server or the listener has changed the album
// again since: the change waiting to be sent then decides, and goes back
// to where this one started if it is refused too. Main thread.
func (a *App) favoriteRefused(w favoriteWrite, err error) {
	later := slices.IndexFunc(a.favoriteWrites, func(x favoriteWrite) bool {
		return sameAccount(x.client, w.client) && x.albumID == w.albumID
	})
	if later >= 0 {
		a.favoriteWrites[later].wasOn, a.favoriteWrites[later].was = w.wasOn, w.was
		return
	}
	lib := a.lib.Peek()
	if w.wasOn == w.on || !sameAccount(a.client.Load(), w.client) || lib == nil || lib.Album(w.albumID) == nil {
		return // nothing to undo, or no longer the server shown
	}
	a.setFavorite(w.albumID, w.wasOn, w.was)
	title := "Couldn’t add “" + w.name + "” to favorites"
	if !w.on {
		title = "Couldn’t remove “" + w.name + "” from favorites"
	}
	toast := ui.Toast{Title: title, Description: err.Error(), Type: "error", Timeout: toastErrorTime}
	a.notices.Set(append(slices.Clip(a.notices.Peek()), toast))
}

// sameAccount reports whether x and y are clients of one server and user,
// as a client and the one a reconnect puts in its place are.
func sameAccount(x, y *navidrome.Client) bool {
	return x != nil && y != nil && x.ServerURL() == y.ServerURL() && x.User() == y.User()
}

// setFavorite changes the favorites in the library shown, and keeps the
// change while a refresh runs. Main thread.
func (a *App) setFavorite(albumID string, on bool, at time.Time) {
	a.lib.Peek().SetFavorite(albumID, on, at)
	a.favoritesRev.Set(a.favoritesRev.Peek() + 1)
	if a.libState.Peek().syncing {
		a.favoriteChanges = append(a.favoriteChanges, favoriteChange{albumID, on, at})
	}
}
