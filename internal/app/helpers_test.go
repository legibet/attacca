package app

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/legibet/attacca/internal/audio/output"
	"github.com/legibet/attacca/internal/library"
	"github.com/legibet/attacca/internal/navidrome"
	"github.com/legibet/attacca/internal/player"
)

// testEpoch is the time every Tester's clock starts at, and the time a
// test's player states are anchored at, so that what shows time is the
// same in each run.
var testEpoch = time.Date(2026, 11, 2, 20, 0, 0, 0, time.UTC)

// testApp is an App whose posts wait in a queue until the test drains
// them, as a ui.Tester has no window to post to.
type testApp struct {
	*App
	mu     sync.Mutex
	posted []func()
	// tt is the main Tester, the first the test mounted for the app, and
	// ctx its context, which drain runs the posts in.
	tt  *ui.Tester
	ctx *ui.Context
}

// newTestApp returns a test app with no covers: each fails for good.
func newTestApp(t *testing.T) *testApp {
	t.Helper()
	ta := &testApp{}
	ta.App = newApp(func(context.Context, library.Cover, int) ([]byte, error) { return nil, errCoverPermanent }, "")
	ta.postFn = func(fn func()) {
		ta.mu.Lock()
		ta.posted = append(ta.posted, fn)
		ta.mu.Unlock()
	}
	// The player plays on the null device, and every stream is refused:
	// its states show what it was asked to do, and starting playback fails.
	ta.startPlayer(player.Config{
		Output: output.Options{Device: output.Null},
		Client: &http.Client{Transport: refuseStreams{}},
	})
	t.Cleanup(func() {
		ta.appCancel()
		ta.covers.close()
		ta.player.Close()
		ta.cacheSaveWG.Wait()
	})
	return ta
}

// refuseStreams answers every request as a server that does not have the
// file.
type refuseStreams struct{}

func (refuseStreams) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusNotFound, Status: "404 Not Found", Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
}

// newTester mounts view in a Tester w by h DIPs, its clock at testEpoch
// unless o says otherwise. As the test ends, it fails the test if the
// view read a signal outside a binding, wrote one it owns, made an effect
// that follows nothing, or wrote a store, and closes the Tester.
func newTester(t *testing.T, view func(), w, h float32, o ui.TesterOptions) *ui.Tester {
	t.Helper()
	if o.Now.IsZero() {
		o.Now = testEpoch
	}
	tt := ui.NewTesterWith(view, w, h, o)
	t.Cleanup(func() {
		for what, found := range map[string][]string{
			"untracked reads": tt.Untracked(), "owned writes": tt.OwnedWrites(),
			"static effects": tt.StaticEffects(), "store writes": tt.StoreWrites(),
			"disposed memos": tt.DisposedMemos(),
		} {
			if len(found) > 0 {
				t.Errorf("%s: %v", what, found)
			}
		}
		tt.Close()
	})
	return tt
}

// tester is newTester for a view of the app. The first becomes the main
// Tester, whose frames run what drain hands them.
func (ta *testApp) tester(t *testing.T, view func(), w, h float32, o ui.TesterOptions) *ui.Tester {
	t.Helper()
	main := ta.tt == nil
	tt := newTester(t, func() {
		if main {
			ta.ctx = ui.Current()
		}
		view()
	}, w, h, o)
	if main {
		ta.tt = tt
	}
	return tt
}

// window mounts the app's window, as large as the app opens it.
func (ta *testApp) window(t *testing.T) *ui.Tester {
	t.Helper()
	return ta.tester(t, ta.view, windowWidth, windowHeight, ui.TesterOptions{})
}

// drain runs the functions posted so far, as handlers of the main
// Tester's window in its next frame, or at once when no Tester is
// mounted.
func (ta *testApp) drain() {
	ta.mu.Lock()
	fns := ta.posted
	ta.posted = nil
	ta.mu.Unlock()
	for _, fn := range fns {
		if ta.ctx == nil {
			fn()
		} else {
			ta.ctx.Post(fn)
		}
	}
	if ta.tt != nil && len(fns) > 0 {
		ta.tt.Frame()
	}
}

// waitDrained drains until cond holds.
func (ta *testApp) waitDrained(t *testing.T, cond func() bool) {
	t.Helper()
	waitFor(t, func() bool { ta.drain(); return cond() })
}

// waitState drains until the state the app shows satisfies cond.
func (ta *testApp) waitState(t *testing.T, cond func(s player.State) bool) {
	t.Helper()
	ta.waitDrained(t, func() bool { return cond(ta.play.state.Peek()) })
}

// flush waits until the player has handled what it was asked so far, and
// the app shows its state.
func (ta *testApp) flush(t *testing.T) {
	t.Helper()
	volume := (ta.player.State().Volume + 1) % 101
	ta.player.SetVolume(volume)
	ta.waitState(t, func(s player.State) bool { return s.Volume == volume })
}

// triedToPlay waits until the player has handled what it was asked so far
// and any start of playback that asked for has failed, as every start does
// in the test app, and reports whether one failed.
func (ta *testApp) triedToPlay(t *testing.T) bool {
	t.Helper()
	ta.flush(t)
	ta.waitState(t, func(s player.State) bool { return s.Status == player.Stopped })
	return ta.play.state.Peek().Error != ""
}

// queuedTracks returns the track IDs of the queue the app shows.
func (ta *testApp) queuedTracks() []string {
	rows := ta.play.state.Peek().Rows
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.TrackID
	}
	return ids
}

// settle runs the frames tt asks for and lets its animations end.
func (ta *testApp) settle(tt *ui.Tester) {
	ta.drain()
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
}

// waitLimit bounds every wait in these tests. A wait returns as soon as its
// condition holds, so the limit only decides how long a failing test waits.
const waitLimit = 30 * time.Second

// waitFor waits for background work to make cond true.
func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(waitLimit)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(time.Millisecond)
	}
}

// fakeEntries returns native API entries of albums named names, released
// a year apart from 1950, each with one song.
func fakeEntries(names ...string) ([]navidrome.Album, []navidrome.Song) {
	var albums []navidrome.Album
	var songs []navidrome.Song
	for i, name := range names {
		id := fmt.Sprintf("al%03d", i)
		albums = append(albums, navidrome.Album{
			ID: id, Name: name,
			ReleaseDate:  fmt.Sprint(1950 + i),
			Participants: navidrome.Participants{"albumartist": {{ID: "ar1", Name: "An Artist"}}},
		})
		songs = append(songs, navidrome.Song{
			ID: "so" + id, AlbumID: id, Title: name, TrackNumber: 1, Duration: 60, Suffix: "flac",
		})
	}
	return albums, songs
}

// fakeLibrary returns a library of n albums named "Album 000" on.
func fakeLibrary(n int) *library.Library {
	names := make([]string, n)
	for i := range names {
		names[i] = fmt.Sprintf("Album %03d", i)
	}
	albums, songs := fakeEntries(names...)
	return library.New(albums, songs, nil)
}

// albumNames returns the names of albums, in order.
func albumNames(albums []*library.Album) []string {
	var names []string
	for _, al := range albums {
		names = append(names, al.Name)
	}
	return names
}
