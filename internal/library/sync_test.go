package library

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"github.com/legibet/attacca/internal/navidrome"
)

// serve serves albums, songs and artists through a minimal native API. When
// songs is nil, every song request fails.
func serve(t *testing.T, albums []navidrome.Album, songs []navidrome.Song, artists []navidrome.Artist) *navidrome.Client {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /auth/login", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"token": "t"})
	})
	mux.HandleFunc("GET /api/album", func(w http.ResponseWriter, r *http.Request) { writePage(w, r, albums) })
	mux.HandleFunc("GET /api/song", func(w http.ResponseWriter, r *http.Request) {
		if songs == nil {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		writePage(w, r, songs)
	})
	mux.HandleFunc("GET /api/artist", func(w http.ResponseWriter, r *http.Request) { writePage(w, r, artists) })
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	c, err := navidrome.New(srv.URL, "listener", "secret")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// writePage writes the page of all that the request asks for.
func writePage[T any](w http.ResponseWriter, r *http.Request, all []T) {
	start, _ := strconv.Atoi(r.URL.Query().Get("_start"))
	end, _ := strconv.Atoi(r.URL.Query().Get("_end"))
	w.Header().Set("X-Total-Count", strconv.Itoa(len(all)))
	_ = json.NewEncoder(w).Encode(all[min(start, len(all)):min(end, len(all))])
}

// A sync brings the people's sort names with the albums, and the cache
// keeps them.
func TestSync(t *testing.T) {
	albums, songs := fixture(t)
	artists := []navidrome.Artist{{ID: "chopin", Name: "Frédéric Chopin", SortArtistName: "Chopin, Frédéric"}}
	c := serve(t, albums, songs, artists)
	l, err := Sync(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Albums) != 8 || l.Album("box").TrackCount() != 8 || l.ServerURL != c.ServerURL() || l.User != "listener" {
		t.Errorf("synced library is incomplete: %d albums, server %q, user %q", len(l.Albums), l.ServerURL, l.User)
	}
	path := filepath.Join(t.TempDir(), "library.cache")
	if err := l.Save(path); err != nil {
		t.Fatal(err)
	}
	cached, err := Load(path, l.ServerURL, l.User)
	if err != nil {
		t.Fatal(err)
	}
	for _, lib := range []*Library{l, cached} {
		i := slices.IndexFunc(lib.Composers, func(f *Facet) bool { return f.ID == "chopin" })
		if i < 0 || lib.Composers[i].SortName != "Chopin, Frédéric" {
			t.Errorf("Chopin's sort name is lost")
		}
	}
}

func TestSyncFailsWithoutPartialLibrary(t *testing.T) {
	albums, _ := fixture(t)
	l, err := Sync(context.Background(), serve(t, albums, nil, nil))
	if err == nil || l != nil {
		t.Fatalf("got library %v and error %v, want only an error", l, err)
	}
}

// TestSyncRejectsInconsistentDownload covers what a server scan running
// during the download leaves behind.
func TestSyncRejectsInconsistentDownload(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(albums []navidrome.Album, songs []navidrome.Song) ([]navidrome.Album, []navidrome.Song)
	}{
		{"duplicate album", func(a []navidrome.Album, s []navidrome.Song) ([]navidrome.Album, []navidrome.Song) {
			return append(a, a[0]), s
		}},
		{"duplicate song", func(a []navidrome.Album, s []navidrome.Song) ([]navidrome.Album, []navidrome.Song) {
			return a, append(s, s[0])
		}},
		{"song of an unknown album", func(a []navidrome.Album, s []navidrome.Song) ([]navidrome.Album, []navidrome.Song) {
			s[0].AlbumID = "rescanned"
			return a, s
		}},
		{"album without songs", func(a []navidrome.Album, s []navidrome.Song) ([]navidrome.Album, []navidrome.Song) {
			return a, slices.DeleteFunc(s, func(x navidrome.Song) bool { return x.AlbumID == "quartet" })
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			albums, songs := tc.change(fixture(t))
			l, err := Sync(context.Background(), serve(t, albums, songs, nil))
			if !errors.Is(err, errInconsistent) || l != nil {
				t.Fatalf("got library %v and error %v, want errInconsistent", l, err)
			}
		})
	}
}

// API-key-only clients sync through OpenSubsonic endpoints, degrade missing
// native-only tags cleanly, and round-trip through the disk cache.
func TestSyncOpenSubsonicFallback(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/auth/login", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "password login disabled", http.StatusForbidden)
	})
	mux.HandleFunc("/rest/getAlbumList2", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subsonic-response": map[string]any{
				"status": "ok",
				"albumList2": map[string]any{
					"album": []map[string]any{
						{"id": "al1", "name": "Goldberg Variations", "artist": "Glenn Gould", "artistId": "gould"},
					},
				},
			},
		})
	})
	mux.HandleFunc("/rest/getAlbum", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subsonic-response": map[string]any{
				"status": "ok",
				"album": map[string]any{
					"id":      "al1",
					"name":    "Goldberg Variations",
					"artists": []map[string]any{{"id": "gould", "name": "Glenn Gould"}},
					"year":    1981,
					"song": []map[string]any{
						{"id": "tr1", "title": "Aria", "albumId": "al1", "discNumber": 1, "track": 1, "duration": 185, "suffix": "flac"},
					},
				},
			},
		})
	})
	mux.HandleFunc("/rest/getArtists", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subsonic-response": map[string]any{
				"status": "ok",
				"artists": map[string]any{
					"index": []map[string]any{{
						"name":   "G",
						"artist": []map[string]any{{"id": "gould", "name": "Glenn Gould", "sortName": "Gould, Glenn"}},
					}},
				},
			},
		})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	c, err := navidrome.NewWithAPIKey(srv.URL, "nd-api-key")
	if err != nil {
		t.Fatal(err)
	}
	l, err := Sync(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Albums) != 1 || l.Album("al1").TrackCount() != 1 || l.User != "" {
		t.Fatalf("unexpected synced library: %d albums, user %q", len(l.Albums), l.User)
	}
	path := filepath.Join(t.TempDir(), "library.cache")
	if err := l.Save(path); err != nil {
		t.Fatal(err)
	}
	cached, err := Load(path, l.ServerURL, l.User)
	if err != nil {
		t.Fatal(err)
	}
	if len(cached.Performers) != 1 || cached.Performers[0].SortName != "Gould, Glenn" {
		t.Errorf("cached performers = %+v", cached.Performers)
	}
}
