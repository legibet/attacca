package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/legibet/attacca/internal/library"
	"github.com/legibet/attacca/internal/navidrome"
)

// fakeServer serves the albums named names through a minimal native API,
// or fails every song request when failing.
func fakeServer(t *testing.T, failing bool, names ...string) *navidrome.Client {
	t.Helper()
	albums, songs := fakeEntries(names...)
	page := func(w http.ResponseWriter, all any, n int) {
		w.Header().Set("X-Total-Count", strconv.Itoa(n))
		_ = json.NewEncoder(w).Encode(all)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /auth/login", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"token": "t"})
	})
	mux.HandleFunc("GET /api/album", func(w http.ResponseWriter, r *http.Request) { page(w, albums, len(albums)) })
	mux.HandleFunc("GET /api/song", func(w http.ResponseWriter, r *http.Request) {
		if failing {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		page(w, songs, len(songs))
	})
	mux.HandleFunc("GET /api/artist", func(w http.ResponseWriter, r *http.Request) { page(w, []navidrome.Artist{}, 0) })
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	c, err := navidrome.New(srv.URL, "listener", "secret")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// saveCache writes a library of the albums named names as client's cache.
func saveCache(t *testing.T, client *navidrome.Client, names ...string) string {
	t.Helper()
	albums, songs := fakeEntries(names...)
	lib := library.New(albums, songs, nil)
	lib.ServerURL, lib.User = client.ServerURL(), client.User()
	path := filepath.Join(t.TempDir(), "library.cache")
	if err := lib.Save(path); err != nil {
		t.Fatal(err)
	}
	return path
}

// The cached library shows first, loaded in the background so that the
// window need not wait for it, and the synced one takes its place when it
// arrives, saved for the next launch.
func TestStartupShowsCacheThenSyncedLibrary(t *testing.T) {
	release := make(chan struct{})
	client := heldServer(t, release, "Fresh A", "Fresh B")
	path := saveCache(t, client, "Cached")
	a := newTestApp(t)

	a.client.Store(client)
	a.libraryPath = path
	a.startLibrary()
	if a.lib.Peek() != nil {
		t.Fatal("the cached library loads before startLibrary returns")
	}
	a.waitDrained(t, func() bool { return a.lib.Peek() != nil })
	if got := albumNames(a.lib.Peek().Albums); !slices.Equal(got, []string{"Cached"}) || !a.libState.Peek().syncing {
		t.Fatal("the cached library does not show while the sync runs")
	}
	close(release)
	a.waitDrained(t, func() bool { return !a.libState.Peek().syncing })
	if got := albumNames(a.lib.Peek().Albums); !slices.Equal(got, []string{"Fresh A", "Fresh B"}) {
		t.Errorf("after the sync the app shows %v", got)
	}
	if a.libState.Peek().syncing || a.libState.Peek().err != nil {
		t.Errorf("state after a sync: %+v", a.libState.Peek())
	}
	a.cacheSaveWG.Wait()
	saved, err := library.Load(path, client.ServerURL(), client.User())
	if err != nil || len(saved.Albums) != 2 {
		t.Errorf("the synced library was not saved: %v", err)
	}
}

// A cover larger than the limit is an error, not its first part.
func TestFetchImageRejectsOversize(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(make([]byte, coverMaxBytes+1))
	}))
	defer srv.Close()
	if _, err := fetchImage(context.Background(), srv.URL); err == nil {
		t.Error("a cover over the limit was fetched")
	}
}

// A cover the server does not have is a permanent failure; a server error,
// a timeout and too many requests are not.
func TestFetchImageTellsPermanentFailures(t *testing.T) {
	for status, permanent := range map[int]bool{
		http.StatusNotFound:           true,
		http.StatusServiceUnavailable: false,
		http.StatusRequestTimeout:     false,
		http.StatusTooManyRequests:    false,
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "no", status)
		}))
		_, err := fetchImage(context.Background(), srv.URL)
		srv.Close()
		if err == nil || errors.Is(err, errCoverPermanent) != permanent {
			t.Errorf("HTTP %d: error %v, want permanent %v", status, err, permanent)
		}
	}
}

// A failed sync keeps the cached library and says so.
func TestFailedSyncKeepsCache(t *testing.T) {
	client := fakeServer(t, true, "Fresh")
	path := saveCache(t, client, "Cached")
	a := newTestApp(t)

	a.client.Store(client)
	a.libraryPath = path
	a.startLibrary()
	a.waitDrained(t, func() bool { return !a.libState.Peek().syncing })
	if got := albumNames(a.lib.Peek().Albums); len(got) != 1 || got[0] != "Cached" {
		t.Errorf("after a failed sync the app shows %v", got)
	}
	if a.libState.Peek().err == nil {
		t.Error("the failure is not recorded")
	}
	if kept, err := library.Load(path, client.ServerURL(), client.User()); err != nil || albumNames(kept.Albums)[0] != "Cached" {
		t.Errorf("the cache changed after a failed sync: %v", err)
	}
}

// scanServer is a server whose albums and scan status a test changes, as
// a scan on the server would. It serves its albums as fakeServer does,
// takes favorites, and counts the downloads of the library.
type scanServer struct {
	client *navidrome.Client

	mu       sync.Mutex
	names    []string
	starred  map[string]bool // by album ID
	scanning bool
	lastScan time.Time
	// statusFails makes the scan status requests fail.
	statusFails bool
	// hold, unless nil, holds each album and song list until it closes,
	// with the library as it was when the list was asked for; held counts
	// the lists it holds. starHold, unless nil, holds each star request
	// until it closes.
	hold      chan struct{}
	held      int
	starHold  chan struct{}
	downloads int
}

func newScanServer(t *testing.T, lastScan time.Time, names ...string) *scanServer {
	t.Helper()
	s := &scanServer{names: names, starred: map[string]bool{}, lastScan: lastScan}
	page := func(w http.ResponseWriter, all any, n int) {
		w.Header().Set("X-Total-Count", strconv.Itoa(n))
		_ = json.NewEncoder(w).Encode(all)
	}
	// entries returns the albums and songs served, counting a download at
	// its album list, once the hold lets the list go.
	entries := func(download bool) ([]navidrome.Album, []navidrome.Song) {
		s.mu.Lock()
		albums, songs := fakeEntries(s.names...)
		for i := range albums {
			albums[i].Starred = s.starred[albums[i].ID]
		}
		if download {
			s.downloads++
		}
		hold := s.hold
		if hold != nil {
			s.held++
		}
		s.mu.Unlock()
		if hold != nil {
			<-hold
		}
		return albums, songs
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /auth/login", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"token": "t"})
	})
	mux.HandleFunc("GET /api/album", func(w http.ResponseWriter, r *http.Request) {
		albums, _ := entries(true)
		page(w, albums, len(albums))
	})
	mux.HandleFunc("GET /api/song", func(w http.ResponseWriter, r *http.Request) {
		_, songs := entries(false)
		page(w, songs, len(songs))
	})
	mux.HandleFunc("GET /api/artist", func(w http.ResponseWriter, r *http.Request) { page(w, []navidrome.Artist{}, 0) })
	mux.HandleFunc("GET /rest/getScanStatus", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.statusFails {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"subsonic-response": map[string]any{
			"status":     "ok",
			"scanStatus": map[string]any{"scanning": s.scanning, "lastScan": s.lastScan.Format(time.RFC3339Nano)},
		}})
	})
	mux.HandleFunc("GET /rest/star", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		hold := s.starHold
		s.mu.Unlock()
		if hold != nil {
			<-hold
		}
		s.mu.Lock()
		s.starred[r.URL.Query().Get("id")] = true
		s.mu.Unlock()
		_, _ = w.Write([]byte(`{"subsonic-response":{"status":"ok"}}`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	c, err := navidrome.New(srv.URL, "listener", "secret")
	if err != nil {
		t.Fatal(err)
	}
	s.client = c
	return s
}

// scan changes the server as a scan does: it serves names, scanning or
// not, with the last scan at lastScan.
func (s *scanServer) scan(scanning bool, lastScan time.Time, names ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.scanning, s.lastScan, s.names = scanning, lastScan, names
}

// downloaded returns how many times the library has been downloaded.
func (s *scanServer) downloaded() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.downloads
}

// launch starts a test app on s's library, with no copy on disk, and
// waits for its download unless wait is false.
func (s *scanServer) launch(t *testing.T, wait bool) *testApp {
	t.Helper()
	dir := t.TempDir()
	a := newTestApp(t)
	a.client.Store(s.client)
	a.libraryPath = filepath.Join(dir, "library.cache")
	a.startLibrary()
	if wait {
		waitIdle(t, a)
	}
	return a
}

// waitIdle waits for the check and the download under way to end.
func waitIdle(t *testing.T, a *testApp) {
	t.Helper()
	a.waitDrained(t, func() bool { return !a.checking && !a.libState.Peek().syncing })
}

// check runs a check of the library, and whatever download follows it.
func check(t *testing.T, a *testApp) {
	t.Helper()
	a.checkLibrary()
	waitIdle(t, a)
}

var (
	firstScan  = time.Date(2026, 11, 1, 9, 30, 0, 123456789, time.UTC)
	secondScan = firstScan.Add(time.Hour)
)

// A check finds the server's last scan unchanged and downloads nothing.
func TestCheckWithoutScanKeepsLibrary(t *testing.T) {
	s := newScanServer(t, firstScan, "A")
	a := s.launch(t, true)
	s.scan(false, firstScan, "A", "B") // an album the server has not scanned yet

	check(t, a)
	if got := albumNames(a.lib.Peek().Albums); s.downloaded() != 1 || !slices.Equal(got, []string{"A"}) {
		t.Errorf("after %d downloads the app shows %v, want one download of A", s.downloaded(), got)
	}
}

// A check after a scan downloads the library with the album the scan
// added, once.
func TestCheckAfterScanDownloads(t *testing.T) {
	s := newScanServer(t, firstScan, "A")
	a := s.launch(t, true)
	s.scan(false, secondScan, "A", "B")

	check(t, a)
	if got := albumNames(a.lib.Peek().Albums); !slices.Equal(got, []string{"A", "B"}) {
		t.Errorf("after the scan the app shows %v", got)
	}
	check(t, a)
	if n := s.downloaded(); n != 2 {
		t.Errorf("the library downloaded %d times, want 2", n)
	}
}

// While the server scans, a check downloads nothing; a check after the
// scan does.
func TestCheckWaitsForScan(t *testing.T) {
	s := newScanServer(t, firstScan, "A")
	a := s.launch(t, true)
	s.scan(true, secondScan, "A", "B")

	check(t, a)
	if n := s.downloaded(); n != 1 {
		t.Errorf("a check during the scan downloaded: %d downloads", n)
	}
	s.scan(false, secondScan, "A", "B")
	check(t, a)
	if got := albumNames(a.lib.Peek().Albums); !slices.Equal(got, []string{"A", "B"}) {
		t.Errorf("after the scan the app shows %v", got)
	}
}

// A scan that ends while the library downloads is picked up by the next
// check: the download brought the library as it was before the scan.
func TestScanDuringDownloadIsPickedUp(t *testing.T) {
	s := newScanServer(t, firstScan, "A")
	s.hold = make(chan struct{})
	a := s.launch(t, false)
	// Both lists are asked for, after the launch read the scan status.
	waitFor(t, func() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.held == 2 })
	s.scan(false, secondScan, "A", "B")
	a.checkLibrary()
	if a.checking {
		t.Error("a check runs while the library downloads")
	}
	close(s.hold)
	waitIdle(t, a)
	if got := albumNames(a.lib.Peek().Albums); !slices.Equal(got, []string{"A"}) {
		t.Fatalf("the download held during the scan shows %v, want the library before it", got)
	}

	check(t, a)
	if got := albumNames(a.lib.Peek().Albums); !slices.Equal(got, []string{"A", "B"}) {
		t.Errorf("after the check the app shows %v", got)
	}
}

// When the scan status cannot be read at launch, the library downloads
// all the same, and the first check that reads it downloads again.
func TestFailedLaunchStatusDownloads(t *testing.T) {
	s := newScanServer(t, firstScan, "A")
	s.statusFails = true
	a := s.launch(t, true)
	if a.lib.Peek() == nil || a.libState.Peek().err != nil {
		t.Fatalf("no library after launch: %v", a.libState.Peek().err)
	}

	check(t, a) // fails too
	s.mu.Lock()
	s.statusFails = false
	s.mu.Unlock()
	s.scan(false, firstScan, "A", "B")
	check(t, a)
	if got := albumNames(a.lib.Peek().Albums); s.downloaded() != 2 || !slices.Equal(got, []string{"A", "B"}) {
		t.Errorf("after %d downloads the app shows %v", s.downloaded(), got)
	}
}

// A click on the sidebar's section shown checks the library, so that an
// album the server has scanned comes into the library shown.
func TestSidebarClickChecks(t *testing.T) {
	s := newScanServer(t, firstScan, "Old Album")
	a := s.launch(t, true)
	a.nav.Replace("/albums")
	tt := a.window(t)
	s.scan(false, secondScan, "Old Album", "New Album")

	if err := tt.Click("Albums"); err != nil {
		t.Fatal(err)
	}
	a.waitDrained(t, func() bool { return s.downloaded() == 2 && !a.libState.Peek().syncing })
	if got := albumNames(a.lib.Peek().Albums); !slices.Equal(got, []string{"New Album", "Old Album"}) {
		t.Errorf("after a click on Albums the app shows %v", got)
	}
}

// While a change to the favorites is on its way to the server, a check
// downloads nothing, as the download could undo it; the next check after
// the server has taken it downloads, and the album stays a favorite.
func TestCheckWaitsForFavorite(t *testing.T) {
	s := newScanServer(t, firstScan, "A")
	a := s.launch(t, true)
	s.starHold = make(chan struct{})
	al := a.lib.Peek().Albums[0]
	a.toggleFavorite(al)
	s.scan(false, secondScan, "A", "B")

	check(t, a)
	if n := s.downloaded(); n != 1 {
		t.Errorf("a check while the favorite was sent downloaded: %d downloads", n)
	}
	close(s.starHold)
	a.sent(t)
	check(t, a)
	if got := albumNames(a.lib.Peek().Albums); !slices.Equal(got, []string{"A", "B"}) {
		t.Errorf("after the favorite was taken the app shows %v", got)
	}
	if !a.lib.Peek().Album(al.ID).Starred {
		t.Error("the download undid the favorite")
	}
}

// Switching servers mid-sync cancels the first server's library.Sync context
// and prevents the displaced server from overwriting library.cache.
func TestSwitchServerCancelsSyncAndProtectsCache(t *testing.T) {
	started := make(chan struct{}, 1)
	cancelled := make(chan struct{}, 1)
	release := make(chan struct{})
	defer close(release)

	oldAlbums, oldSongs := fakeEntries("Old A")
	page := func(w http.ResponseWriter, all any, n int) {
		w.Header().Set("X-Total-Count", strconv.Itoa(n))
		_ = json.NewEncoder(w).Encode(all)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /auth/login", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"token": "t"})
	})
	mux.HandleFunc("GET /api/album", func(w http.ResponseWriter, r *http.Request) { page(w, oldAlbums, len(oldAlbums)) })
	mux.HandleFunc("GET /api/song", func(w http.ResponseWriter, r *http.Request) {
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-r.Context().Done():
			select {
			case cancelled <- struct{}{}:
			default:
			}
			return
		case <-release:
			page(w, oldSongs, len(oldSongs))
		}
	})
	mux.HandleFunc("GET /api/artist", func(w http.ResponseWriter, r *http.Request) { page(w, []navidrome.Artist{}, 0) })
	oldSrv := httptest.NewServer(mux)
	t.Cleanup(oldSrv.Close)
	oldClient, err := navidrome.New(oldSrv.URL, "listener", "secret")
	if err != nil {
		t.Fatal(err)
	}

	a, _ := newSettingsTestApp(t)
	a.settings.current.Set(settings{Server: oldClient.ServerURL(), User: oldClient.User()})
	a.client.Store(oldClient)
	oldGen := a.currentServerGen()
	a.startLibrary()

	select {
	case <-started:
	case <-time.After(waitLimit):
		t.Fatal("first sync did not start")
	}

	next := fakeServer(t, false, "New A", "New B")
	connectWith(t, a, next.ServerURL(), "listener", "secret")

	select {
	case <-cancelled:
	case <-time.After(waitLimit):
		t.Fatal("switching servers did not cancel the first library.Sync request")
	}

	a.waitDrained(t, func() bool { return a.lib.Peek() != nil && !a.libState.Peek().syncing })
	a.cacheSaveWG.Wait()

	// A stale save queued with the displaced generation must not overwrite library.cache.
	oldLib := library.New(oldAlbums, oldSongs, nil)
	oldLib.ServerURL, oldLib.User = oldClient.ServerURL(), oldClient.User()
	a.saveLibrary(oldLib, a.libraryPath, oldGen)
	a.cacheSaveWG.Wait()

	saved, err := library.Load(a.libraryPath, next.ServerURL(), next.User())
	if err != nil {
		t.Fatalf("library.cache was not saved for the new server: %v", err)
	}
	if got := albumNames(saved.Albums); !slices.Equal(got, []string{"New A", "New B"}) {
		t.Errorf("library.cache holds %v, want [New A New B]", got)
	}
}

// Plays and favorite toggles recorded while a sync runs are reapplied and
// persisted in library.cache.
func TestPlaysAndFavoritesDuringSyncPersistInCache(t *testing.T) {
	release := make(chan struct{})
	client := heldServer(t, release, "Album A", "Album B")
	path := saveCache(t, client, "Album A", "Album B")
	a := newTestApp(t)
	a.client.Store(client)
	a.libraryPath = path
	a.startLibrary()
	a.waitDrained(t, func() bool { return a.lib.Peek() != nil && a.libState.Peek().syncing })

	playAt := time.Date(2026, 12, 1, 18, 0, 0, 0, time.UTC)
	starAt := time.Date(2026, 12, 1, 18, 1, 0, 0, time.UTC)
	a.recordPlay("soal000", playAt)
	a.setFavorite("al001", true, starAt)

	close(release)
	a.waitDrained(t, func() bool { return !a.libState.Peek().syncing })
	a.cacheSaveWG.Wait()

	saved, err := library.Load(path, client.ServerURL(), client.User())
	if err != nil {
		t.Fatalf("reload library.cache: %v", err)
	}
	if tr := saved.Track("soal000"); tr.PlayCount != 1 || !tr.LastPlayed.Equal(playAt) {
		t.Errorf("reloaded track play = (%d, %v), want (1, %v)", tr.PlayCount, tr.LastPlayed, playAt)
	}
	if al := saved.Album("al000"); al.PlayCount != 1 || !al.LastPlayed.Equal(playAt) {
		t.Errorf("reloaded album play = (%d, %v), want (1, %v)", al.PlayCount, al.LastPlayed, playAt)
	}
	if al := saved.Album("al001"); !al.Starred || !al.StarredAt.Equal(starAt) {
		t.Errorf("reloaded favorite = (%v, %v), want (true, %v)", al.Starred, al.StarredAt, starAt)
	}
}

// Closing App cancels in-flight sync, cover, favorite, and play-report
// contexts and stops coverCache idle and retry timers.
func TestAppCloseCancelsWorkAndStopsTimers(t *testing.T) {
	syncStarted, syncCancelled := make(chan struct{}, 1), make(chan struct{}, 1)
	favStarted, favCancelled := make(chan struct{}, 1), make(chan struct{}, 1)
	scrobbleStarted, scrobbleCancelled := make(chan struct{}, 1), make(chan struct{}, 1)
	coverStarted, coverCancelled := make(chan struct{}, 1), make(chan struct{}, 1)

	albums, _ := fakeEntries("Album A")
	page := func(w http.ResponseWriter, all any, n int) {
		w.Header().Set("X-Total-Count", strconv.Itoa(n))
		_ = json.NewEncoder(w).Encode(all)
	}
	blockUntilCancelled := func(started, cancelled chan struct{}) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			select {
			case started <- struct{}{}:
			default:
			}
			<-r.Context().Done()
			select {
			case cancelled <- struct{}{}:
			default:
			}
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /auth/login", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"token": "t"})
	})
	mux.HandleFunc("GET /api/album", func(w http.ResponseWriter, r *http.Request) { page(w, albums, len(albums)) })
	mux.HandleFunc("GET /api/song", blockUntilCancelled(syncStarted, syncCancelled))
	mux.HandleFunc("GET /api/artist", func(w http.ResponseWriter, r *http.Request) { page(w, []navidrome.Artist{}, 0) })
	mux.HandleFunc("GET /rest/star", blockUntilCancelled(favStarted, favCancelled))
	mux.HandleFunc("GET /rest/scrobble", blockUntilCancelled(scrobbleStarted, scrobbleCancelled))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	client, err := navidrome.New(srv.URL, "listener", "secret")
	if err != nil {
		t.Fatal(err)
	}

	blockingCover := library.Cover{ID: "blocking-cover"}
	retryingCover := library.Cover{ID: "retrying-cover"}
	a := newCoverTestApp(t, func(ctx context.Context, cover library.Cover, size int) ([]byte, error) {
		if cover == retryingCover {
			return nil, errTransient
		}
		select {
		case coverStarted <- struct{}{}:
		default:
		}
		<-ctx.Done()
		select {
		case coverCancelled <- struct{}{}:
		default:
		}
		return nil, ctx.Err()
	})
	a.covers.quiet = time.Hour
	a.covers.retry = []time.Duration{time.Hour}
	a.client.Store(client)
	a.setLibrary(fakeLibrary(1))

	a.startLibrary()
	a.covers.request(blockingCover, 128)
	retryingEntry, _ := a.covers.request(retryingCover, 128)
	a.drain()
	a.toggleFavorite(a.lib.Peek().Albums[0])
	scrobbleDone := make(chan struct{})
	go func() {
		defer close(scrobbleDone)
		(reporter{a.App}).Submit("soal000", time.Now())
	}()

	for name, ch := range map[string]chan struct{}{
		"sync":     syncStarted,
		"cover":    coverStarted,
		"favorite": favStarted,
		"scrobble": scrobbleStarted,
	} {
		select {
		case <-ch:
		case <-time.After(waitLimit):
			t.Fatalf("%s request did not start", name)
		}
	}
	waitFor(t, func() bool {
		a.drain()
		a.covers.mu.Lock()
		defer a.covers.mu.Unlock()
		return a.covers.idle != nil && retryingEntry.retry != nil
	})

	a.close()

	for name, ch := range map[string]chan struct{}{
		"sync":     syncCancelled,
		"cover":    coverCancelled,
		"favorite": favCancelled,
		"scrobble": scrobbleCancelled,
	} {
		select {
		case <-ch:
		case <-time.After(waitLimit):
			t.Fatalf("App.close did not cancel %s request", name)
		}
	}
	<-scrobbleDone

	a.covers.mu.Lock()
	closed := a.covers.closed
	idle := a.covers.idle
	var activeRetries int
	for _, c := range a.covers.covers {
		for _, e := range c.sizes {
			if e.retry != nil {
				activeRetries++
			}
		}
	}
	a.covers.mu.Unlock()
	if !closed || idle != nil || activeRetries != 0 {
		t.Errorf("after close: closed=%v, idle=%v, activeRetries=%d", closed, idle != nil, activeRetries)
	}

	a.covers.request(library.Cover{ID: "after-close"}, 128)
	a.drain()
	a.covers.mu.Lock()
	if a.covers.idle != nil || len(a.covers.queue) != 0 {
		t.Errorf("request after close scheduled work: idle=%v, queue=%d", a.covers.idle != nil, len(a.covers.queue))
	}
	a.covers.mu.Unlock()
}
