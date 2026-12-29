package navidrome

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeServer serves /auth/login and a native song list of n songs.
type fakeServer struct {
	n int
	// lie makes X-Total-Count report one more entry than exist.
	lie bool

	mu      sync.Mutex
	logins  int
	valid   string // the token currently accepted
	queries []url.Values
}

func (f *fakeServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.URL.Path {
	case "/auth/login":
		var body struct{ Username, Password string }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Username != "u" || body.Password != "p" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		f.logins++
		f.valid = fmt.Sprintf("token-%d", f.logins)
		_ = json.NewEncoder(w).Encode(map[string]string{"token": f.valid})
	case "/api/song":
		if r.Header.Get("x-nd-authorization") != "Bearer "+f.valid {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		q := r.URL.Query()
		f.queries = append(f.queries, q)
		start, _ := strconv.Atoi(q.Get("_start"))
		end, _ := strconv.Atoi(q.Get("_end"))
		end = min(end, f.n)
		var page []Song
		for i := start; i < end; i++ {
			page = append(page, Song{ID: fmt.Sprintf("s%04d", i)})
		}
		total := f.n
		if f.lie {
			total++
		}
		w.Header().Set("X-Total-Count", strconv.Itoa(total))
		_ = json.NewEncoder(w).Encode(page)
	default:
		http.NotFound(w, r)
	}
}

func newTestClient(t *testing.T, f *fakeServer, password string) *Client {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	c, err := New(srv.URL, "u", password)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestSongsPagesThroughWholeList(t *testing.T) {
	f := &fakeServer{n: 1234}
	c := newTestClient(t, f, "p")
	songs, err := c.Songs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(songs) != 1234 {
		t.Fatalf("got %d songs, want 1234", len(songs))
	}
	seen := map[string]bool{}
	for _, s := range songs {
		if seen[s.ID] {
			t.Fatalf("duplicate song %s", s.ID)
		}
		seen[s.ID] = true
	}
	if len(f.queries) != 3 {
		t.Errorf("made %d page requests, want 3", len(f.queries))
	}
	for _, q := range f.queries {
		if q.Get("missing") != "false" {
			t.Errorf("request without missing=false: %v", q)
		}
		if q.Get("_sort") == "" {
			t.Errorf("request without a stable sort: %v", q)
		}
	}
}

func TestListFailsWhenTotalDoesNotMatch(t *testing.T) {
	c := newTestClient(t, &fakeServer{n: 10, lie: true}, "p")
	if _, err := c.Songs(context.Background()); err == nil {
		t.Fatal("got a partial list without an error")
	}
}

func TestExpiredTokenLogsInAgain(t *testing.T) {
	f := &fakeServer{n: 3}
	c := newTestClient(t, f, "p")
	ctx := context.Background()
	if _, err := c.Songs(ctx); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.valid = "expired-elsewhere"
	f.mu.Unlock()
	if _, err := c.Songs(ctx); err != nil {
		t.Fatalf("after token expiry: %v", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.logins != 2 {
		t.Errorf("logged in %d times, want 2", f.logins)
	}
}

func TestWrongPassword(t *testing.T) {
	c := newTestClient(t, &fakeServer{n: 3}, "wrong")
	_, err := c.Songs(context.Background())
	if !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("got %v, want ErrUnauthorized", err)
	}
}

func TestSubsonicURLs(t *testing.T) {
	c, err := New("http://music.local:4533/", "u", "p")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		raw      string
		endpoint string
		want     url.Values
		absent   []string
	}{
		{c.StreamURL("s1"), "/rest/stream", url.Values{"id": {"s1"}, "format": {"raw"}}, []string{"maxBitRate"}},
		{c.CoverArtURL("al-a1", 600), "/rest/getCoverArt", url.Values{"id": {"al-a1"}, "size": {"600"}}, nil},
		{c.CoverArtURL("al-a1", 0), "/rest/getCoverArt", url.Values{"id": {"al-a1"}}, []string{"size"}},
	} {
		u, err := url.Parse(tc.raw)
		if err != nil {
			t.Fatal(err)
		}
		q := u.Query()
		if u.Host != "music.local:4533" || u.Path != tc.endpoint {
			t.Errorf("%s: wrong endpoint", tc.raw)
		}
		for k, v := range tc.want {
			if q.Get(k) != v[0] {
				t.Errorf("%s: %s = %q, want %q", tc.raw, k, q.Get(k), v[0])
			}
		}
		for _, k := range tc.absent {
			if q.Has(k) {
				t.Errorf("%s: unexpected %s", tc.raw, k)
			}
		}
		sum := md5.Sum([]byte("p" + q.Get("s")))
		if q.Get("u") != "u" || q.Get("s") == "" || q.Get("t") != hex.EncodeToString(sum[:]) {
			t.Errorf("%s: bad token authentication", tc.raw)
		}
	}
}

// The scan status says whether the server is scanning and when its last
// scan ended, to the nanosecond, as Navidrome sends it.
func TestScanStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/rest/getScanStatus" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"subsonic-response":{"status":"ok","version":"1.16.1","type":"navidrome",` +
			`"scanStatus":{"scanning":true,"count":1234,"folderCount":56,"lastScan":"2026-11-19T21:04:05.123456789+01:00"}}}`))
	}))
	t.Cleanup(srv.Close)
	c, err := New(srv.URL, "u", "p")
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.ScanStatus(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, 11, 19, 20, 4, 5, 123456789, time.UTC)
	if !got.Scanning || !got.LastScan.Equal(want) {
		t.Errorf("got %+v, want scanning since a last scan at %v", got, want)
	}
}

func TestSubsonicAPIKeyQuerySigning(t *testing.T) {
	c, err := NewWithAPIKey("http://music.local:4533/", "nd-secret-api-key")
	if err != nil {
		t.Fatal(err)
	}
	if !c.APIKeyOnly() {
		t.Fatal("expected APIKeyOnly() to be true")
	}
	for _, raw := range []string{
		c.StreamURL("s1"),
		c.CoverArtURL("al-a1", 600),
	} {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		q := u.Query()
		if q.Get("apiKey") != "nd-secret-api-key" {
			t.Errorf("%s: apiKey = %q, want nd-secret-api-key", raw, q.Get("apiKey"))
		}
		for _, legacy := range []string{"u", "t", "s", "p"} {
			if q.Has(legacy) {
				t.Errorf("%s: unexpected legacy auth param %q", raw, legacy)
			}
		}
	}

	// Password client with optional API key uses apiKey for /rest/* while keeping password mode.
	pw, err := New("http://music.local:4533/", "anna", "pw")
	if err != nil {
		t.Fatal(err)
	}
	hybrid := pw.WithAPIKey("nd-hybrid-key")
	if hybrid.APIKeyOnly() {
		t.Fatal("expected hybrid client APIKeyOnly() to be false")
	}
	u, err := url.Parse(hybrid.StreamURL("s1"))
	if err != nil {
		t.Fatal(err)
	}
	if u.Query().Get("apiKey") != "nd-hybrid-key" || u.Query().Has("t") {
		t.Errorf("hybrid StreamURL query = %v", u.Query())
	}
}

func TestPingAndAuthErrors(t *testing.T) {
	var mode string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/rest/ping" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("apiKey") != "good-key" {
			switch mode {
			case "http401":
				w.WriteHeader(http.StatusUnauthorized)
			default:
				_, _ = w.Write([]byte(`{"subsonic-response":{"status":"failed","error":{"code":44,"message":"Invalid API key"}}}`))
			}
			return
		}
		_, _ = w.Write([]byte(`{"subsonic-response":{"status":"ok","version":"1.16.1","openSubsonic":true}}`))
	}))
	t.Cleanup(srv.Close)

	okClient, err := NewWithAPIKey(srv.URL, "good-key")
	if err != nil {
		t.Fatal(err)
	}
	if err := okClient.Ping(context.Background()); err != nil {
		t.Fatalf("Ping with valid key failed: %v", err)
	}

	badClient, err := NewWithAPIKey(srv.URL, "bad-key")
	if err != nil {
		t.Fatal(err)
	}
	if err := badClient.Ping(context.Background()); !errors.Is(err, ErrInvalidAPIKey) {
		t.Fatalf("Ping with subsonic code 44: got %v, want ErrInvalidAPIKey", err)
	}
	mode = "http401"
	if err := badClient.Ping(context.Background()); !errors.Is(err, ErrInvalidAPIKey) {
		t.Fatalf("Ping with HTTP 401: got %v, want ErrInvalidAPIKey", err)
	}
}

func TestLoginPasswordDisabled(t *testing.T) {
	for _, code := range []int{http.StatusForbidden, http.StatusMethodNotAllowed} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "password login is disabled", code)
		}))
		t.Cleanup(srv.Close)
		c, err := New(srv.URL, "u", "p")
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Login(context.Background()); !errors.Is(err, ErrPasswordLoginDisabled) {
			t.Errorf("status %d: got %v, want ErrPasswordLoginDisabled", code, err)
		}
	}
}

func TestStarAndUnstarAlbumsQueryParams(t *testing.T) {
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Has("id") {
			t.Errorf("%s unexpectedly sent id=%v", r.URL.Path, q["id"])
		}
		seen = append(seen, r.URL.Path+"="+strings.Join(q["albumId"], ","))
		_, _ = w.Write([]byte(`{"subsonic-response":{"status":"ok"}}`))
	}))
	t.Cleanup(srv.Close)

	c, err := NewWithAPIKey(srv.URL, "k")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.StarAlbums(context.Background(), "al1", "al2"); err != nil {
		t.Fatal(err)
	}
	if err := c.UnstarAlbums(context.Background(), "al1"); err != nil {
		t.Fatal(err)
	}
	want := []string{"/rest/star=al1,al2", "/rest/unstar=al1"}
	if len(seen) != len(want) || seen[0] != want[0] || seen[1] != want[1] {
		t.Errorf("got %v, want %v", seen, want)
	}
}

func TestSubsonicErrorsRedactCredentials(t *testing.T) {
	// Point at a closed local listener so http.Client.Do returns a *url.Error.
	srv := httptest.NewServer(http.NewServeMux())
	closedURL := srv.URL
	srv.Close()

	const secretKey = "super-secret-api-key-12345"
	c, err := NewWithAPIKey(closedURL, secretKey)
	if err != nil {
		t.Fatal(err)
	}
	err = c.Ping(context.Background())
	if err == nil {
		t.Fatal("expected network error")
	}
	if strings.Contains(err.Error(), secretKey) || strings.Contains(err.Error(), "apiKey=") {
		t.Errorf("error leaked API key: %v", err)
	}
	if !errors.As(err, new(*url.Error)) {
		t.Errorf("error lost *url.Error classification: %T (%v)", err, err)
	}

	pwClient, err := New(closedURL, "anna", "super-secret-pw")
	if err != nil {
		t.Fatal(err)
	}
	err = pwClient.Ping(context.Background())
	if err == nil {
		t.Fatal("expected network error")
	}
	if strings.Contains(err.Error(), "t=") || strings.Contains(err.Error(), "s=") || strings.Contains(err.Error(), "super-secret-pw") {
		t.Errorf("error leaked Subsonic token params: %v", err)
	}
}

func TestSubsonicLibraryFallbackSync(t *testing.T) {
	const totalAlbums = 20
	var (
		inFlight    atomic.Int32
		maxInFlight atomic.Int32
		listCalls   atomic.Int32
	)
	mux := http.NewServeMux()
	mux.HandleFunc("/auth/login", func(w http.ResponseWriter, r *http.Request) {
		t.Error("API-key-only client must not call /auth/login")
		http.Error(w, "forbidden", http.StatusForbidden)
	})
	mux.HandleFunc("/rest/getAlbumList2", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("apiKey") != "sync-key" {
			http.Error(w, "bad key", http.StatusUnauthorized)
			return
		}
		listCalls.Add(1)
		offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
		size, _ := strconv.Atoi(r.URL.Query().Get("size"))
		var page []map[string]any
		for i := offset; i < min(offset+size, totalAlbums); i++ {
			page = append(page, map[string]any{
				"id":     fmt.Sprintf("al-%02d", i),
				"name":   fmt.Sprintf("Album %02d", i),
				"artist": "Wiener Philharmoniker",
			})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subsonic-response": map[string]any{
				"status":     "ok",
				"albumList2": map[string]any{"album": page},
			},
		})
	})
	mux.HandleFunc("/rest/getAlbum", func(w http.ResponseWriter, r *http.Request) {
		cur := inFlight.Add(1)
		for {
			prev := maxInFlight.Load()
			if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
				break
			}
		}
		time.Sleep(5 * time.Millisecond)
		inFlight.Add(-1)

		id := r.URL.Query().Get("id")
		album := map[string]any{
			"id":                  id,
			"name":                "Symphonies " + id,
			"sortName":            "symphonies " + id,
			"artists":             []map[string]any{{"id": "ar-vpo", "name": "Wiener Philharmoniker"}},
			"year":                1977,
			"genres":              []map[string]any{{"name": "Classical"}},
			"releaseDate":         map[string]any{"year": 1978, "month": 3, "day": 15},
			"originalReleaseDate": map[string]any{"year": 1977},
			"recordLabels":        []map[string]any{{"name": "Deutsche Grammophon"}},
			"version":             "Remastered",
			"discTitles":          []map[string]any{{"disc": 1, "title": "CD 1"}},
			"playCount":           4,
			"played":              "2026-10-01T12:00:00Z",
			"starred":             "2026-09-01T08:30:00Z",
			"created":             "2025-01-02T00:00:00Z",
			"song": []map[string]any{{
				"id":           "tr-" + id,
				"title":        "I. Allegro",
				"albumId":      id,
				"discNumber":   1,
				"track":        1,
				"duration":     420,
				"year":         1977,
				"suffix":       "flac",
				"samplingRate": 96000,
				"bitDepth":     24,
				"bitRate":      2800,
				"channelCount": 2,
				"size":         50000000,
				"path":         "beethoven/" + id + "/01.flac",
				"contributors": []map[string]any{
					{"role": "composer", "artist": map[string]any{"id": "ar-lvB", "name": "Ludwig van Beethoven"}},
					{"role": "conductor", "artist": map[string]any{"id": "ar-bohm", "name": "Karl Böhm"}},
					{"role": "performer", "subRole": "Orchestra", "artist": map[string]any{"id": "ar-vpo", "name": "Wiener Philharmoniker"}},
				},
			}},
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subsonic-response": map[string]any{
				"status": "ok",
				"album":  album,
			},
		})
	})
	mux.HandleFunc("/rest/getArtists", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subsonic-response": map[string]any{
				"status": "ok",
				"artists": map[string]any{
					"index": []map[string]any{{
						"name": "B",
						"artist": []map[string]any{
							{"id": "ar-lvB", "name": "Ludwig van Beethoven", "sortName": "Beethoven, Ludwig van"},
							{"id": "ar-bohm", "name": "Karl Böhm", "sortName": "Böhm, Karl"},
						},
					}},
				},
			},
		})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	c, err := NewWithAPIKey(srv.URL, "sync-key")
	if err != nil {
		t.Fatal(err)
	}
	albums, songs, artists, err := c.SubsonicLibrary(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(albums) != totalAlbums || len(songs) != totalAlbums || len(artists) != 2 {
		t.Fatalf("got %d albums, %d songs, %d artists", len(albums), len(songs), len(artists))
	}
	if got := maxInFlight.Load(); got > subsonicAlbumWorkers {
		t.Errorf("max concurrent getAlbum = %d, want <= %d", got, subsonicAlbumWorkers)
	}
	if listCalls.Load() != 1 {
		t.Errorf("getAlbumList2 called %d times, want 1", listCalls.Load())
	}

	al := albums[0]
	if al.ReleaseDate != "1978-03-15" || al.OriginalDate != "1977" || al.MinYear != 1977 {
		t.Errorf("dates = (%q, %q, %d)", al.ReleaseDate, al.OriginalDate, al.MinYear)
	}
	if !al.Starred || al.StarredAt.IsZero() || al.PlayCount != 4 || al.Tags.First("recordlabel") != "Deutsche Grammophon" || al.Tags.First("albumversion") != "Remastered" {
		t.Errorf("album metadata mismatch: %+v", al)
	}
	if len(al.Participants["composer"]) != 1 || al.Participants["composer"][0].ID != "ar-lvB" {
		t.Errorf("album composers = %+v", al.Participants["composer"])
	}
	tr := songs[0]
	if tr.DiscSubtitle != "CD 1" || tr.SampleRate != 96000 || tr.BitDepth != 24 || tr.Channels != 2 {
		t.Errorf("song metadata mismatch: %+v", tr)
	}
	if artists[0].SortArtistName != "Beethoven, Ludwig van" {
		t.Errorf("artist sort name = %q", artists[0].SortArtistName)
	}
}
