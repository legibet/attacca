package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/legibet/attacca/internal/library"
)

// Rapid writes to the same path coalesce to the latest snapshot, writes to
// different paths complete cleanly, and a removal supersedes a pending write.
func TestFileWriterCoalescesAndRemoves(t *testing.T) {
	dir := t.TempDir()
	settingsPath := filepath.Join(dir, "settings.json")
	sessionPath := filepath.Join(dir, "session.json")

	w := newFileWriter()
	w.write(settingsPath, []byte(`{"coverSize":"small"}`), func(err error) { t.Errorf("settings write: %v", err) })
	w.write(sessionPath, []byte(`{"first":true}`), func(err error) { t.Errorf("session write: %v", err) })
	w.write(settingsPath, []byte(`{"coverSize":"large"}`), func(err error) { t.Errorf("settings write 2: %v", err) })
	w.remove(sessionPath, func(err error) {
		if !os.IsNotExist(err) {
			t.Errorf("session remove: %v", err)
		}
	})
	w.flush()

	got, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != `{"coverSize":"large"}` {
		t.Errorf("settings.json = %s, want latest snapshot", got)
	}
	if _, err := os.Stat(sessionPath); !os.IsNotExist(err) {
		t.Errorf("session.json still exists after queued removal: %v", err)
	}
}

// endSession flushes pending settings and final session writes before exit so
// recent user changes are not lost on quit.
func TestEndSessionDrainsPendingWrites(t *testing.T) {
	a, _ := newSettingsTestApp(t)
	albums, songs := fakeEntries("Album 0", "Album 1")
	a.setLibrary(library.New(albums, songs, nil))
	a.waitDrained(t, func() bool { return a.session == sessionLive })
	a.player.Add([]string{"soal000", "soal001"})
	a.flush(t)

	a.setSidebarWidth(sidebarMaxWidth)
	a.endSession()

	var saved settings
	data, err := os.ReadFile(a.settings.path)
	if err != nil || json.Unmarshal(data, &saved) != nil {
		t.Fatalf("settings.json not flushed on quit: %v", err)
	}
	if saved.SidebarWidth != sidebarMaxWidth {
		t.Errorf("settings.json sidebarWidth = %v, want %v", saved.SidebarWidth, sidebarMaxWidth)
	}
	if got := savedTracks(t, a.sessionPath); !slices.Equal(got, []string{"soal000", "soal001"}) {
		t.Errorf("session.json tracks = %v, want [soal000 soal001]", got)
	}
}

// When writing settings.json fails asynchronously after Connect, the password
// stays saved in the Keychain and the write error is posted back to s.failure.
func TestConnectPostsSettingsWriteError(t *testing.T) {
	a, secrets := newSettingsTestApp(t)
	// Point settings.path at an existing directory so os.Rename fails.
	a.settings.path = t.TempDir()
	srv := fakeServer(t, false, "Album A")

	connectWith(t, a, srv.ServerURL(), "listener", "secret")
	a.waitDrained(t, func() bool { return !a.libState.Peek().syncing })
	a.writer.flush()
	a.drain()

	if pw := string(secrets[passwordKey(srv.ServerURL(), "listener")]); pw != "secret" {
		t.Errorf("password in keychain = %q, want %q", pw, "secret")
	}
	if f := a.settings.failure.Peek(); !strings.Contains(f, "the settings couldn’t be saved") {
		t.Errorf("settings failure = %q, want settings save error", f)
	}
}

// An in-flight restoreSession read is ignored if the user switches servers
// before the read finishes posting back to the main thread.
func TestRestoreSessionIgnoredAfterLeaveServer(t *testing.T) {
	a, _ := newSettingsTestApp(t)
	albums, songs := fakeEntries("Album 0", "Album 1")

	seed := newTestApp(t)
	seed.sessionPath = a.sessionPath
	seed.setLibrary(library.New(albums, songs, nil))
	seed.waitDrained(t, func() bool { return seed.session == sessionLive })
	seed.player.Add([]string{"soal000", "soal001"})
	seed.flush(t)
	seed.endSession()

	a.setLibrary(library.New(albums, songs, nil))
	// Switch server before the background session read posts back.
	stopped := a.leaveServer()
	<-stopped
	waitFor(t, func() bool {
		a.drain()
		a.mu.Lock()
		defer a.mu.Unlock()
		return len(a.posted) == 0
	})
	a.writer.flush()
	a.flush(t)

	if got := a.queuedTracks(); len(got) != 0 {
		t.Errorf("stale session restored after leaveServer: %v", got)
	}
	if _, err := os.Stat(a.sessionPath); !os.IsNotExist(err) {
		t.Errorf("session.json still exists after leaveServer: %v", err)
	}
}

// An in-flight restoreSession read is ignored if the app quits before it
// finishes, and quitting does not overwrite the unread session file.
func TestRestoreSessionIgnoredAfterQuit(t *testing.T) {
	a, _ := newSettingsTestApp(t)
	albums, songs := fakeEntries("Album 0", "Album 1")

	seed := newTestApp(t)
	seed.sessionPath = a.sessionPath
	seed.setLibrary(library.New(albums, songs, nil))
	seed.waitDrained(t, func() bool { return seed.session == sessionLive })
	seed.player.Add([]string{"soal000", "soal001"})
	seed.flush(t)
	seed.endSession()

	a.setLibrary(library.New(albums, songs, nil))
	a.endSession()
	waitFor(t, func() bool {
		a.drain()
		a.mu.Lock()
		defer a.mu.Unlock()
		return len(a.posted) == 0
	})
	a.flush(t)

	if got := a.queuedTracks(); len(got) != 0 {
		t.Errorf("stale session restored after quit: %v", got)
	}
	if got := savedTracks(t, a.sessionPath); !slices.Equal(got, []string{"soal000", "soal001"}) {
		t.Errorf("session.json overwritten on quit during restore: %v", got)
	}
}
