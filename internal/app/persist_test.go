package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/legibet/attacca/internal/audio/output"
	"github.com/legibet/attacca/internal/library"
	"github.com/legibet/attacca/internal/player"
)

// Rapid saveSettings bursts coalesce in the background worker and write the
// exact latest settings value with tab-indented JSON formatting.
func TestSaveSettingsBurstCoalescesToLatest(t *testing.T) {
	a, _ := newSettingsTestApp(t)
	const burst = 200
	for i := 1; i <= burst; i++ {
		w := float32(200 + i)
		cover := i%2 == 0
		size := "small"
		if i == burst {
			size = "large"
		}
		a.saveSettings(func(st *settings) {
			st.SidebarWidth = w
			st.SidebarCover = cover
			st.CoverSize = size
			st.MatchRate = i == burst
		})
	}
	a.persist.flush()

	data, err := os.ReadFile(a.settings.path)
	if err != nil {
		t.Fatalf("read settings.json: %v", err)
	}
	if !strings.Contains(string(data), "\n\t\"matchRate\": true") {
		t.Errorf("settings.json is not tab-indented:\n%s", data)
	}
	var got settings
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("unmarshal settings.json: %v", err)
	}
	want := settings{
		MatchRate:    true,
		SidebarCover: true,
		CoverSize:    "large",
		SidebarWidth: 200 + burst,
	}
	if got != want {
		t.Errorf("saved %+v, want %+v", got, want)
	}
}

// leaveServer stops pending session saves and deletes session.json in order
// on the persistence worker so an earlier queued save never resurrects it.
func TestLeaveServerSupersedesQueuedSessionSave(t *testing.T) {
	t.Run("queued_write", func(t *testing.T) {
		a, _ := newSettingsTestApp(t)
		a.setLibrary(fakeLibrary(2))
		a.waitDrained(t, func() bool { return a.session == sessionLive })
		a.player.Add([]string{"soal000", "soal001"})
		a.flush(t)

		// Enqueue a session save immediately followed by leaveServer.
		a.saveSession()
		stopped := a.leaveServer()
		<-stopped
		a.persist.flush()

		if _, err := os.Stat(a.sessionPath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("session file still exists after leaveServer: err=%v", err)
		}
	})

	t.Run("posted_timer", func(t *testing.T) {
		a, _ := newSettingsTestApp(t)
		a.setLibrary(fakeLibrary(2))
		a.waitDrained(t, func() bool { return a.session == sessionLive })
		a.player.Add([]string{"soal000"})
		a.flush(t)

		// Write an existing session file, then schedule a save timer that
		// posts to the main thread before leaveServer runs.
		a.saveSession()
		a.persist.flush()

		a.saveSessionIn(0)
		waitFor(t, func() bool {
			a.mu.Lock()
			defer a.mu.Unlock()
			return len(a.posted) > 0
		})

		stopped := a.leaveServer()
		<-stopped
		a.drain()
		a.persist.flush()

		if _, err := os.Stat(a.sessionPath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("session file resurrected by posted timer after leaveServer: err=%v", err)
		}
	})
}

// restoreSession reads session.json off the main thread and ignores the
// result if leaveServer, endSession, or user playback runs before it applies.
func TestRestoreSessionIgnoredWhenSuperseded(t *testing.T) {
	writeSavedSession := func(t *testing.T, path string) {
		t.Helper()
		a := newTestApp(t)
		a.sessionPath = path
		a.setLibrary(fakeLibrary(2))
		a.waitDrained(t, func() bool { return a.session == sessionLive })
		a.player.Add([]string{"soal000"})
		a.flush(t)
		a.saveSession()
		a.persist.flush()
	}

	waitPosted := func(t *testing.T, a *testApp) {
		t.Helper()
		waitFor(t, func() bool {
			a.mu.Lock()
			defer a.mu.Unlock()
			return len(a.posted) > 0
		})
	}

	t.Run("leave_server", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "session.json")
		writeSavedSession(t, path)

		b := newTestApp(t)
		b.sessionPath = path
		b.setLibrary(fakeLibrary(2))
		if b.session != sessionReading {
			t.Fatalf("session stage = %v, want sessionReading", b.session)
		}
		waitPosted(t, b)

		stopped := b.leaveServer()
		<-stopped
		b.drain()
		b.flush(t)

		if got := b.queuedTracks(); len(got) != 0 {
			t.Errorf("restored %v after leaveServer, want empty queue", got)
		}
		if b.session != sessionLive || b.restoring != nil {
			t.Errorf("session=%v restoring=%v, want sessionLive and nil", b.session, b.restoring)
		}
	})

	t.Run("end_session", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "session.json")
		writeSavedSession(t, path)
		orig, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}

		b := newTestApp(t)
		b.sessionPath = path
		b.setLibrary(fakeLibrary(2))
		waitPosted(t, b)

		b.endSession()
		b.drain()
		b.flush(t)

		if got := b.queuedTracks(); len(got) != 0 {
			t.Errorf("restored %v after endSession, want empty queue", got)
		}
		if b.session != sessionEnded {
			t.Errorf("session stage = %v, want sessionEnded", b.session)
		}
		if data, err := os.ReadFile(path); err != nil || string(data) != string(orig) {
			t.Errorf("endSession during sessionReading altered session file: %v", err)
		}
	})

	t.Run("playback_started", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "session.json")
		writeSavedSession(t, path)

		b := newTestApp(t)
		b.sessionPath = path
		b.setLibrary(fakeLibrary(2))
		waitPosted(t, b)

		// User adds a different track before the background restore applies.
		b.addToQueue([]*library.Track{b.lib.Peek().Track("soal001")})
		b.drain()
		b.waitState(t, func(s player.State) bool { return len(s.Rows) == 1 })

		if got := b.queuedTracks(); !slices.Equal(got, []string{"soal001"}) {
			t.Errorf("queue = %v, want [soal001] (stale restore overwrote user queue)", got)
		}
		if b.session != sessionLive {
			t.Errorf("session stage = %v, want sessionLive", b.session)
		}
	})
}

// A background settings write failure during Connect is posted back to the
// main thread to update settings.failure.
func TestConnectedReportsSettingsWriteFailure(t *testing.T) {
	a, _ := newSettingsTestApp(t)
	// Place a regular file where the parent directory of settings.json would
	// be, so writeFileAtomic fails regardless of OS permissions.
	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.settings.path = filepath.Join(blocker, "settings.json")
	srv := fakeServer(t, false, "Album A")

	connectWith(t, a, srv.ServerURL(), "listener", "secret")
	a.persist.flush()
	a.waitDrained(t, func() bool { return !a.libState.Peek().syncing })

	if got := a.settings.failure.Peek(); got != "Connected, but the settings couldn’t be saved." {
		t.Errorf("settings.failure = %q, want write failure message", got)
	}
}

// endSession flushes pending settings and the final session synchronously,
// and never blocks if the worker was never started or closed repeatedly.
func TestEndSessionFlushesAndIsIdempotent(t *testing.T) {
	t.Run("never_started", func(t *testing.T) {
		a := newTestApp(t)
		a.endSession()
		a.endSession()
		if a.session != sessionEnded {
			t.Errorf("session stage = %v, want sessionEnded", a.session)
		}
	})

	t.Run("flushes_pending_writes", func(t *testing.T) {
		a, _ := newSettingsTestApp(t)
		a.setLibrary(fakeLibrary(2))
		a.waitDrained(t, func() bool { return a.session == sessionLive })
		a.player.Add([]string{"soal000", "soal001"})
		a.flush(t)

		a.saveSettings(func(st *settings) { st.CoverSize = "large" })
		a.endSession()
		a.endSession()

		// Both files must be on disk immediately after endSession returns.
		if got := savedTracks(t, a.sessionPath); !slices.Equal(got, []string{"soal000", "soal001"}) {
			t.Errorf("saved session tracks = %v, want [soal000 soal001]", got)
		}
		var st settings
		data, err := os.ReadFile(a.settings.path)
		if err != nil || json.Unmarshal(data, &st) != nil || st.CoverSize != "large" {
			t.Errorf("saved settings = %+v (%v), want CoverSize=large", st, err)
		}
	})
}

// saveSession and saveSettings return without blocking on disk I/O even with
// a large playback queue.
func TestMainThreadPersistenceNonBlocking(t *testing.T) {
	a, _ := newSettingsTestApp(t)
	a.setLibrary(fakeLibrary(1000))
	a.waitDrained(t, func() bool { return a.session == sessionLive })
	ids := make([]string, 1000)
	for i := range ids {
		ids[i] = fmt.Sprintf("soal%03d", i)
	}
	a.player.Add(ids)
	a.flush(t)

	// Warm up worker startup before measuring steady-state main-thread cost.
	a.saveSession()
	a.persist.flush()

	start := time.Now()
	a.saveSession()
	a.saveSettings(func(st *settings) { st.SidebarWidth = 240 })
	elapsed := time.Since(start)
	a.persist.flush()

	if got := savedTracks(t, a.sessionPath); len(got) != 1000 {
		t.Fatalf("saved %d tracks, want 1000", len(got))
	}
	t.Logf("main-thread saveSession (1000 tracks) + saveSettings took %v", elapsed)
}

func BenchmarkSaveSessionLargeQueue(b *testing.B) {
	a := newApp(nil, "")
	a.postFn = func(fn func()) {}
	a.startPlayer(player.Config{Output: output.Options{Device: output.Null}})
	b.Cleanup(func() {
		a.persist.close()
		a.player.Close()
	})
	a.sessionPath = filepath.Join(b.TempDir(), "session.json")
	a.session = sessionLive
	ids := make([]string, 1000)
	for i := range ids {
		ids[i] = fmt.Sprintf("soal%03d", i)
	}
	a.player.Add(ids)
	for len(a.player.State().Rows) != 1000 {
		time.Sleep(time.Millisecond)
	}
	// Warm up worker.
	a.saveSession()
	a.persist.flush()

	b.ResetTimer()
	for b.Loop() {
		a.saveSession()
	}
	b.StopTimer()
	a.persist.flush()
}

func BenchmarkSaveSettings(b *testing.B) {
	a := newApp(nil, "")
	a.postFn = func(fn func()) {}
	b.Cleanup(a.persist.close)
	a.settings.path = filepath.Join(b.TempDir(), "settings.json")
	// Warm up worker.
	a.saveSettings(func(st *settings) { st.SidebarWidth = 220 })
	a.persist.flush()

	b.ResetTimer()
	for i := 0; b.Loop(); i++ {
		w := float32(200 + i%100)
		a.saveSettings(func(st *settings) { st.SidebarWidth = w })
	}
	b.StopTimer()
	a.persist.flush()
}
