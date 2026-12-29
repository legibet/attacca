package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/legibet/attacca/internal/library"
	"github.com/legibet/attacca/internal/player"
)

// The session saved at quit comes back, paused, on the next launch once
// the library shows, without the tracks that have left the library.
func TestSessionRoundTripDropsMissingTracks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.json")
	albums, songs := fakeEntries("Album 0", "Album 1", "Album 2")

	a := newTestApp(t)
	a.sessionPath = path
	a.setLibrary(library.New(albums, songs, nil))
	a.player.Add([]string{"soal000", "soal001", "soal002"})
	a.player.Seek(20 * time.Second)
	a.player.SetVolume(40)
	a.waitState(t, func(s player.State) bool { return s.Volume == 40 })
	a.saveSession()

	b := newTestApp(t)
	b.sessionPath = path
	b.setLibrary(library.New(albums[1:], songs[1:], nil)) // the first album is gone
	b.waitState(t, func(s player.State) bool { return len(s.Rows) == 2 })
	s := b.play.state.Peek()
	if got := b.queuedTracks(); !slices.Equal(got, []string{"soal001", "soal002"}) {
		t.Errorf("restored %v", got)
	}
	if s.Status != player.Stopped || s.Volume != 40 {
		t.Errorf("restored %v at volume %d, want stopped at 40", s.Status, s.Volume)
	}

	// A later library without a track takes it out of the queue too.
	b.setLibrary(library.New(albums[2:], songs[2:], nil))
	b.waitState(t, func(s player.State) bool { return len(s.Rows) == 1 })
}

// A play the server took counts in the library shown, whatever the order
// the reports come back in. One counted while a refresh runs counts again
// in the copy the refresh brings, unless the server had counted it.
func TestPlaysCount(t *testing.T) {
	albums, songs := fakeEntries("Album 0")
	first := time.Date(2026, 11, 17, 20, 0, 0, 400_000_000, time.UTC)
	plays := []time.Time{first, first.Add(10 * time.Minute)}
	check := func(a *testApp, what string) {
		t.Helper()
		tr := a.lib.Peek().Track("soal000")
		for _, c := range []struct {
			count int
			last  time.Time
		}{{tr.PlayCount, tr.LastPlayed}, {tr.Album.PlayCount, tr.Album.LastPlayed}} {
			if c.count != 2 || c.last.Before(plays[1].Truncate(time.Second)) {
				t.Errorf("%s: count %d, last played %v", what, c.count, c.last)
			}
		}
	}

	a := newTestApp(t)
	a.setLibrary(library.New(albums, songs, nil))
	a.recordPlay("soal000", plays[1])
	a.recordPlay("soal000", plays[0])
	check(a, "reports out of order")

	// The track plays twice during a refresh, and the server's copy has
	// none of the plays, the first, or both.
	for has := range len(plays) + 1 {
		a := newTestApp(t)
		a.setLibrary(library.New(albums, songs, nil))
		a.libState.Set(libraryState{syncing: true})
		for _, at := range plays {
			a.recordPlay("soal000", at)
		}
		fresh, freshSongs := slices.Clone(albums), slices.Clone(songs)
		if has > 0 {
			// The server keeps the start of the latest play, to the second.
			last := plays[has-1].Truncate(time.Second)
			fresh[0].PlayCount, fresh[0].PlayDate = has, last
			freshSongs[0].PlayCount, freshSongs[0].PlayDate = has, last
		}
		a.refreshed(library.New(fresh, freshSongs, nil), time.Time{}, nil)
		check(a, fmt.Sprintf("the server has %d of the plays", has))
	}
}

// Nothing is saved between giving the player the saved session and its
// restored state coming back, which would write the empty queue over it.
func TestSessionNotSavedWhileRestoring(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.json")
	albums, songs := fakeEntries("Album 0", "Album 1")

	a := newTestApp(t)
	a.sessionPath = path
	a.setLibrary(library.New(albums, songs, nil))
	a.player.Add([]string{"soal000", "soal001"})
	a.flush(t)
	a.saveSession()
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	b := newTestApp(t)
	b.sessionPath = path
	b.setLibrary(library.New(albums[1:], songs[1:], nil))
	b.saveSession()
	if data, _ := os.ReadFile(path); string(data) != string(saved) {
		t.Fatalf("saved before the session was restored: %s", data)
	}
	b.waitState(t, func(s player.State) bool { return len(s.Rows) == 1 })
	b.saveSession()
	if got := savedTracks(t, path); !slices.Equal(got, []string{"soal001"}) {
		t.Errorf("once restored, saved %v", got)
	}
}

// The save at quit is the last: a save waiting, even one already posted to
// the main thread, does not run after it.
func TestNoSaveAfterQuit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.json")
	a := newTestApp(t)
	a.sessionPath = path
	a.setLibrary(fakeLibrary(2))
	a.player.Add([]string{"soal000"})
	a.flush(t)

	// The player is idle, so the save is the only post.
	a.saveSessionIn(0)
	waitFor(t, func() bool {
		a.mu.Lock()
		defer a.mu.Unlock()
		return len(a.posted) > 0
	})
	a.endSession()
	a.player.Add([]string{"soal001"})
	waitFor(t, func() bool { return len(a.player.State().Rows) == 2 })
	a.drain()
	if got := savedTracks(t, path); !slices.Equal(got, []string{"soal000"}) {
		t.Errorf("after quitting with %v queued, the session has %v", []string{"soal000"}, got)
	}
}

// savedTracks returns the track IDs of the queue in the session file.
func savedTracks(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var s player.Session
	if err := json.Unmarshal(data, &s); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, e := range s.Queue.Entries {
		ids = append(ids, e.TrackID)
	}
	return ids
}

// A library shown while the saved session is being restored takes the
// tracks it lacks out of the restored queue.
func TestLibraryDuringRestoreDropsMissingTracks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.json")
	albums, songs := fakeEntries("Album 0", "Album 1", "Album 2")

	a := newTestApp(t)
	a.sessionPath = path
	a.setLibrary(library.New(albums, songs, nil))
	a.player.Add([]string{"soal000", "soal001", "soal002"})
	a.flush(t)
	a.saveSession()

	b := newTestApp(t)
	b.sessionPath = path
	b.setLibrary(library.New(albums, songs, nil))
	// The refresh comes before the restored state does.
	b.setLibrary(library.New(albums[1:], songs[1:], nil))
	b.waitState(t, func(s player.State) bool { return b.session == sessionLive && len(s.Rows) == 2 })
	if got := b.queuedTracks(); !slices.Equal(got, []string{"soal001", "soal002"}) {
		t.Errorf("restored %v", got)
	}
}

func TestRowsEqual(t *testing.T) {
	r1 := []player.Row{
		{ID: 1, TrackID: "a", Current: true},
		{ID: 2, TrackID: "b"},
	}
	r1Copy := slices.Clone(r1)
	r2 := []player.Row{
		{ID: 1, TrackID: "a"},
		{ID: 2, TrackID: "b", Current: true},
	}

	tests := []struct {
		name string
		a, b []player.Row
		want bool
	}{
		{"nil and empty", nil, []player.Row{}, true},
		{"same backing slice", r1, r1, true},
		{"different backing equal content", r1, r1Copy, true},
		{"different content", r1, r2, false},
		{"different length", r1, r1[:1], false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := rowsEqual(tt.a, tt.b); got != tt.want {
				t.Errorf("rowsEqual = %v, want %v", got, tt.want)
			}
		})
	}
}
