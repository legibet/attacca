//go:build unix

package app

import (
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
)

// While the copy on disk is read, the page shows the plain canvas; the
// loading message is for a download with no copy to show.
func TestStartupWaitsQuietlyForCache(t *testing.T) {
	release := make(chan struct{})
	client := heldServer(t, release, "Fresh")
	t.Cleanup(func() { close(release) })
	data, err := os.ReadFile(saveCache(t, client, "Cached"))
	if err != nil {
		t.Fatal(err)
	}
	// A pipe holds the read open until the test writes the copy into it.
	pipe := filepath.Join(t.TempDir(), "library.cache")
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Fatal(err)
	}
	a := newTestApp(t)
	a.client.Store(client)
	a.libraryPath = pipe
	a.startLibrary()
	tt := a.window(t)
	if tt.HasText("Loading the library…") {
		t.Error("the loading message shows while the copy on disk is read")
	}
	if err := os.WriteFile(pipe, data, 0); err != nil {
		t.Fatal(err)
	}
	a.waitDrained(t, func() bool { return a.lib.Peek() != nil })
	if got := albumNames(a.lib.Peek().Albums); !slices.Equal(got, []string{"Cached"}) {
		t.Errorf("the app shows %v, want the copy on disk", got)
	}

	dir := t.TempDir()
	b := newTestApp(t)
	b.client.Store(client)
	b.libraryPath = filepath.Join(dir, "library.cache") // none
	b.startLibrary()
	b.waitDrained(t, func() bool { return !b.libState.Peek().reading })
	if !b.window(t).HasText("Loading the library…") {
		t.Error("no loading message while the library downloads with no copy on disk")
	}
}
