package player

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/legibet/attacca/internal/audio/output"
)

// The tests play in real time on the null output device, which plays on a
// clock and sends the sound nowhere, from short WAV files that a local
// server makes.
//
// Track IDs have the form "<mode>/<seconds>s-<name>", such as "ok/0.5s-a".
// The mode says how the test server serves the file:
//
//	ok     the whole file, with range requests
//	404    not found
//	stall  the header and the first 1.2 s of audio, then nothing
//	hang   nothing, not even the headers

// rate is the test files' sample rate.
const rate = 8000

func trackDuration(trackID string) time.Duration {
	_, file, _ := strings.Cut(trackID, "/")
	secs, _, _ := strings.Cut(file, "s-")
	f, _ := strconv.ParseFloat(secs, 64)
	return time.Duration(f * float64(time.Second))
}

// wav returns a 16-bit stereo WAV file of a tone lasting d.
func wav(d time.Duration) []byte {
	frames := int(d.Seconds() * rate)
	le := binary.LittleEndian
	b := []byte("RIFF")
	b = le.AppendUint32(b, uint32(36+frames*4))
	b = append(b, "WAVEfmt "...)
	b = le.AppendUint32(b, 16)
	b = le.AppendUint16(b, 1) // PCM
	b = le.AppendUint16(b, 2)
	b = le.AppendUint32(b, rate)
	b = le.AppendUint32(b, rate*4)
	b = le.AppendUint16(b, 4)
	b = le.AppendUint16(b, 16)
	b = append(b, "data"...)
	b = le.AppendUint32(b, uint32(frames*4))
	for i := range frames {
		s := uint16(int16(6000 * math.Sin(2*math.Pi*440*float64(i)/rate)))
		b = le.AppendUint16(le.AppendUint16(b, s), s)
	}
	return b
}

type audioServer struct {
	*httptest.Server
	mu       sync.Mutex
	files    map[string][]byte
	requests map[string]int // by track ID
	quit     chan struct{}  // releases held responses
}

func newAudioServer(t *testing.T) *audioServer {
	s := &audioServer{files: map[string][]byte{}, requests: map[string]int{}, quit: make(chan struct{})}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(func() {
		close(s.quit)
		s.Close()
	})
	return s
}

func (s *audioServer) count(trackID string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requests[trackID]
}

func (s *audioServer) serve(w http.ResponseWriter, r *http.Request) {
	trackID := strings.TrimPrefix(r.URL.Path, "/")
	mode, file, _ := strings.Cut(trackID, "/")
	s.mu.Lock()
	s.requests[trackID]++
	data, ok := s.files[file]
	if !ok {
		data = wav(trackDuration(trackID))
		s.files[file] = data
	}
	s.mu.Unlock()

	hold := func() {
		select {
		case <-r.Context().Done():
		case <-s.quit:
		}
	}
	switch mode {
	case "404":
		http.NotFound(w, r)
	case "hang":
		hold()
	case "stall":
		w.Header().Set("Content-Type", "audio/wav")
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		_, _ = w.Write(data[:44+rate*4*12/10])
		w.(http.Flusher).Flush()
		hold()
	default:
		http.ServeContent(w, r, file+".wav", time.Time{}, strings.NewReader(string(data)))
	}
}

type reporter struct {
	mu         sync.Mutex
	nowPlaying []report
	submits    []report
}

type report struct {
	trackID     string
	at          time.Time
	listenStart time.Time
}

func (r *reporter) NowPlaying(trackID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.nowPlaying = append(r.nowPlaying, report{trackID: trackID, at: time.Now()})
}

func (r *reporter) Submit(trackID string, listenStart time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.submits = append(r.submits, report{trackID: trackID, at: time.Now(), listenStart: listenStart})
}

type harness struct {
	t   *testing.T
	c   *Controller
	srv *audioServer
	rep *reporter

	mu      sync.Mutex
	loads   []string             // the tracks given to the engine, in order
	devices []*output.NullDevice // the devices opened, in order
}

// newHarness starts a controller on a fresh audio server. edit may change the
// configuration before the controller is created.
func newHarness(t *testing.T, edit func(*Config)) *harness {
	t.Parallel()
	h := &harness{t: t, srv: newAudioServer(t), rep: &reporter{}}
	cfg := h.config()
	cfg.Reporter = h.rep
	cfg.Rand = rand.New(rand.NewPCG(1, 2))
	if edit != nil {
		edit(&cfg)
	}
	h.c = NewController(cfg)
	t.Cleanup(h.c.Close)
	return h
}

// config is the harness's configuration: its server's streams, played on
// null devices it keeps.
func (h *harness) config() Config {
	return Config{
		Output: output.Options{Device: output.Null},
		StreamURL: func(id string) string {
			h.mu.Lock()
			h.loads = append(h.loads, id)
			h.mu.Unlock()
			return h.srv.URL + "/" + id
		},
		Duration: trackDuration,
		OpenDevice: func(opts output.Options, rate int) (output.Device, error) {
			d, err := output.Open(opts, rate)
			if err == nil {
				h.mu.Lock()
				h.devices = append(h.devices, d.(*output.NullDevice))
				h.mu.Unlock()
			}
			return d, err
		},
		TickInterval: 100 * time.Millisecond,
	}
}

// loaded returns the tracks given to the engine so far, in order.
func (h *harness) loaded() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.loads)
}

// device returns the device opened last.
func (h *harness) device() *output.NullDevice {
	h.t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.devices) == 0 {
		h.t.Fatal("no device was opened")
	}
	return h.devices[len(h.devices)-1]
}

// call runs f on the controller goroutine and waits for it.
func (h *harness) call(f func()) {
	done := make(chan struct{})
	h.c.post(func() {
		f()
		close(done)
	})
	select {
	case <-done:
	case <-time.After(waitLimit):
		h.t.Fatal("controller goroutine did not respond")
	}
}

// hold blocks the controller goroutine until release is called, so that the
// commands posted meanwhile run back to back, with no engine event between
// them.
func (h *harness) hold() (release func()) {
	held, done := make(chan struct{}), make(chan struct{})
	h.c.post(func() {
		close(held)
		<-done
	})
	<-held
	return func() { close(done) }
}

// posted returns how many functions are queued for the controller goroutine,
// which hold keeps from running them: the commands posted since, and the
// engine's events, and the ticks unless the test has none.
func (h *harness) posted() int {
	h.c.mu.Lock()
	defer h.c.mu.Unlock()
	return len(h.c.inbox)
}

// noTicks leaves the controller without ticks, so that only the test and the
// engine post to it.
func noTicks(cfg *Config) { cfg.TickInterval = time.Hour }

// waitLimit bounds every wait in these tests. A wait returns as soon as its
// condition holds, so the limit only decides how long a failing test waits.
const waitLimit = 30 * time.Second

// waitFor polls the state until cond holds.
func (h *harness) waitFor(what string, cond func(State) bool) State {
	h.t.Helper()
	deadline := time.Now().Add(waitLimit)
	for {
		s := h.c.State()
		if cond(s) {
			return s
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("timed out waiting for %s; state: %s", what, describe(s))
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func describe(s State) string {
	return fmt.Sprintf("%v current=%q pos=%v advancing=%v error=%q",
		s.Status, s.Current.TrackID, s.PositionAt(time.Now()).Round(time.Millisecond), s.Anchor.Advancing, s.Error)
}

func playingTrack(track string) func(State) bool {
	return func(s State) bool { return s.Status == Playing && s.Current.TrackID == track }
}

// checkPosition compares the controller's position with the engine's, held
// at zero like PositionAt.
func (h *harness) checkPosition(when string) {
	h.t.Helper()
	var engine, pos time.Duration
	h.call(func() { engine, pos = max(h.c.engine.Position(), 0), h.c.position() })
	if d := (pos - engine).Abs(); d > 100*time.Millisecond {
		h.t.Errorf("%s: position %v, the engine's %v", when, pos, engine)
	}
}

func entryOf(s State, track string) EntryID {
	for _, r := range s.Rows {
		if r.TrackID == track {
			return r.ID
		}
	}
	return 0
}

// An album plays through, each track after the first reached by the
// engine's own gapless move rather than a load of its own, and then stops at
// its first track, which Toggle plays again.
func TestPlayAlbumThrough(t *testing.T) {
	var mu sync.Mutex
	var order []string
	h := newHarness(t, func(cfg *Config) {
		cfg.OnChange = func(s State) {
			mu.Lock()
			defer mu.Unlock()
			if s.Status == Playing && (len(order) == 0 || order[len(order)-1] != s.Current.TrackID) {
				order = append(order, s.Current.TrackID)
			}
		}
	})
	album := []string{"ok/0.5s-a", "ok/0.5s-b", "ok/0.5s-c"}
	h.c.Play(album, 0)
	h.waitFor("the album to start", playingTrack(album[0]))
	h.waitFor("the album to end", func(s State) bool { return s.Status == Stopped })

	mu.Lock()
	if !slices.Equal(order, album) {
		t.Errorf("played %q, want %q", order, album)
	}
	mu.Unlock()
	if got := h.loaded(); !slices.Equal(got, album) {
		t.Errorf("gave the engine %q, want each track once", got)
	}
	s := h.c.State()
	if s.Current.TrackID != album[0] || s.PositionAt(time.Now()) != 0 || s.Output != 0 {
		t.Errorf("after the end: %s, output %d; want stopped at the first track, position 0", describe(s), s.Output)
	}

	h.c.Toggle()
	s = h.waitFor("Toggle to play the first track", playingTrack(album[0]))
	if s.Output != rate {
		t.Errorf("playing at %d Hz, want %d", s.Output, rate)
	}
}

func TestNextPreviousJump(t *testing.T) {
	h := newHarness(t, nil)
	tracks := []string{"ok/20s-a", "ok/20s-b", "ok/20s-c"}
	h.c.Play(tracks, 0)
	s := h.waitFor("a", playingTrack(tracks[0]))

	h.c.Next()
	h.waitFor("Next", playingTrack(tracks[1]))

	h.c.Previous()
	h.waitFor("Previous early in a track", playingTrack(tracks[0]))

	h.c.Jump(entryOf(s, tracks[2]))
	h.waitFor("Jump", playingTrack(tracks[2]))

	h.c.Seek(12 * time.Second)
	h.waitFor("the seek", func(s State) bool {
		return s.Anchor.Advancing && s.Anchor.Position >= 11900*time.Millisecond
	})
	h.c.Previous()
	h.waitFor("Previous after 10 seconds to restart", func(s State) bool {
		return s.Current.TrackID == tracks[2] && s.Anchor.Advancing && s.PositionAt(time.Now()) < 2*time.Second
	})
	h.c.Previous()
	h.waitFor("Previous at the start", playingTrack(tracks[1]))

	h.c.Pause()
	h.waitFor("pause", func(s State) bool { return s.Status == Paused })
	h.c.Next()
	h.waitFor("Next while paused to load paused", func(s State) bool {
		return s.Status == Paused && s.Current.TrackID == tracks[2]
	})
}

// Edits of the queue change the successor the engine goes on with, without
// disturbing the current track.
func TestQueueEditReplacesSuccessor(t *testing.T) {
	h := newHarness(t, nil)
	h.c.Play([]string{"ok/1s-a", "ok/1s-b", "ok/1s-c"}, 0)
	s := h.waitFor("a", playingTrack("ok/1s-a"))

	h.c.PlayNext([]string{"ok/1s-x"})
	h.c.Remove(entryOf(h.waitFor("x queued", func(s State) bool { return len(s.Rows) == 4 }), "ok/1s-x"))
	h.c.Move(entryOf(s, "ok/1s-c"), 1)
	h.waitFor("c, moved after a, to play next", playingTrack("ok/1s-c"))

	// Neither a nor c was loaded again: c followed a gaplessly.
	if loads := h.loaded(); count(loads, "ok/1s-a") != 1 || count(loads, "ok/1s-c") != 1 {
		t.Errorf("gave the engine %q", loads)
	}
}

// An edit that reaches the engine just after it moved on to the old
// successor stops that successor and plays the queue's.
func TestSuccessorReplacedAsEngineMovesOn(t *testing.T) {
	h := newHarness(t, noTicks)
	h.c.Play([]string{"ok/0.5s-a", "ok/3s-b", "ok/3s-c"}, 0)
	s := h.waitFor("a", playingTrack("ok/0.5s-a"))
	// The edit runs before the controller hears that the engine moved on:
	// the move is the event the engine sends next, as a ends.
	release := h.hold()
	h.c.Remove(entryOf(s, "ok/3s-b"))
	waitFor(t, func() bool { return h.posted() == 2 })
	release()
	s = h.waitFor("c", func(s State) bool { return s.Current.TrackID == "ok/3s-c" && s.Status != Loading })
	if s.Status != Playing {
		t.Errorf("after c started: %s", describe(s))
	}
	if got, want := h.loaded(), []string{"ok/0.5s-a", "ok/3s-b", "ok/3s-c", "ok/3s-c"}; !slices.Equal(got, want) {
		t.Errorf("gave the engine %q, want %q", got, want)
	}
}

// At a gapless transition the position holds at zero until the successor is
// heard, and then follows the engine without a jump.
func TestGaplessTransitionPosition(t *testing.T) {
	h := newHarness(t, nil)
	h.c.Play([]string{"ok/0.5s-a", "ok/2s-b"}, 0)
	h.waitFor("b", func(s State) bool { return s.Current.TrackID == "ok/2s-b" })
	var last time.Duration
	for range 25 {
		pos := h.c.State().PositionAt(time.Now())
		if pos < last-50*time.Millisecond {
			t.Errorf("the position went back from %v to %v", last, pos)
		}
		last = pos
		h.checkPosition(fmt.Sprintf("at %v of b", pos))
		time.Sleep(20 * time.Millisecond)
	}
}

// A track whose stream never starts loads until the stall timer stops
// playback, which Play tries again.
func TestLoadThatNeverStartsStalls(t *testing.T) {
	h := newHarness(t, func(cfg *Config) { cfg.StallTimeout = 300 * time.Millisecond })
	h.c.Play([]string{"hang/5s-a", "ok/5s-b"}, 0)
	s := h.waitFor("loading", func(s State) bool { return s.Status == Loading })
	if s.Anchor.Advancing {
		t.Errorf("loading: %s; want the position held", describe(s))
	}
	s = h.waitFor("the stall error", func(s State) bool { return s.Error != "" })
	if s.Status != Stopped || s.Current.TrackID != "hang/5s-a" || s.Error != "The server stopped sending the track." {
		t.Errorf("after the stall: %s", describe(s))
	}
	h.c.Toggle()
	h.waitFor("Play to try again", func(s State) bool { return h.srv.count("hang/5s-a") == 2 })
}

// A stream that stops sending mid-track waits for audio, the position held,
// until the stall timer stops playback there.
func TestStallStopsAtPosition(t *testing.T) {
	h := newHarness(t, func(cfg *Config) { cfg.StallTimeout = 300 * time.Millisecond })
	h.c.Play([]string{"stall/3s-a", "ok/3s-b"}, 0)
	h.waitFor("playback", playingTrack("stall/3s-a"))
	h.waitFor("the wait for audio", func(s State) bool { return s.Status == Playing && !s.Anchor.Advancing })
	s := h.waitFor("the stall error", func(s State) bool { return s.Error != "" })
	// The server sends 1.2 s of audio, and playback starts once 1 s of it is
	// decoded.
	if pos := s.PositionAt(time.Now()); s.Status != Stopped || s.Current.TrackID != "stall/3s-a" ||
		s.Error != "The server stopped sending the track." || pos < time.Second || pos > 1200*time.Millisecond {
		t.Errorf("after the stall: %s; want stopped on a between 1 and 1.2 s", describe(s))
	}
}

// Repeat one plays the track again as its own successor, gaplessly.
func TestRepeatOneLoopsGaplessly(t *testing.T) {
	h := newHarness(t, nil)
	h.c.SetRepeat(RepeatOne)
	h.c.Play([]string{"ok/0.5s-a", "ok/0.5s-b"}, 0)
	h.waitFor("a", playingTrack("ok/0.5s-a"))
	// Each loop gives the engine another load of a as the next successor.
	waitFor(t, func() bool { return len(h.loaded()) >= 3 })
	if loads := h.loaded(); count(loads, "ok/0.5s-a") != len(loads) {
		t.Errorf("gave the engine %q, want only a", loads)
	}
	if s := h.c.State(); s.Status != Playing || s.Current.TrackID != "ok/0.5s-a" {
		t.Errorf("after the loop: %s", describe(s))
	}
}

func TestShuffleAtTransition(t *testing.T) {
	h := newHarness(t, nil)
	h.c.Play([]string{"ok/0.5s-a", "ok/0.5s-b", "ok/0.5s-c", "ok/0.5s-d", "ok/0.5s-e"}, 0)
	h.c.SetShuffle(true)
	h.waitFor("a", playingTrack("ok/0.5s-a"))
	var next Entry
	h.call(func() { next, _ = h.c.queue.Peek() })
	h.waitFor("the shuffled successor", playingTrack(next.TrackID))
}

func TestSeekAndPauseMoveTheAnchor(t *testing.T) {
	h := newHarness(t, nil)
	h.c.Play([]string{"ok/20s-a"}, 0)
	h.waitFor("a", playingTrack("ok/20s-a"))

	h.c.Seek(5 * time.Second)
	h.waitFor("the seek", func(s State) bool {
		return s.Anchor.Advancing && s.Anchor.Position >= 4900*time.Millisecond
	})
	time.Sleep(500 * time.Millisecond)
	h.checkPosition("half a second after the seek")

	h.c.Pause()
	s := h.waitFor("pause", func(s State) bool { return s.Status == Paused && !s.Anchor.Advancing })
	paused := s.PositionAt(time.Now())
	time.Sleep(200 * time.Millisecond)
	if pos := h.c.State().PositionAt(time.Now()); pos != paused || pos < 5400*time.Millisecond {
		t.Errorf("paused position %v moved to %v", paused, pos)
	}
	h.checkPosition("paused")

	h.c.Seek(2 * time.Second)
	h.waitFor("a seek while paused", func(s State) bool {
		return s.Status == Paused && s.Anchor.Position == 2*time.Second
	})
	h.c.Resume()
	s = h.waitFor("resume", func(s State) bool { return s.Status == Playing && s.Anchor.Advancing })
	if pos := s.Anchor.Position; pos < 1900*time.Millisecond || pos > 2100*time.Millisecond {
		t.Errorf("resumed at %v, want 2s", pos)
	}
}

// Pause requests act at once: two quick toggles cancel out, and Next right
// after Pause loads the next track paused.
func TestPauseRequestsActAtOnce(t *testing.T) {
	h := newHarness(t, nil)
	h.c.Play([]string{"ok/20s-a", "ok/20s-b"}, 0)
	h.waitFor("a", playingTrack("ok/20s-a"))

	release := h.hold()
	h.c.Toggle()
	h.c.Toggle()
	release()
	time.Sleep(100 * time.Millisecond)
	if s := h.c.State(); s.Status != Playing || !s.Anchor.Advancing || h.device().Paused() {
		t.Errorf("after two toggles: %s, device paused %v; want playing", describe(s), h.device().Paused())
	}

	release = h.hold()
	h.c.Pause()
	h.c.Next()
	release()
	s := h.waitFor("b", func(s State) bool { return s.Current.TrackID == "ok/20s-b" && s.Status != Loading })
	if s.Status != Paused || !h.device().Paused() {
		t.Errorf("after Pause and Next: %s, device paused %v; want paused", describe(s), h.device().Paused())
	}
}

// A track the server refuses stops playback on it with the reason, at once
// and without a second request; Play asks again.
func TestRefusedTrackStops(t *testing.T) {
	h := newHarness(t, nil)
	h.c.Play([]string{"404/1s-a", "ok/1s-b"}, 0)
	s := h.waitFor("the error", func(s State) bool { return s.Error != "" })
	if s.Status != Stopped || s.Current.TrackID != "404/1s-a" || s.Error != "Couldn’t play the track: the server answered 404 Not Found." {
		t.Errorf("after the failure: %s; want stopped on the failed track", describe(s))
	}
	if n := h.srv.count("404/1s-a"); n != 1 {
		t.Errorf("the failed track was requested %d times, want 1", n)
	}
	h.c.Toggle()
	h.waitFor("Play to try again", func(s State) bool { return h.srv.count("404/1s-a") == 2 })
}

// A successor that fails when its turn comes stops playback on it, at its
// start, after the track before it has played out.
func TestRefusedSuccessorStops(t *testing.T) {
	h := newHarness(t, nil)
	h.c.Play([]string{"ok/0.5s-a", "404/1s-b", "ok/1s-c"}, 0)
	h.waitFor("a", playingTrack("ok/0.5s-a"))
	s := h.waitFor("the error", func(s State) bool { return s.Error != "" })
	if s.Status != Stopped || s.Current.TrackID != "404/1s-b" || s.PositionAt(time.Now()) != 0 ||
		s.Error != "Couldn’t play the track: the server answered 404 Not Found." {
		t.Errorf("after the failure: %s; want stopped at the start of b", describe(s))
	}
}

// Losing the device pauses playback where it was, with no error, and Play
// goes on from there on a device opened again.
func TestDeviceLostPauses(t *testing.T) {
	h := newHarness(t, nil)
	h.c.Play([]string{"ok/20s-a"}, 0)
	h.waitFor("0.5 s of a", func(s State) bool {
		return playingTrack("ok/20s-a")(s) && s.PositionAt(time.Now()) > 500*time.Millisecond
	})
	lost := h.device()
	lost.Send(output.Lost)
	// The pause is where the device was, which the controller's own
	// reckoning may have run ahead of by up to the drift it allows.
	s := h.waitFor("the pause", func(s State) bool { return s.Status == Paused })
	if pos := s.PositionAt(time.Now()); s.Error != "" || s.Anchor.Advancing || pos < 400*time.Millisecond || pos > 2*time.Second {
		t.Errorf("after the loss: %s; want paused at about 0.5 s without an error", describe(s))
	}
	h.c.Toggle()
	s = h.waitFor("playback again", playingTrack("ok/20s-a"))
	if pos := s.Anchor.Position; pos < 400*time.Millisecond || pos > 2*time.Second {
		t.Errorf("went on at %v, want where it paused", pos)
	}
	waitFor(t, func() bool { return h.device() != lost && h.device().Position() > 0 })
}

// A request to play while playing changes nothing: a wait for audio goes on,
// and the stall timer still stops it.
func TestResumeWhileWaitingKeepsTheWait(t *testing.T) {
	h := newHarness(t, func(cfg *Config) { cfg.StallTimeout = 2 * time.Second })
	h.c.Play([]string{"stall/3s-a"}, 0)
	h.waitFor("the wait for audio", func(s State) bool { return s.Status == Playing && !s.Anchor.Advancing })
	h.c.Resume()
	h.call(func() {})
	if s := h.c.State(); s.Status != Playing || s.Anchor.Advancing {
		t.Fatalf("after Resume: %s; want the wait to go on", describe(s))
	}
	h.waitFor("the stall error", func(s State) bool { return s.Error == "The server stopped sending the track." })
}

// A seek during a wait starts the wait's time again.
func TestSeekRestartsTheStallTimer(t *testing.T) {
	const timeout = time.Second
	h := newHarness(t, func(cfg *Config) { cfg.StallTimeout = timeout })
	h.c.Play([]string{"hang/5s-a"}, 0)
	h.call(func() {})
	time.Sleep(timeout / 2)
	seek := time.Now()
	h.c.Seek(2 * time.Second)
	h.waitFor("the stall error", func(s State) bool { return s.Error != "" })
	if d := time.Since(seek); d < timeout {
		t.Errorf("stopped %v after the seek, want the full %v", d, timeout)
	}
}

// A change of the output moves playback to a device opened with the new
// options, and it goes on where it was, at the rate that device plays.
func TestSetOutputMovesPlayback(t *testing.T) {
	var dac *output.NullDevice
	h := newHarness(t, func(cfg *Config) {
		open := cfg.OpenDevice
		cfg.OpenDevice = func(opts output.Options, rate int) (output.Device, error) {
			if opts.Device != "dac" {
				return open(opts, rate)
			}
			// A device that keeps its own rate, its clock run here.
			dac = output.NewNull(opts, rate, 2*rate)
			go func() {
				for !dac.Closed() {
					dac.Play(dac.Rate() / 100)
					time.Sleep(10 * time.Millisecond)
				}
			}()
			return dac, nil
		}
	})
	h.c.Play([]string{"ok/20s-a"}, 0)
	h.waitFor("0.5 s of a", func(s State) bool {
		return playingTrack("ok/20s-a")(s) && s.PositionAt(time.Now()) > 500*time.Millisecond
	})
	h.c.SetOutput(output.Options{Device: "dac"})
	h.waitFor("the new device's rate", func(s State) bool { return s.Output == 2*rate })
	time.Sleep(300 * time.Millisecond)
	if s := h.c.State(); s.Status != Playing || s.PositionAt(time.Now()) < 700*time.Millisecond {
		t.Errorf("after the change: %s; want playing on from 0.5 s", describe(s))
	}
	if dac.Position() == 0 {
		t.Error("the new device played nothing")
	}
}

func TestSessionRoundTrip(t *testing.T) {
	h := newHarness(t, nil)
	h.c.Play([]string{"ok/20s-a", "ok/20s-b"}, 1)
	h.waitFor("b", playingTrack("ok/20s-b"))
	h.c.SetVolume(40)
	h.c.Seek(4 * time.Second)
	h.c.Pause()
	h.waitFor("pause at 4s", func(s State) bool {
		return s.Status == Paused && s.Anchor.Position >= 3900*time.Millisecond
	})
	data, err := json.Marshal(h.c.Session())
	if err != nil {
		t.Fatal(err)
	}

	h2 := &harness{t: t, srv: h.srv}
	h2.c = NewController(h2.config())
	t.Cleanup(h2.c.Close)
	var restored Session
	if err := json.Unmarshal(data, &restored); err != nil {
		t.Fatal(err)
	}
	if err := h2.c.Restore(restored); err != nil {
		t.Fatal(err)
	}
	s := h2.waitFor("the restore", func(s State) bool { return s.Current.TrackID == "ok/20s-b" })
	if pos := s.PositionAt(time.Now()); s.Status != Stopped || s.Volume != 40 || pos < 3900*time.Millisecond || pos > 4500*time.Millisecond {
		t.Errorf("restored %s volume %d; want stopped at about 4s, volume 40", describe(s), s.Volume)
	}
	time.Sleep(100 * time.Millisecond)
	if loads := h2.loaded(); len(loads) > 0 {
		t.Errorf("Restore gave the engine %q", loads)
	}
	h2.c.Toggle()
	s = h2.waitFor("playback at the restored position", playingTrack("ok/20s-b"))
	if pos := s.Anchor.Position; pos < 3800*time.Millisecond || pos > 4600*time.Millisecond {
		t.Errorf("started at %v, want 4s", pos)
	}
	// Volume 40 is a gain of 0.4³.
	if g := h2.device().Gain(); math.Abs(g-0.064) > 1e-6 {
		t.Errorf("gain %v, want 0.064", g)
	}
	h2.c.SetMuted(true)
	waitFor(t, func() bool { return h2.device().Gain() == 0 })
}

func TestRestoreRejectsOtherSessionVersion(t *testing.T) {
	c := NewController(Config{StreamURL: func(string) string { return "" }})
	defer c.Close()
	if err := c.Restore(Session{Version: SessionVersion + 1}); err == nil {
		t.Error("Restore accepted a session of another version")
	}
}

// Each track of an album played through is submitted after 75% of it, from
// the time it started; a track shorter than two seconds is not reported as
// now playing.
func TestReports(t *testing.T) {
	h := newHarness(t, nil)
	started := time.Now()
	h.c.Play([]string{"ok/1.5s-a", "ok/1.5s-b"}, 0)
	h.waitFor("the end", func(s State) bool { return s.Status == Stopped && s.Anchor.Time.After(started) })
	// Reports run on goroutines of their own.
	waitFor(t, func() bool {
		h.rep.mu.Lock()
		defer h.rep.mu.Unlock()
		return len(h.rep.submits) >= 2
	})

	h.rep.mu.Lock()
	defer h.rep.mu.Unlock()
	if len(h.rep.nowPlaying) != 0 || len(h.rep.submits) != 2 {
		t.Fatalf("now playing %v, submits %v; want a submit of each track", h.rep.nowPlaying, h.rep.submits)
	}
	for i, track := range []string{"ok/1.5s-a", "ok/1.5s-b"} {
		sub := h.rep.submits[i]
		if d := sub.at.Sub(sub.listenStart); sub.trackID != track || d < 1125*time.Millisecond || d > 1500*time.Millisecond {
			t.Errorf("submit %s after %v of it", sub.trackID, d)
		}
	}
	if a, b := h.rep.submits[0].listenStart, h.rep.submits[1].listenStart; a.Before(started) || b.Sub(a) < time.Second {
		t.Errorf("listens started %v after Play and %v after the first", a.Sub(started), b.Sub(a))
	}
}

// waitFor waits until cond holds.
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

func count(s []string, v string) int {
	n := 0
	for _, e := range s {
		if e == v {
			n++
		}
	}
	return n
}

func TestControllerPublishCachesQueue(t *testing.T) {
	var changes []State
	c := NewController(Config{
		StreamURL: func(string) string { return "" },
		Rand:      rand.New(rand.NewPCG(1, 2)),
		OnChange:  func(s State) { changes = append(changes, s) },
	})
	c.Close()

	// Seed a queue and publish once.
	c.queue.Replace([]string{"a", "b", "c", "d"}, 0)
	c.queue.SetShuffle(true)
	c.publish()
	if len(changes) != 1 {
		t.Fatalf("changes = %d after initial publish, want 1", len(changes))
	}
	baseRows := changes[0].Rows
	if len(baseRows) != 4 {
		t.Fatalf("len(Rows) = %d, want 4", len(baseRows))
	}

	// Unchanged publish must not notify OnChange and must allocate 0 bytes.
	changes = nil
	allocs := testing.AllocsPerRun(100, func() {
		c.publish()
	})
	if len(changes) != 0 {
		t.Fatalf("unchanged publish invoked OnChange %d times", len(changes))
	}
	if allocs != 0 {
		t.Errorf("unchanged publish allocs = %v, want 0", allocs)
	}

	// Changing non-queue fields must invoke OnChange and reuse the cached Rows slice.
	nonQueueUpdates := []struct {
		name  string
		apply func()
		check func(State) bool
	}{
		{"Volume", func() { c.volume = 42 }, func(s State) bool { return s.Volume == 42 }},
		{"Muted", func() { c.muted = true }, func(s State) bool { return s.Muted }},
		{"Anchor", func() { c.anchor = Anchor{Time: time.Now(), Position: 5 * time.Second, Advancing: true} }, func(s State) bool { return s.Anchor.Position == 5*time.Second }},
		{"Status", func() { c.cur = loaded{id: 1, entry: baseRows[0].Entry}; c.ready = true }, func(s State) bool { return s.Status == Playing }},
		{"Output", func() { c.output = 48000 }, func(s State) bool { return s.Output == 48000 }},
		{"Error", func() { c.errText = "network error" }, func(s State) bool { return s.Error == "network error" }},
	}
	for _, tc := range nonQueueUpdates {
		changes = nil
		tc.apply()
		c.publish()
		if len(changes) != 1 {
			t.Fatalf("%s: OnChange called %d times, want 1", tc.name, len(changes))
		}
		got := changes[0]
		if !tc.check(got) {
			t.Errorf("%s: updated field not reflected in State %+v", tc.name, got)
		}
		if len(got.Rows) != len(baseRows) || &got.Rows[0] != &baseRows[0] {
			t.Errorf("%s: Rows backing array changed on non-queue update", tc.name)
		}
	}

	// Volume change publish must not allocate queue slices.
	origOnChange := c.cfg.OnChange
	c.cfg.OnChange = func(State) {}
	vol := 50
	volAllocs := testing.AllocsPerRun(100, func() {
		vol = (vol + 1) % 100
		c.volume = vol
		c.publish()
	})
	c.cfg.OnChange = origOnChange
	if volAllocs != 0 {
		t.Errorf("volume change publish allocs = %v, want 0", volAllocs)
	}

	// Every Queue mutator must bump rev, emit fresh Rows, and update Session().Queue.
	assertMutator := func(name string, mutate func()) {
		t.Helper()
		prevRev := c.queue.rev
		prevRows := c.State().Rows
		changes = nil
		mutate()
		if c.queue.rev <= prevRev {
			t.Fatalf("%s: queue rev did not increment (%d -> %d)", name, prevRev, c.queue.rev)
		}
		c.publish()
		if len(changes) != 1 {
			t.Fatalf("%s: OnChange called %d times, want 1", name, len(changes))
		}
		gotRows := changes[0].Rows
		if len(prevRows) > 0 && len(gotRows) > 0 && &prevRows[0] == &gotRows[0] {
			t.Errorf("%s: Rows backing slice was not refreshed", name)
		}
		wantSnap, _ := json.Marshal(c.queue.Snapshot())
		gotSnap, _ := json.Marshal(c.Session().Queue)
		if string(gotSnap) != string(wantSnap) {
			t.Errorf("%s: Session().Queue = %s, want %s", name, gotSnap, wantSnap)
		}
	}

	c.queue.SetShuffle(false)
	c.publish()

	assertMutator("Replace", func() { c.queue.Replace([]string{"t1", "t2", "t3"}, 0) })
	assertMutator("PlayNext", func() { c.queue.PlayNext([]string{"n1"}) })
	assertMutator("Add", func() { c.queue.Add([]string{"t4"}) })
	assertMutator("SetShuffle", func() { c.queue.SetShuffle(true) })
	assertMutator("SetRepeat", func() { c.queue.SetRepeat(RepeatAll) })
	assertMutator("Advance", func() { c.queue.Advance(Manual) })
	assertMutator("Previous", func() { c.queue.Previous() })
	assertMutator("Jump", func() {
		rows := c.State().Rows
		for _, r := range rows {
			if !r.Current {
				c.queue.Jump(r.ID)
				return
			}
		}
	})
	assertMutator("Move", func() {
		rows := c.State().Rows
		c.queue.Move(rows[len(rows)-1].ID, 0)
	})
	assertMutator("Remove", func() {
		rows := c.State().Rows
		c.queue.Remove(rows[len(rows)-1].ID)
	})
	savedSnap := c.Session().Queue
	assertMutator("Clear", func() { c.queue.Clear() })
	assertMutator("Restore", func() {
		if err := c.queue.Restore(savedSnap); err != nil {
			t.Fatalf("Restore failed: %v", err)
		}
	})

	// Failed Restore must still advance rev monotonically.
	revBeforeErr := c.queue.rev
	if err := c.queue.Restore(Snapshot{Repeat: 99}); err == nil {
		t.Fatal("Restore accepted invalid snapshot")
	}
	if c.queue.rev <= revBeforeErr {
		t.Errorf("failed Restore did not advance rev (%d -> %d)", revBeforeErr, c.queue.rev)
	}
}

func BenchmarkControllerPublish(b *testing.B) {
	for _, n := range []int{1_000, 5_000, 10_000} {
		tracks := make([]string, n)
		for i := range n {
			tracks[i] = fmt.Sprintf("track-%d", i)
		}

		b.Run(fmt.Sprintf("unchanged/%d", n), func(b *testing.B) {
			c := NewController(Config{
				StreamURL: func(string) string { return "" },
				Rand:      rand.New(rand.NewPCG(1, 2)),
			})
			c.Close()
			c.queue.Replace(tracks, 0)
			c.queue.SetShuffle(true)
			c.publish()

			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				c.publish()
			}
		})

		b.Run(fmt.Sprintf("volume/%d", n), func(b *testing.B) {
			c := NewController(Config{
				StreamURL: func(string) string { return "" },
				Rand:      rand.New(rand.NewPCG(1, 2)),
				OnChange:  func(State) {},
			})
			c.Close()
			c.queue.Replace(tracks, 0)
			c.queue.SetShuffle(true)
			c.publish()

			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; b.Loop(); i++ {
				c.volume = i % 101
				c.publish()
			}
		})
	}
}
