package audio

import (
	"context"
	"errors"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/legibet/attacca/internal/audio/decode"
	"github.com/legibet/attacca/internal/audio/output"
	"github.com/legibet/attacca/internal/audio/stream"
)

const (
	// ringSeconds is how much audio a track decodes ahead of what the engine
	// takes.
	ringSeconds = 2
	// readFrames is the most a worker decodes at a time.
	readFrames = 4096
)

// A track is one load of a Track. Its worker goroutine opens the stream and
// the decoder, then decodes into a ring that holds ringSeconds of stereo
// frames at the file's rate. Once the ring is full it waits until a quarter
// of it is free, so that it decodes a few times a second rather than after
// every take of the engine, and after the end or an error until a seek.
//
// The worker writes only the free part of the ring and the engine reads only
// the filled part, so the engine reads the slice frames returns outside the
// lock until its next take or seek.
type track struct {
	Track
	ctx    context.Context
	cancel context.CancelFunc

	mu   sync.Mutex
	cond sync.Cond // signalled when the engine takes frames or seeks, and when ctx ends
	// opened, format, length and ring are set together, once, by the worker;
	// whoever has seen opened reads the other three without the lock.
	opened bool
	format decode.Format
	length int64 // frames, or -1 when the file does not say
	ring   []float32
	// The ring holds the frames [head, tail), counted since the worker
	// started; frame i lives at ring[i%cap*2:].
	head, tail int64
	end        bool  // tail is the end of the file
	err        error // the permanent error met since the last seek, or in opening
	seeking    bool  // the engine asked for a seek to seekAt
	seekAt     time.Duration
	// gen counts seeks: frames, the end and an error met before the last
	// are dropped.
	gen int

	// The engine goroutine's own.
	at      time.Duration // where the track starts, until it has started
	started bool          // its first frames have gone to the output
	frame   int64         // the frame the engine takes next
}

func newTrack(t Track, at time.Duration) *track {
	ctx, cancel := context.WithCancel(context.Background())
	tr := &track{Track: t, ctx: ctx, cancel: cancel, length: -1, at: at, seeking: at > 0, seekAt: at}
	tr.cond.L = &tr.mu
	context.AfterFunc(ctx, func() {
		tr.mu.Lock()
		tr.cond.Broadcast()
		tr.mu.Unlock()
	})
	return tr
}

// close stops the worker. It does not wait: the worker ends at its next
// blocking point and closes the stream itself.
func (t *track) close() { t.cancel() }

// A trackState is what the engine sees of a track at one moment.
type trackState struct {
	opened bool
	format decode.Format
	length int64
	avail  int64 // frames in the ring
	end    bool
	err    error
}

func (t *track) state() trackState {
	t.mu.Lock()
	defer t.mu.Unlock()
	return trackState{t.opened, t.format, t.length, t.tail - t.head, t.end, t.err}
}

// done reports that the ring will get no more frames.
func (s trackState) done() bool { return s.end || s.err != nil }

// ready reports that the engine may go on with the track: its ring holds a
// second of audio, or all the audio it will get.
func (s trackState) ready() bool {
	return s.done() || s.opened && s.avail >= int64(s.format.Rate)
}

// failedEmpty reports that the track failed with nothing left to play.
func (s trackState) failedEmpty() bool { return s.err != nil && s.avail == 0 }

// frames returns the frames in the ring from head on, as far as they lie in
// one piece.
func (t *track) frames() []float32 {
	t.mu.Lock()
	defer t.mu.Unlock()
	c := int64(len(t.ring) / output.Channels)
	if c == 0 {
		return nil
	}
	at := t.head % c
	n := min(t.tail-t.head, c-at)
	return t.ring[at*output.Channels : (at+n)*output.Channels]
}

// take frees the first n frames of the ring.
func (t *track) take(n int) {
	t.mu.Lock()
	t.head += int64(n)
	if t.free() >= t.refill() {
		t.cond.Signal()
	}
	t.mu.Unlock()
}

// seek empties the ring and asks the worker to go on from at.
func (t *track) seek(at time.Duration) {
	t.mu.Lock()
	t.head = t.tail
	t.end = false
	if t.opened {
		t.err = nil // an error in opening the track stays
	}
	t.seeking, t.seekAt = true, at
	t.gen++
	t.cond.Signal()
	t.mu.Unlock()
}

// free returns the room left in the ring. The caller holds mu.
func (t *track) free() int64 {
	return int64(len(t.ring)/output.Channels) - (t.tail - t.head)
}

// refill is the room the worker waits for once the ring is full. The caller
// holds mu.
func (t *track) refill() int64 {
	return max(int64(len(t.ring)/output.Channels)/4, 1)
}

// put appends frames of the given number of channels to the ring, a mono
// sample to both of its channels. The caller holds mu.
func (t *track) put(p []float32, channels int) {
	c := int64(len(t.ring) / output.Channels)
	for i := 0; i < len(p); i += channels {
		at := t.tail % c * output.Channels
		t.ring[at], t.ring[at+1] = p[i], p[i+channels-1]
		t.tail++
	}
}

// run is the worker. It pokes progress whenever the engine may find
// something new in the track.
func (t *track) run(client *http.Client, progress chan<- struct{}) {
	r, err := stream.Open(t.ctx, client, t.URL)
	if err != nil {
		t.fail(err, progress)
		return
	}
	defer func() { _ = r.Close() }()
	d, err := decode.Open(r)
	if err != nil {
		t.fail(err, progress)
		return
	}
	f := d.Format()
	t.mu.Lock()
	t.opened, t.format, t.length = true, f, d.Len()
	t.ring = make([]float32, ringSeconds*f.Rate*output.Channels)
	t.mu.Unlock()
	poke(progress)

	buf := make([]float32, readFrames*f.Channels)
	room := int64(1) // what the worker waits for: refill once the ring is full
	for {
		t.mu.Lock()
		for t.ctx.Err() == nil && !t.seeking && (t.end || t.err != nil || t.free() < room) {
			t.cond.Wait()
		}
		if t.ctx.Err() != nil {
			t.mu.Unlock()
			return
		}
		gen := t.gen
		k := 0
		if t.seeking {
			at := t.seekAt
			t.seeking = false
			t.mu.Unlock()
			// A seek at or past the end leaves the next Read at the end.
			err = d.SeekFrame(frameAt(at, f.Rate))
		} else {
			n := min(t.free(), readFrames)
			t.mu.Unlock()
			k, err = d.Read(buf[:n*int64(f.Channels)])
		}
		// Frames, the end and an error belong to the seek that produced
		// them. After an error the worker waits for a seek, which may lead
		// back into audio it can decode.
		t.mu.Lock()
		if t.gen == gen && t.ctx.Err() == nil {
			t.put(buf[:k*f.Channels], f.Channels)
			switch {
			case errors.Is(err, io.EOF):
				t.end = true
			case err != nil:
				t.err = err
			}
		}
		room = 1
		if t.free() == 0 {
			room = t.refill()
		}
		t.mu.Unlock()
		poke(progress)
	}
}

// fail records the error that stopped the worker before the decoder was
// open, unless the track was closed, which is what stopped it then.
func (t *track) fail(err error, progress chan<- struct{}) {
	t.mu.Lock()
	if t.ctx.Err() == nil {
		t.err = err
	}
	t.mu.Unlock()
	poke(progress)
}

// failure is the error of a Failed event: its message is for the listener,
// and it wraps the cause.
type failure struct {
	msg string
	err error
}

func (f *failure) Error() string { return f.msg }
func (f *failure) Unwrap() error { return f.err }

// trackFailure returns the Failed error for a track's permanent error: the
// server's message, the reason the audio is not played, or that the file is
// damaged: a decode error, or audio missing before the length it states.
func trackFailure(err error) error {
	if se, ok := errors.AsType[*stream.Error](err); ok {
		return &failure{se.Message, err}
	}
	if errors.Is(err, decode.ErrUnsupported) {
		return &failure{err.Error(), err}
	}
	return &failure{"the file is damaged or incomplete", err}
}

func deviceFailure(err error) error {
	return &failure{"the audio output could not be opened", err}
}

// poke wakes whoever waits on c without waiting itself.
func poke(c chan<- struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}
