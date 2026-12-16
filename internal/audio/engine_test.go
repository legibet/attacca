package audio

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/legibet/attacca/internal/audio/decode"
	"github.com/legibet/attacca/internal/audio/output"
	"github.com/legibet/attacca/internal/audio/resample"
	"github.com/legibet/attacca/internal/audio/stream"
)

// The engine's tests play on null devices whose clock the test advances,
// from files served by a local server. At 8 kHz a device holds 2000 frames
// and the engine writes 80 at a time.

const rate = 8000

// wav returns a 16-bit WAV file of n frames of noise.
func wav(rate, channels, n int, seed uint64) []byte {
	r := rand.New(rand.NewPCG(seed, seed))
	size := n * channels * 2
	b := []byte("RIFF")
	b = binary.LittleEndian.AppendUint32(b, uint32(36+size))
	b = append(b, "WAVEfmt "...)
	b = binary.LittleEndian.AppendUint32(b, 16)
	b = binary.LittleEndian.AppendUint16(b, 1) // PCM
	b = binary.LittleEndian.AppendUint16(b, uint16(channels))
	b = binary.LittleEndian.AppendUint32(b, uint32(rate))
	b = binary.LittleEndian.AppendUint32(b, uint32(rate*channels*2))
	b = binary.LittleEndian.AppendUint16(b, uint16(channels*2))
	b = binary.LittleEndian.AppendUint16(b, 16)
	b = append(b, "data"...)
	b = binary.LittleEndian.AppendUint32(b, uint32(size))
	for range n * channels {
		b = binary.LittleEndian.AppendUint16(b, uint16(r.Uint32()))
	}
	return b
}

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile("decode/testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// pcm returns the stereo frames the decoder gives for data, a mono sample
// on both channels.
func pcm(t *testing.T, data []byte) []float32 {
	t.Helper()
	d, err := decode.Open(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	ch := d.Format().Channels
	buf := make([]float32, 1024*ch)
	var out []float32
	for {
		n, err := d.Read(buf)
		for i := 0; i < n*ch; i += ch {
			out = append(out, buf[i], buf[i+ch-1])
		}
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

// fade returns p with its first n frames faded in as the engine does after
// a seek.
func fade(p []float32, n int) []float32 {
	p = slices.Clone(p)
	for i := 0; i < n && 2*i < len(p); i++ {
		g := float32(i) / float32(n)
		p[2*i] *= g
		p[2*i+1] *= g
	}
	return p
}

// resampled returns p resampled from rate from to 48 kHz in one piece.
func resampled(t *testing.T, p []float32, from int) []float32 {
	const to = 48000
	t.Helper()
	r, err := resample.New(from, to)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]float32, (len(p)/2*to/from+1)*2)
	w, _ := r.Process(out, p)
	w += r.Flush(out[w*2:])
	return out[:w*2]
}

func frames(p []float32) int { return len(p) / 2 }

func sameFrames(t *testing.T, what string, got, want []float32) {
	t.Helper()
	if slices.Equal(got, want) {
		return
	}
	for i := range min(len(got), len(want)) {
		if got[i] != want[i] {
			t.Fatalf("%s: %d frames, want %d; first difference at frame %d: %v, want %v",
				what, frames(got), frames(want), i/2, got[i], want[i])
		}
	}
	t.Fatalf("%s: %d frames, want %d", what, frames(got), frames(want))
}

// A file is what the test server serves at one path.
type file struct {
	data []byte
	typ  string
	// status, when set, is sent with data as the whole answer.
	status int
	// The first response pauses before byte stallAt until release closes.
	stallAt int
	release chan struct{}
	// The first response breaks off at byte cutAt.
	cutAt int

	requests int
}

type server struct {
	*httptest.Server
	mu    sync.Mutex
	files map[string]*file
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	f := s.files[r.URL.Path]
	if f != nil {
		f.requests++
	}
	first := f != nil && f.requests == 1
	s.mu.Unlock()
	if f == nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", f.typ)
	if f.status != 0 {
		w.WriteHeader(f.status)
		_, _ = w.Write(f.data)
		return
	}
	var off int
	_, _ = fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-", &off)
	w.Header().Set("Content-Length", strconv.Itoa(len(f.data)-off))
	w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", off, len(f.data)-1, len(f.data)))
	w.WriteHeader(http.StatusPartialContent)
	body := f.data[off:]
	switch {
	case first && f.cutAt > off:
		// Shorter than its Content-Length: the server closes the connection.
		_, _ = w.Write(f.data[off:f.cutAt])
		return
	case first && f.stallAt > off:
		_, _ = w.Write(f.data[off:f.stallAt])
		w.(http.Flusher).Flush()
		select {
		case <-f.release:
		case <-r.Context().Done():
			return
		}
		body = f.data[f.stallAt:]
	}
	_, _ = w.Write(body)
}

func (s *server) requests(name string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if f := s.files[name]; f != nil {
		return f.requests
	}
	return 0
}

// A harness runs an engine on null devices.
type harness struct {
	t      *testing.T
	e      *Engine
	srv    *server
	events chan Event
	lastID uint64

	mu sync.Mutex
	// devRate is the rate the devices opened from now on play at; 0 makes
	// them play at each rate asked.
	devRate int
	// wrap, when set, gives the engine a device around each null device.
	wrap func(*output.NullDevice) output.Device
	devs []*output.NullDevice
}

func newHarness(t *testing.T, devRate int) *harness {
	h := &harness{t: t, events: make(chan Event, 1024), devRate: devRate}
	h.srv = &server{files: map[string]*file{}}
	h.srv.Server = httptest.NewServer(h.srv)
	t.Cleanup(h.srv.Close)
	h.e = New(Config{
		Client: h.srv.Client(),
		Open:   h.open,
		Output: output.Options{Device: "test"},
		Events: func(ev Event) { h.events <- ev },
	})
	t.Cleanup(h.close)
	return h
}

func (h *harness) open(opts output.Options, asked int) (output.Device, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	r := h.devRate
	if r == 0 {
		r = asked
	}
	d := output.NewNull(opts, asked, r)
	h.devs = append(h.devs, d)
	if h.wrap != nil {
		return h.wrap(d), nil
	}
	return d, nil
}

// dev returns the device opened last, or nil.
func (h *harness) dev() *output.NullDevice {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.devs) == 0 {
		return nil
	}
	return h.devs[len(h.devs)-1]
}

func (h *harness) opened() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.devs)
}

// close closes the engine, playing the device meanwhile so that a Write
// waiting for room returns.
func (h *harness) close() {
	done := make(chan struct{})
	go func() {
		h.e.Close()
		close(done)
	}()
	for {
		select {
		case <-done:
			return
		case <-time.After(time.Millisecond):
			if d := h.dev(); d != nil {
				d.Play(chunk(d))
			}
		}
	}
}

// serve serves f at /name and returns a track for it with a new ID.
func (h *harness) serve(name string, f *file) Track {
	if f.typ == "" {
		f.typ = "audio/wav"
		if strings.HasSuffix(name, ".flac") {
			f.typ = "audio/flac"
		}
	}
	h.srv.mu.Lock()
	h.srv.files["/"+name] = f
	h.srv.mu.Unlock()
	h.lastID++
	return Track{ID: h.lastID, URL: h.srv.URL + "/" + name}
}

func chunk(d *output.NullDevice) int { return d.Rate() * chunkMillis / 1000 }
func fill(d *output.NullDevice) int  { return d.Rate() / 4 }

func heard(d *output.NullDevice) int { return frames(d.Heard()) }

// settle waits until the engine has filled d, or has stopped writing to it
// for a moment.
func settle(d *output.NullDevice) {
	last, still := -1, 0
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); {
		q := d.Queued()
		if q >= fill(d) {
			return
		}
		if q == last {
			if still++; still == 40 {
				return
			}
		} else {
			last, still = q, 0
		}
		time.Sleep(50 * time.Microsecond)
	}
}

// waitFor waits until cond holds.
func (h *harness) waitFor(what string, cond func() bool) {
	h.t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !cond(); time.Sleep(50 * time.Microsecond) {
		if time.Now().After(deadline) {
			h.t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// playUntil advances the clock of the device in use a chunk at a time,
// letting the engine refill it after each, until stop holds for an event.
// It returns the events up to that one.
func (h *harness) playUntil(stop func(Event) bool) []Event {
	h.t.Helper()
	var seen []Event
	for deadline := time.Now().Add(10 * time.Second); ; {
		select {
		case ev := <-h.events:
			seen = append(seen, ev)
			if stop(ev) {
				return seen
			}
			continue
		default:
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("timed out; events so far: %#v", seen)
		}
		if d := h.dev(); d != nil && !d.Closed() {
			d.Play(chunk(d))
			settle(d)
		} else {
			time.Sleep(50 * time.Microsecond)
		}
	}
}

// playHalfSecond plays at least half a second more of the device in use.
func (h *harness) playHalfSecond() {
	h.t.Helper()
	h.waitFor("an open device", func() bool { d := h.dev(); return d != nil && !d.Closed() })
	d := h.dev()
	deadline := time.Now().Add(10 * time.Second)
	for want := heard(d) + d.Rate()/2; heard(d) < want; {
		if time.Now().After(deadline) {
			h.t.Fatal("timed out playing")
		}
		d.Play(chunk(d))
		settle(d)
	}
}

// apply runs cmd while the engine waits to write to the full device: it
// frees one chunk, so that the engine runs cmd before it writes again, and
// waits until done holds.
func (h *harness) apply(cmd func(), done func() bool) {
	h.t.Helper()
	d := h.dev()
	h.waitFor("a full device", func() bool { return d.Queued() >= fill(d) })
	cmd()
	d.Play(chunk(d))
	h.waitFor("the command", done)
}

func ended(ev Event) bool {
	_, ok := ev.(Ended)
	return ok
}

func failed(ev Event) bool {
	_, ok := ev.(Failed)
	return ok
}

func startedID(id uint64) func(Event) bool {
	return func(ev Event) bool {
		s, ok := ev.(Started)
		return ok && s.ID == id
	}
}

// without returns evs without the Buffering events, which come after a seek
// or a new device when the audio is not ready by the time the engine looks.
func without(evs []Event) []Event {
	return slices.DeleteFunc(slices.Clone(evs), func(ev Event) bool {
		_, ok := ev.(Buffering)
		return ok
	})
}

func sameEvents(t *testing.T, got []Event, want ...Event) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("events:\n got %#v\nwant %#v", got, want)
	}
}

// goroutines counts the goroutines running fn.
func goroutines(fn string) int {
	buf := make([]byte, 1<<20)
	return strings.Count(string(buf[:runtime.Stack(buf, true)]), fn+"(")
}

func TestGaplessJoin(t *testing.T) {
	a, b := fixture(t, "stereo16.flac"), fixture(t, "stereo24.flac")
	pa, pb := pcm(t, a), pcm(t, b)
	h := newHarness(t, 0)
	ta, tb := h.serve("a.flac", &file{data: a}), h.serve("b.flac", &file{data: b})
	h.e.Play(ta, 0, false)
	h.e.SetNext(tb)
	// The successor is opened once a has started; give it a moment to be
	// decoded, so that it is ready when its turn comes.
	h.waitFor("the successor's request", func() bool { return h.srv.requests("/b.flac") == 1 })
	time.Sleep(2 * time.Millisecond)

	evs := h.playUntil(func(ev Event) bool {
		if !startedID(tb.ID)(ev) {
			return false
		}
		// The transition is made as b's first frames are queued behind a's
		// last, which still play.
		d := h.dev()
		if p, want := h.e.Position(), duration(int64(heard(d)-frames(pa)), rate); p != want || p >= 0 {
			t.Errorf("Position() = %v right after the transition, want %v", p, want)
		}
		return true
	})
	evs = append(evs, h.playUntil(func(ev Event) bool {
		if ended(ev) && heard(h.dev()) != frames(pa)+frames(pb) {
			t.Errorf("Ended after %d frames were heard, want %d", heard(h.dev()), frames(pa)+frames(pb))
		}
		return ended(ev)
	})...)

	sameEvents(t, evs,
		Started{ID: ta.ID, Format: decode.Format{Rate: rate, Channels: 2, Bits: 16}, Duration: 500 * time.Millisecond, Output: rate},
		Started{ID: tb.ID, Format: decode.Format{Rate: rate, Channels: 2, Bits: 24}, Duration: 250 * time.Millisecond, Output: rate},
		Ended{ID: tb.ID},
	)
	d := h.dev()
	sameFrames(t, "heard", d.Heard(), slices.Concat(pa, pb))
	if !d.Closed() {
		t.Error("the device is open after the end")
	}
	if h.opened() != 1 {
		t.Errorf("opened %d devices, want 1", h.opened())
	}
	if p := h.e.Position(); p != 250*time.Millisecond {
		t.Errorf("Position() = %v after the end, want 250ms", p)
	}
}

func TestGaplessJoinResampled(t *testing.T) {
	a, b := fixture(t, "stereo16.flac"), fixture(t, "stereo24.flac")
	h := newHarness(t, 48000)
	ta, tb := h.serve("a.flac", &file{data: a}), h.serve("b.flac", &file{data: b})
	h.e.Play(ta, 0, false)
	h.e.SetNext(tb)
	evs := h.playUntil(ended)

	// One resampler runs across the join, so the two tracks are resampled
	// as one stream.
	sameFrames(t, "heard", h.dev().Heard(), resampled(t, slices.Concat(pcm(t, a), pcm(t, b)), rate))
	if s := evs[0].(Started); s.Output != 48000 || s.Format.Rate != rate {
		t.Errorf("Started %+v, want a format at %d Hz played at 48000 Hz", s, rate)
	}
}

func TestMonoPlaysOnBothChannels(t *testing.T) {
	a, b := fixture(t, "stereo16.flac"), fixture(t, "variable.flac")
	h := newHarness(t, 0)
	ta, tb := h.serve("a.flac", &file{data: a}), h.serve("b.flac", &file{data: b})
	h.e.Play(ta, 0, false)
	h.e.SetNext(tb)
	h.playUntil(ended)
	// pcm gives a mono sample on both channels.
	sameFrames(t, "heard", h.dev().Heard(), slices.Concat(pcm(t, a), pcm(t, b)))
}

// playing returns a harness playing a 3-second file that has been heard
// for half a second, and the file's frames.
func playing(t *testing.T) (*harness, []float32) {
	data := wav(rate, 2, 3*rate, 1)
	h := newHarness(t, 0)
	h.e.Play(h.serve("a.wav", &file{data: data}), 0, false)
	h.playHalfSecond()
	return h, pcm(t, data)
}

func TestSeek(t *testing.T) {
	const target = 10000
	at := duration(target, rate)
	fadeFrames := rate * fadeMillis / 1000

	t.Run("lands on the frame", func(t *testing.T) {
		h, p := playing(t)
		h.apply(func() { h.e.Seek(at) }, func() bool { return h.e.Position() == at })
		before := heard(h.dev())
		h.playUntil(ended)
		sameFrames(t, "heard after the seek", h.dev().Heard()[2*before:], fade(p[2*target:], fadeFrames))
		sameFrames(t, "heard before the seek", h.dev().Heard()[:2*before], p[:2*before])
	})

	t.Run("to the start without a fade", func(t *testing.T) {
		h, p := playing(t)
		h.apply(func() { h.e.Seek(0) }, func() bool { return h.e.Position() == 0 })
		before := heard(h.dev())
		h.playUntil(ended)
		sameFrames(t, "heard after the seek", h.dev().Heard()[2*before:], p)
	})

	t.Run("while paused", func(t *testing.T) {
		h, p := playing(t)
		d := h.dev()
		h.apply(h.e.Pause, d.Paused)
		before := heard(d)
		h.e.Seek(at)
		h.waitFor("the seek", func() bool { return h.e.Position() == at })
		d.Play(10 * chunk(d))
		if heard(d) != before || !d.Paused() || h.e.Position() != at {
			t.Fatalf("after a seek while paused: heard %d frames more, paused %v, Position %v; want 0, true, %v",
				heard(d)-before, d.Paused(), h.e.Position(), at)
		}
		h.e.Resume()
		h.playUntil(ended)
		sameFrames(t, "heard after the seek", d.Heard()[2*before:], fade(p[2*target:], fadeFrames))
	})

	t.Run("past the end", func(t *testing.T) {
		h, p := playing(t)
		h.apply(func() { h.e.Seek(time.Hour) }, func() bool { return h.dev().Queued() == 0 })
		before := heard(h.dev())
		h.playUntil(ended)
		if n := heard(h.dev()); n != before {
			t.Errorf("heard %d frames after a seek past the end", n-before)
		}
		if pos := h.e.Position(); pos != duration(int64(frames(p)), rate) {
			t.Errorf("Position() = %v after a seek past the end, want the duration", pos)
		}
	})
}

func TestUnderrun(t *testing.T) {
	data := wav(rate, 2, 5*rate, 2)
	f := &file{data: data, stallAt: len(data) - 2*rate*4 + 1, release: make(chan struct{})}
	h := newHarness(t, 0)
	tr := h.serve("a.wav", f)
	h.e.Play(tr, 0, false)
	evs := h.playUntil(func(ev Event) bool { return ev == Buffering{ID: tr.ID, On: true} })

	// The device plays out what it holds, then the position stands.
	d := h.dev()
	for d.Queued() > 0 {
		d.Play(chunk(d))
	}
	pos := h.e.Position()
	if want := duration(int64(heard(d)), rate); pos != want {
		t.Errorf("Position() = %v once the device ran dry, want %v", pos, want)
	}
	d.Play(10 * chunk(d))
	if p := h.e.Position(); p != pos {
		t.Errorf("Position() moved from %v to %v while buffering", pos, p)
	}

	close(f.release)
	evs = append(evs, h.playUntil(ended)...)
	sameEvents(t, evs, evs[0], Buffering{ID: tr.ID, On: true}, Buffering{ID: tr.ID, On: false}, Ended{ID: tr.ID})
	sameFrames(t, "heard", d.Heard(), pcm(t, data))
}

func TestBrokenConnectionIsNotHeard(t *testing.T) {
	data := wav(rate, 2, 3*rate, 3)
	h := newHarness(t, 0)
	tr := h.serve("a.wav", &file{data: data, cutAt: len(data)/2 + 1})
	h.e.Play(tr, 0, false)
	// The stream reconnects after half a second; the ring lasts longer.
	h.waitFor("the second request", func() bool { return h.srv.requests("/a.wav") == 2 })
	evs := h.playUntil(ended)
	sameEvents(t, evs, evs[0], Ended{ID: tr.ID})
	sameFrames(t, "heard", h.dev().Heard(), pcm(t, data))
}

func TestSetNextReplacesTheSuccessor(t *testing.T) {
	a, b, c := wav(rate, 2, rate, 4), wav(rate, 2, rate, 5), wav(rate, 2, rate, 6)
	h := newHarness(t, 0)
	ta, tb, tc := h.serve("a.wav", &file{data: a}), h.serve("b.wav", &file{data: b}), h.serve("c.wav", &file{data: c})
	h.e.Play(ta, 0, false)
	h.e.SetNext(tb)
	h.waitFor("the successor's request", func() bool { return h.srv.requests("/b.wav") == 1 })
	h.e.SetNext(tc)
	evs := h.playUntil(ended)
	sameEvents(t, without(evs), evs[0], Started{ID: tc.ID, Format: decode.Format{Rate: rate, Channels: 2, Bits: 16}, Duration: time.Second, Output: rate}, Ended{ID: tc.ID})
	sameFrames(t, "heard", h.dev().Heard(), slices.Concat(pcm(t, a), pcm(t, c)))
}

func TestSetNextAfterTheTransition(t *testing.T) {
	a, b, c := wav(rate, 2, rate, 4), wav(rate, 2, rate, 5), wav(rate, 2, rate, 6)
	h := newHarness(t, 0)
	ta, tb, tc := h.serve("a.wav", &file{data: a}), h.serve("b.wav", &file{data: b}), h.serve("c.wav", &file{data: c})
	h.e.Play(ta, 0, false)
	h.e.SetNext(tb)
	evs := h.playUntil(startedID(tb.ID))
	// b is the current track now: c follows it.
	h.e.SetNext(tc)
	evs = append(evs, h.playUntil(ended)...)
	var started []uint64
	for _, ev := range evs {
		if s, ok := ev.(Started); ok {
			started = append(started, s.ID)
		}
	}
	if !slices.Equal(started, []uint64{ta.ID, tb.ID, tc.ID}) {
		t.Errorf("started %v, want %v", started, []uint64{ta.ID, tb.ID, tc.ID})
	}
	sameFrames(t, "heard", h.dev().Heard(), slices.Concat(pcm(t, a), pcm(t, b), pcm(t, c)))
}

func TestRateChange(t *testing.T) {
	a, b := wav(rate, 2, rate/2, 7), wav(2*rate, 2, rate, 8)
	pa, pb := pcm(t, a), pcm(t, b)

	t.Run("matched", func(t *testing.T) {
		h := newHarness(t, 0)
		ta, tb := h.serve("a.wav", &file{data: a}), h.serve("b.wav", &file{data: b})
		h.e.Play(ta, 0, false)
		h.e.SetNext(tb)
		evs := h.playUntil(ended)
		d := h.dev()
		// The device is reopened at b's rate once a has been heard to its
		// last frame.
		if h.opened() != 1 || d.Asked() != 2*rate {
			t.Fatalf("opened %d devices, the last for %d Hz; want 1, reopened for %d Hz", h.opened(), d.Asked(), 2*rate)
		}
		if got, want := d.Rates(), []output.RateAt{{Frame: 0, Rate: rate}, {Frame: frames(pa), Rate: 2 * rate}}; !slices.Equal(got, want) {
			t.Errorf("rates %v, want %v", got, want)
		}
		sameFrames(t, "heard", d.Heard(), slices.Concat(pa, pb))
		if s := without(evs)[1].(Started); s.ID != tb.ID || s.Output != 2*rate {
			t.Errorf("second event %+v, want b started at %d Hz", s, 2*rate)
		}
		if !d.Closed() {
			t.Error("the device is open after the end")
		}
	})

	t.Run("resampled", func(t *testing.T) {
		h := newHarness(t, 48000)
		ta, tb := h.serve("a.wav", &file{data: a}), h.serve("b.wav", &file{data: b})
		h.e.Play(ta, 0, false)
		h.e.SetNext(tb)
		h.playUntil(ended)
		// Each track is resampled on its own, a's tail flushed in full.
		sameFrames(t, "heard", h.dev().Heard(), slices.Concat(resampled(t, pa, rate), resampled(t, pb, 2*rate)))
	})
}

func TestPauseResume(t *testing.T) {
	h, p := playing(t)
	d := h.dev()
	h.apply(h.e.Pause, d.Paused)
	n := heard(d)
	if pos := h.e.Position(); pos != duration(int64(n), rate) {
		t.Errorf("Position() = %v paused after %d frames, want %v", pos, n, duration(int64(n), rate))
	}
	if got := d.Play(10 * chunk(d)); got != 0 {
		t.Errorf("played %d frames while paused", got)
	}
	if pos := h.e.Position(); pos != duration(int64(n), rate) {
		t.Errorf("Position() moved to %v while paused", pos)
	}
	h.e.Resume()
	h.playUntil(ended)
	sameFrames(t, "heard", d.Heard(), p)
}

func TestPlayPaused(t *testing.T) {
	data := wav(rate, 2, 2*rate, 9)
	h := newHarness(t, 0)
	tr := h.serve("a.wav", &file{data: data})
	at := duration(4000, rate)
	h.e.Play(tr, at, true)
	h.playUntil(startedID(tr.ID))
	d := h.dev()
	// The first frames are written right after Started.
	h.waitFor("the first frames", func() bool { return d.Queued() > 0 })
	if !d.Paused() || h.e.Position() != at {
		t.Fatalf("started paused: device paused %v, Position %v; want true, %v", d.Paused(), h.e.Position(), at)
	}
	h.e.Resume()
	h.playUntil(ended)
	sameFrames(t, "heard", d.Heard(), fade(pcm(t, data)[2*4000:], rate*fadeMillis/1000))
}

func TestVolume(t *testing.T) {
	data := wav(rate, 2, rate, 10)
	h := newHarness(t, 0)
	h.e.SetVolume(0.5)
	h.e.Play(h.serve("a.wav", &file{data: data}), 0, false)
	h.playUntil(ended)
	want := pcm(t, data)
	for i := range want {
		want[i] *= 0.5
	}
	sameFrames(t, "heard", h.dev().Heard(), want)
}

func TestFailed(t *testing.T) {
	subsonic := `{"subsonic-response":{"status":"failed","error":{"code":70,"message":"Song not found"}}}`
	for _, c := range []struct {
		name string
		f    *file // nil: none is served
		msg  string
		is   error
	}{
		{"missing", nil, "the server answered 404 Not Found", nil},
		{"Subsonic error", &file{data: []byte(subsonic), typ: "application/json", status: http.StatusOK}, "Song not found", nil},
		{"unsupported", &file{data: wav(rate, 6, rate, 11)}, "5.1 audio is not supported", decode.ErrUnsupported},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t, 0)
			tr := Track{ID: 7, URL: h.srv.URL + "/a.wav"}
			if c.f != nil {
				tr = h.serve("a.wav", c.f)
			}
			h.e.Play(tr, 0, false)
			evs := h.playUntil(failed)
			f := evs[len(evs)-1].(Failed)
			if len(evs) != 1 || f.ID != tr.ID || f.Err.Error() != c.msg {
				t.Fatalf("events %#v, want only Failed for %d with %q", evs, tr.ID, c.msg)
			}
			if c.is != nil && !errors.Is(f.Err, c.is) {
				t.Errorf("Failed's error does not wrap %v", c.is)
			}
			if _, ok := errors.AsType[*stream.Error](f.Err); c.is == nil && !ok {
				t.Error("Failed's error does not wrap the stream's")
			}
			if h.opened() != 0 {
				t.Error("a device was opened for a track that failed")
			}
		})
	}

	t.Run("successor", func(t *testing.T) {
		a := wav(rate, 2, rate, 12)
		h := newHarness(t, 0)
		ta := h.serve("a.wav", &file{data: a})
		tb := Track{ID: 99, URL: h.srv.URL + "/missing.wav"}
		h.e.Play(ta, 0, false)
		h.e.SetNext(tb)
		evs := h.playUntil(failed)
		// The current track plays out first.
		sameEvents(t, without(evs), evs[0], Failed{ID: tb.ID, Err: evs[len(evs)-1].(Failed).Err})
		sameFrames(t, "heard", h.dev().Heard(), pcm(t, a))
		if !h.dev().Closed() || h.e.Position() != 0 {
			t.Errorf("after the successor failed: device closed %v, Position %v; want true, 0", h.dev().Closed(), h.e.Position())
		}
	})
}

// TestDevice covers what follows a device that goes, fails or changes:
// playback goes on on a new device from the frame last heard, faded in.
func TestDevice(t *testing.T) {
	fadeFrames := rate * fadeMillis / 1000
	for _, c := range []struct {
		name   string
		event  func(h *harness, d *output.NullDevice)
		lost   bool
		device string
	}{
		{"lost", func(h *harness, d *output.NullDevice) { d.Send(output.Lost) }, true, "test"},
		{"write fails", func(h *harness, d *output.NullDevice) { d.FailWrites(errors.New("gone")) }, true, "test"},
		{"changed", func(h *harness, d *output.NullDevice) { d.Send(output.Changed) }, false, "test"},
		{"set output", func(h *harness, d *output.NullDevice) { h.e.SetOutput(output.Options{Device: "other"}) }, false, "other"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, p := playing(t)
			first := h.dev()
			h.apply(func() { c.event(h, first) }, first.Closed)
			n := heard(first)
			if pos := h.e.Position(); pos != duration(int64(n), rate) {
				t.Errorf("Position() = %v, want %v", pos, duration(int64(n), rate))
			}
			if c.lost {
				evs := h.playUntil(func(ev Event) bool { _, ok := ev.(DeviceLost); return ok })
				if _, ok := evs[len(evs)-1].(DeviceLost); !ok || h.opened() != 1 {
					t.Fatalf("events %#v, %d devices; want DeviceLost and no new device", evs, h.opened())
				}
				h.e.Resume()
			}
			evs := h.playUntil(ended)
			for _, ev := range evs {
				switch ev.(type) {
				case DeviceLost:
					t.Errorf("DeviceLost after a device %s", c.name)
				case OutputRate:
					t.Errorf("OutputRate for a device at the same rate: %#v", ev)
				}
			}
			second := h.dev()
			if h.opened() != 2 || second.Options().Device != c.device {
				t.Fatalf("opened %d devices, the last on %q; want 2, on %q", h.opened(), second.Options().Device, c.device)
			}
			sameFrames(t, "heard on the first device", first.Heard(), p[:2*n])
			sameFrames(t, "heard on the second device", second.Heard(), fade(p[2*n:], fadeFrames))
		})
	}
}

func TestNoGoroutineIsLeft(t *testing.T) {
	const worker, reader, engine = "audio.(*track).run", "stream.(*Reader).run", "audio.(*Engine).run"
	data := wav(rate, 2, 3*rate, 13)
	h := newHarness(t, 0)
	ta, tb, tc := h.serve("a.wav", &file{data: data}), h.serve("b.wav", &file{data: data}), h.serve("c.wav", &file{data: data})
	h.e.Play(ta, 0, false)
	h.e.SetNext(tb)
	h.playHalfSecond()
	h.waitFor("two workers", func() bool { return goroutines(worker) == 2 && goroutines(reader) == 2 })

	h.apply(func() { h.e.Play(tc, 0, false) }, func() bool { return goroutines(worker) == 1 && goroutines(reader) == 1 })
	h.playHalfSecond()
	h.apply(func() { h.e.SetNext(tb) }, func() bool { return goroutines(worker) == 2 })

	h.apply(h.e.Stop, func() bool { return goroutines(worker) == 0 && goroutines(reader) == 0 })
	if !h.dev().Closed() || h.e.Position() != 0 {
		t.Errorf("after Stop: device closed %v, Position %v; want true, 0", h.dev().Closed(), h.e.Position())
	}

	h.e.Play(ta, 0, false)
	h.playHalfSecond()
	h.close()
	if n := goroutines(worker) + goroutines(reader) + goroutines(engine); n != 0 {
		t.Errorf("%d goroutines left after Close", n)
	}
	if !h.dev().Closed() {
		t.Error("the device is open after Close")
	}
}

func TestTruncatedFileFailsAfterItsAudio(t *testing.T) {
	full := wav(rate, 2, 2*rate, 14)
	// The header states two seconds; one second and half a frame follow.
	a := full[:len(full)-rate*4+2]
	h := newHarness(t, 0)
	ta, tb := h.serve("a.wav", &file{data: a}), h.serve("b.wav", &file{data: wav(rate, 2, rate, 15)})
	h.e.Play(ta, 0, false)
	h.e.SetNext(tb)
	evs := h.playUntil(failed)

	// Every frame there is plays, then the track fails: it does not end, and
	// the successor does not start.
	f := evs[len(evs)-1].(Failed)
	sameEvents(t, without(evs), evs[0], Failed{ID: ta.ID, Err: f.Err})
	if f.Err.Error() != "the file is damaged or incomplete" || !errors.Is(f.Err, io.ErrUnexpectedEOF) {
		t.Errorf("Failed with %q (%v), want the file damaged, wrapping io.ErrUnexpectedEOF", f.Err, errors.Unwrap(f.Err))
	}
	sameFrames(t, "heard", h.dev().Heard(), pcm(t, full)[:2*rate])
	if !h.dev().Closed() || h.e.Position() != time.Second {
		t.Errorf("after the failure: device closed %v, Position %v; want true, 1s", h.dev().Closed(), h.e.Position())
	}
}

func TestUnresampledRateFails(t *testing.T) {
	h := newHarness(t, 48000)
	tr := h.serve("a.wav", &file{data: wav(48001, 2, 48001, 16)})
	h.e.Play(tr, 0, false)
	evs := h.playUntil(failed)
	f := evs[len(evs)-1].(Failed)
	if len(evs) != 1 || f.ID != tr.ID || f.Err.Error() != "audio at 48001 Hz cannot be resampled to 48000 Hz" {
		t.Fatalf("events %#v, want only Failed for %d because of the rate", evs, tr.ID)
	}
	if !h.dev().Closed() {
		t.Error("the device is open after the failure")
	}
}

// TestPositionDuringSeek reads the position without pause while seeks reset
// the device: every reading is the position before the seek or after it.
func TestPositionDuringSeek(t *testing.T) {
	h, _ := playing(t)
	d := h.dev()
	h.apply(h.e.Pause, d.Paused)
	for i := range 30 {
		before, target := h.e.Position(), duration(int64(2000+500*i), rate)
		stop := make(chan struct{})
		var odd []time.Duration
		var wg sync.WaitGroup
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				if p := h.e.Position(); p != before && p != target {
					odd = append(odd, p)
				}
			}
		})
		h.e.Seek(target)
		h.waitFor("the seek", func() bool { return h.e.Position() == target })
		close(stop)
		wg.Wait()
		if len(odd) > 0 {
			t.Fatalf("seeking from %v to %v, Position() read %v", before, target, odd)
		}
		// Play a little, so that the device has counted frames when the
		// next seek resets it.
		h.e.Resume()
		h.apply(h.e.Pause, d.Paused)
	}
}

func TestSeekBackBeforeDamage(t *testing.T) {
	full := wav(rate, 2, 2*rate, 14)
	a := full[:len(full)-rate*4+2] // one second of the two the header states
	h := newHarness(t, 0)
	tr := h.serve("a.wav", &file{data: a})
	h.e.Play(tr, 0, false)
	// The worker has met the damage by now: the second is all decoded.
	h.playHalfSecond()
	at := duration(800, rate)
	h.apply(func() { h.e.Seek(at) }, func() bool { return h.e.Position() == at })
	before := heard(h.dev())
	evs := h.playUntil(failed)
	sameEvents(t, without(evs), evs[0], Failed{ID: tr.ID, Err: evs[len(evs)-1].(Failed).Err})
	sameFrames(t, "heard after the seek", h.dev().Heard()[2*before:], fade(pcm(t, full)[2*800:2*rate], rate*fadeMillis/1000))
}

// TestRateChangeDoesNotWaitForTheSuccessor plays the first track to its
// last frame while the successor, at another rate, is stalled.
func TestRateChangeDoesNotWaitForTheSuccessor(t *testing.T) {
	a, b := wav(rate, 2, rate/2, 20), wav(2*rate, 2, rate, 21)
	pa := resampled(t, pcm(t, a), rate)
	fb := &file{data: b, stallAt: 44 + 400, release: make(chan struct{})}
	h := newHarness(t, 48000)
	ta, tb := h.serve("a.wav", &file{data: a}), h.serve("b.wav", fb)
	h.e.Play(ta, 0, false)
	h.e.SetNext(tb)
	// b's header is read at once; then its body stalls.
	h.waitFor("the successor's request", func() bool { return h.srv.requests("/b.wav") == 1 })
	time.Sleep(2 * time.Millisecond)
	h.playUntil(func(ev Event) bool {
		if ev != (Buffering{ID: ta.ID, On: true}) {
			return false
		}
		if n := heard(h.dev()); n != frames(pa) {
			t.Errorf("waiting for b after %d frames of a were heard, want all %d", n, frames(pa))
		}
		return true
	})
	close(fb.release)
	h.playUntil(ended)
	sameFrames(t, "heard", h.dev().Heard(), slices.Concat(pa, resampled(t, pcm(t, b), 2*rate)))
}

// A fadingDevice plays on through a fade when it is paused or closed, as
// the macOS device does: what plays while it pauses counts as heard.
type fadingDevice struct{ *output.NullDevice }

const fadeOut = 400

func (d fadingDevice) Pause() {
	d.Play(fadeOut)
	d.NullDevice.Pause()
}

func (d fadingDevice) Close() {
	d.Play(fadeOut)
	d.NullDevice.Close()
}

func TestDeviceChangeReplaysNothing(t *testing.T) {
	for _, c := range []struct {
		name  string
		event func(h *harness, d *output.NullDevice)
	}{
		{"changed", func(h *harness, d *output.NullDevice) { d.Send(output.Changed) }},
		{"set output", func(h *harness, d *output.NullDevice) { h.e.SetOutput(output.Options{Device: "other"}) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			data := wav(rate, 2, 3*rate, 22)
			p := pcm(t, data)
			h := newHarness(t, 0)
			h.mu.Lock()
			h.wrap = func(d *output.NullDevice) output.Device { return fadingDevice{d} }
			h.mu.Unlock()
			h.e.Play(h.serve("a.wav", &file{data: data}), 0, false)
			h.playHalfSecond()
			first := h.dev()
			h.apply(func() { c.event(h, first) }, first.Closed)
			h.playUntil(ended)
			n := heard(first)
			sameFrames(t, "heard on the first device", first.Heard(), p[:2*n])
			sameFrames(t, "heard on the second device", h.dev().Heard(), fade(p[2*n:], rate*fadeMillis/1000))
		})
	}
}

func TestOutputRate(t *testing.T) {
	data := wav(rate, 2, 3*rate, 23)
	h := newHarness(t, 48000)
	tr := h.serve("a.wav", &file{data: data})
	h.e.Play(tr, 0, false)
	h.playHalfSecond()
	h.mu.Lock()
	h.devRate = 44100
	h.mu.Unlock()
	first := h.dev()
	h.apply(func() { first.Send(output.Changed) }, first.Closed)
	evs := h.playUntil(ended)
	sameEvents(t, without(evs), evs[0], OutputRate{ID: tr.ID, Rate: 44100}, Ended{ID: tr.ID})
	if s := evs[0].(Started); s.Output != 48000 {
		t.Errorf("Started at %d Hz, want 48000", s.Output)
	}
}

// A lateDevice finishes playing between two readings of its position, as
// a real device may: the first reading once all is heard says one frame is
// left, and every later one is true.
type lateDevice struct {
	*output.NullDevice
	told atomic.Bool
}

func (d *lateDevice) Position() int64 {
	p := d.NullDevice.Position()
	if d.Queued() == 0 && !d.told.Swap(true) {
		return p - 1
	}
	return p
}

func TestEndAfterTheDeviceFinishesLate(t *testing.T) {
	data := wav(rate, 2, rate, 24)
	h := newHarness(t, 0)
	h.mu.Lock()
	h.wrap = func(d *output.NullDevice) output.Device { return &lateDevice{NullDevice: d} }
	h.mu.Unlock()
	tr := h.serve("a.wav", &file{data: data})
	h.e.Play(tr, 0, false)
	evs := h.playUntil(ended)
	sameEvents(t, evs, evs[0], Ended{ID: tr.ID})
}

// A pullDevice plays only when its position is read after Drain, a chunk a
// reading, as the macOS device plays a last buffer left pending after its
// run went dry.
type pullDevice struct {
	*output.NullDevice
	drained atomic.Bool
}

func (d *pullDevice) Drain() {
	d.drained.Store(true)
	d.NullDevice.Drain()
}

func (d *pullDevice) Position() int64 {
	if d.drained.Load() {
		d.Play(chunk(d.NullDevice))
	}
	return d.NullDevice.Position()
}

func TestBufferingPlaysOutTheDevice(t *testing.T) {
	data := wav(rate, 2, 5*rate, 25)
	f := &file{data: data, stallAt: len(data) - 2*rate*4 + 1, release: make(chan struct{})}
	h := newHarness(t, 0)
	h.mu.Lock()
	h.wrap = func(d *output.NullDevice) output.Device { return &pullDevice{NullDevice: d} }
	h.mu.Unlock()
	tr := h.serve("a.wav", f)
	h.e.Play(tr, 0, false)
	h.playUntil(func(ev Event) bool { return ev == Buffering{ID: tr.ID, On: true} })
	// While it waits for the network, the engine plays out what the device
	// holds without the test's clock.
	d := h.dev()
	h.waitFor("the device to play out", func() bool { return d.Queued() == 0 })
	close(f.release)
	h.playUntil(ended)
	sameFrames(t, "heard", d.Heard(), pcm(t, data))
}
