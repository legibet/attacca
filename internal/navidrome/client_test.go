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
	"sync"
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

// StartScan calls startScan, decodes scanStatus, and reports Subsonic and HTTP errors.
func TestStartScan(t *testing.T) {
	var mode string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/rest/startScan" {
			http.NotFound(w, r)
			return
		}
		switch mode {
		case "ok":
			_, _ = w.Write([]byte(`{"subsonic-response":{"status":"ok","version":"1.16.1","type":"navidrome",` +
				`"scanStatus":{"scanning":true,"count":42,"lastScan":"2026-11-19T21:04:05.123456789+01:00"}}}`))
		case "subsonic-err":
			_, _ = w.Write([]byte(`{"subsonic-response":{"status":"failed","error":{"code":50,"message":"Not authorized"}}}`))
		case "http-err":
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
		}
	}))
	t.Cleanup(srv.Close)
	c, err := New(srv.URL, "u", "p")
	if err != nil {
		t.Fatal(err)
	}

	mode = "ok"
	got, err := c.StartScan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, 11, 19, 20, 4, 5, 123456789, time.UTC)
	if !got.Scanning || !got.LastScan.Equal(want) {
		t.Errorf("got %+v, want scanning with last scan at %v", got, want)
	}

	mode = "subsonic-err"
	if _, err := c.StartScan(context.Background()); err == nil {
		t.Error("Subsonic error response succeeded")
	}

	mode = "http-err"
	if _, err := c.StartScan(context.Background()); err == nil {
		t.Error("HTTP 503 response succeeded")
	}
}
