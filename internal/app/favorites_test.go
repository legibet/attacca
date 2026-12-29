package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/legibet/attacca/internal/library"
	"github.com/legibet/attacca/internal/navidrome"
)

// starServer is a Subsonic server that records the favorites asked of it
// in the order it answers them, and keeps which albums are favorites. It
// refuses them while refusing is set, and the first when refuseFirst is.
// With holdFirst set, it answers the first request only after holdFirst
// later ones, or after holdTime when none come, as a slow first answer.
type starServer struct {
	mu                    sync.Mutex
	calls                 []string // "star al0", "unstar al0"
	starred               map[string]bool
	refusing, refuseFirst bool
	holdFirst             int
	received, answered    int
	others                chan struct{} // closes once holdFirst later requests are answered
}

// holdTime is how long a starServer holds its first answer at most.
const holdTime = 300 * time.Millisecond

func newStarServer(t *testing.T) (*starServer, *navidrome.Client) {
	t.Helper()
	s := &starServer{starred: map[string]bool{}, others: make(chan struct{})}
	handle := func(name string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("id") != "" {
				t.Errorf("%s sent id=%q instead of albumId", name, r.URL.Query().Get("id"))
			}
			id := r.URL.Query().Get("albumId")
			s.mu.Lock()
			s.received++
			n, hold := s.received, s.holdFirst
			s.mu.Unlock()
			if n == 1 && hold > 0 {
				select {
				case <-s.others:
				case <-time.After(holdTime):
				}
			}
			s.mu.Lock()
			s.calls = append(s.calls, name+" "+id)
			refusing := s.refusing || n == 1 && s.refuseFirst
			if !refusing {
				s.starred[id] = name == "star"
			}
			if n > 1 {
				if s.answered++; s.answered == hold {
					close(s.others)
				}
			}
			s.mu.Unlock()
			resp := map[string]any{"status": "ok"}
			if refusing {
				resp = map[string]any{"status": "failed", "error": map[string]any{"code": 50, "message": "Not allowed"}}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"subsonic-response": resp})
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/rest/star", handle("star"))
	mux.HandleFunc("/rest/unstar", handle("unstar"))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	c, err := navidrome.New(srv.URL, "listener", "secret")
	if err != nil {
		t.Fatal(err)
	}
	return s, c
}

func (s *starServer) called() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.calls)
}

// favoritesApp returns a test app showing a library of three albums,
// al001 named "Sonatas B", its favorites sent to client.
func favoritesApp(t *testing.T, client *navidrome.Client) *testApp {
	t.Helper()
	a := newTestApp(t)
	a.libState.Set(libraryState{configured: true})
	a.setLibrary(favoritesLibrary())
	a.client.Store(client)
	return a
}

func favoritesLibrary() *library.Library {
	albums, songs := fakeEntries("Symphony A", "Sonatas B", "Symphony C")
	return library.New(albums, songs, nil)
}

// heart does what the album page's heart does: it adds the album to the
// favorites, or removes it.
func (a *testApp) heart(id string) { a.toggleFavorite(a.lib.Peek().Album(id)) }

// starred reports whether the library shown has the album a favorite.
func (a *testApp) starred(id string) bool { return a.lib.Peek().Album(id).Starred }

// sent waits until the changes to the favorites are sent.
func (a *testApp) sent(t *testing.T) {
	t.Helper()
	a.waitDrained(t, func() bool { return len(a.favoriteWrites) == 0 })
}

// The heart adds the album to the favorites at once and sends star; the
// favorites list it. A second change sends unstar, and when the server
// refuses it, the album is a favorite again and a toast says why.
func TestHeartSendsFavorites(t *testing.T) {
	server, client := newStarServer(t)
	a := favoritesApp(t, client)
	tt := a.window(t)

	a.heart("al001")
	if !a.starred("al001") {
		t.Fatal("the album is not a favorite at once")
	}
	waitFor(t, func() bool { return len(server.called()) == 1 })
	if got := server.called(); got[0] != "star al001" {
		t.Errorf("the server was asked %v", got)
	}
	if got := a.favorites.Peek(); len(got) != 1 || got[0].ID != "al001" {
		t.Errorf("favorites %v", albumNames(got))
	}

	server.mu.Lock()
	server.refusing = true
	server.mu.Unlock()
	a.sent(t)
	a.heart("al001")
	if a.starred("al001") {
		t.Fatal("the album is still a favorite after the change")
	}
	a.waitDrained(t, func() bool { return a.starred("al001") })
	a.settle(tt)
	if got := server.called(); len(got) != 2 || got[1] != "unstar al001" {
		t.Errorf("the server was asked %v", got)
	}
	if len(a.favorites.Peek()) != 1 {
		t.Error("the album is not among the favorites again")
	}
	if !tt.HasText("Couldn’t remove “Sonatas B” from favorites") || !tt.HasText("Not allowed") {
		t.Errorf("the refusal does not show: %v", tt.Texts())
	}
	if err := tt.Click("Close"); err != nil {
		t.Fatal(err)
	}
	a.settle(tt)
	if tt.HasText("Couldn’t remove “Sonatas B” from favorites") {
		t.Error("the toast stays after Close")
	}
}

// A change to the favorites made while a refresh runs holds in the copy
// the refresh brings, whether or not the server's copy has it.
func TestFavoriteSurvivesRefresh(t *testing.T) {
	a := favoritesApp(t, nil)
	a.libState.Set(libraryState{configured: true, syncing: true})
	a.heart("al001")
	// The server's copy has al000 a favorite, which the listener removes.
	albums, songs := fakeEntries("Symphony A", "Sonatas B", "Symphony C")
	albums[0].Starred = true
	a.heart("al000")
	a.heart("al000")

	a.refreshed(library.New(albums, songs, nil), time.Time{}, nil)
	if !a.starred("al001") || a.starred("al000") {
		t.Errorf("after the refresh al001 is a favorite: %v, al000: %v", a.starred("al001"), a.starred("al000"))
	}
	if got := a.favorites.Peek(); len(got) != 1 || got[0].ID != "al001" {
		t.Errorf("favorites after the refresh: %v", albumNames(got))
	}
}

// Changes to the favorites reach the server in the order they were made,
// even when the server is slow to answer the first: the album ends as the
// heart shows it.
func TestFavoritesReachServerInOrder(t *testing.T) {
	server, client := newStarServer(t)
	server.mu.Lock()
	server.holdFirst = 1
	server.mu.Unlock()
	a := favoritesApp(t, client)

	a.heart("al001") // on
	a.heart("al001") // off
	a.sent(t)
	server.mu.Lock()
	defer server.mu.Unlock()
	if !slices.Equal(server.calls, []string{"star al001", "unstar al001"}) || server.starred["al001"] || a.starred("al001") {
		t.Errorf("the server answered %v and has the album a favorite: %v", server.calls, server.starred["al001"])
	}
}

// A refusal of a change the listener has changed again since takes back
// nothing: the latest change decides.
func TestLateRefusalKeepsLatestChange(t *testing.T) {
	server, client := newStarServer(t)
	server.mu.Lock()
	server.holdFirst, server.refuseFirst = 2, true
	server.mu.Unlock()
	a := favoritesApp(t, client)

	a.heart("al001") // on, refused
	a.heart("al001") // off
	a.heart("al001") // on
	a.sent(t)
	server.mu.Lock()
	defer server.mu.Unlock()
	if !a.starred("al001") || !server.starred["al001"] {
		t.Errorf("after on, off, on with the first refused the heart shows %v and the server has %v", a.starred("al001"), server.starred["al001"])
	}
	if len(a.notices.Peek()) > 0 {
		t.Error("a refusal the listener has overtaken shows")
	}
}

// When every change since the last the server took is refused, the heart
// goes back to that: on, then off, both refused, ends off, with nothing to
// say, as the server has the album as the heart shows it.
func TestRefusalsReturnToServerState(t *testing.T) {
	server, client := newStarServer(t)
	server.mu.Lock()
	server.refusing = true
	server.mu.Unlock()
	a := favoritesApp(t, client)

	a.heart("al001") // on, refused
	a.heart("al001") // off, refused
	a.sent(t)
	if a.starred("al001") {
		t.Error("the heart shows a favorite the server never took")
	}
	if len(a.notices.Peek()) > 0 {
		t.Error("a refusal shows though the album is as the listener left it")
	}
}

// A refusal that comes back after a reconnect to the same server and user
// still takes the change back.
func TestRefusalAfterReconnect(t *testing.T) {
	server, client := newStarServer(t)
	server.mu.Lock()
	server.refusing = true
	server.mu.Unlock()
	a := favoritesApp(t, client)

	a.heart("al001") // on, refused
	again, err := navidrome.New(client.ServerURL(), client.User(), "secret")
	if err != nil {
		t.Fatal(err)
	}
	a.client.Store(again)
	a.sent(t)
	if a.starred("al001") {
		t.Error("the refusal was dropped after the reconnect")
	}
	if n := a.notices.Peek(); len(n) != 1 || n[0].Title != "Couldn’t add “Sonatas B” to favorites" {
		t.Errorf("the refusal says %v", n)
	}
}
