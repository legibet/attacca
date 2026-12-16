// Package audio plays tracks streamed over HTTP on an output device: it
// decodes them, resamples them to the device's rate when it differs, joins
// consecutive tracks of one rate without a gap, and reports what happens.
//
// One goroutine owns the engine. It runs the caller's commands, feeds the
// device and emits events. Each open track has a worker goroutine that
// decodes into the track's ring (track.go); the rings are all the engine
// shares with them.
package audio

import (
	"net/http"
	"sync"
	"time"

	"github.com/legibet/attacca/internal/audio/decode"
	"github.com/legibet/attacca/internal/audio/output"
	"github.com/legibet/attacca/internal/audio/resample"
)

const (
	// chunkMillis is how much audio the engine writes at a time. A Write
	// that finds the device full blocks for about this long, so it bounds
	// how long a command waits.
	chunkMillis = 10
	// fadeMillis is the fade-in after a seek to anywhere but the start.
	fadeMillis = 10
	// drainPoll is how often the engine looks at a drained device while
	// frames written to it are unheard.
	drainPoll = 5 * time.Millisecond
)

// A Track is a file to play.
type Track struct {
	// ID is the caller's name for this load of the track, which the events
	// about it carry. Give every Play and SetNext a new ID, so that an event
	// about an earlier load cannot be taken for one about this.
	ID  uint64
	URL string
}

// Config configures an Engine.
type Config struct {
	// Client reads the streams. It must have no overall timeout: the
	// stall timer of whoever plays decides how long silence may last.
	// http.DefaultClient when nil.
	Client *http.Client
	// Open opens an output device: output.Open when nil. Tests give the
	// null device.
	Open func(opts output.Options, rate int) (output.Device, error)
	// Output is the device to open. Change it later with SetOutput.
	Output output.Options
	// Events receives the events in order, on the engine goroutine. It must
	// not block or call the Engine.
	Events func(Event)
}

// An Event is one of Started, Buffering, Ended, Failed, OutputRate and
// DeviceLost. Each names the track it is about by its ID.
type Event interface{ event() }

// Started reports that a track has begun: the engine hands its first
// frames to the device (or to the resampler ahead of it) as it sends this,
// about a quarter of a second before they are heard. For the successor that
// is the moment the transition is made: the track is the current one from
// then on, and Position is negative until the previous track's tail has
// played. Started comes paused too, after Play with paused set.
type Started struct {
	ID     uint64
	Format decode.Format
	// Duration is the file's, or zero when the file does not say.
	Duration time.Duration
	// Output is the rate the device plays at. It differs from Format.Rate
	// when the engine resamples.
	Output int
}

// Buffering reports that playback waits for audio (On) and then goes on.
// It is sent only while playing: after a seek whose audio is not decoded
// yet, when the current track's audio runs out before its end, and when the
// successor is not ready when its turn comes. Playback goes on once a second
// of audio is ready, or all there is; nothing is lost or repeated, and
// Position stands still meanwhile. Pause, Play, Stop, Ended, Failed and
// DeviceLost end a wait without a Buffering event: the engine sends one
// again if it still waits on Resume.
type Buffering struct {
	ID uint64
	On bool
}

// Ended reports that the last frame of a track without a successor has
// been heard. The device is closed and nothing is current.
type Ended struct {
	ID uint64
}

// Failed reports a permanent error of a track: the server refused it or sent
// something else, its audio is not played, is damaged or cannot be resampled
// to the device's rate, or no device could be opened for it. Err's message
// is meant for the listener, and Err wraps the cause. Playback has stopped
// and nothing is current; Position stays where the track stopped. A
// successor's failure comes when its turn comes, after the current track
// has played out, and names the successor, whose position is zero then.
type Failed struct {
	ID  uint64
	Err error
}

// OutputRate reports that the device the current track plays on now plays
// at another rate than Started said: after SetOutput, or when the device
// or the default output changed.
type OutputRate struct {
	ID   uint64
	Rate int
}

// DeviceLost reports that the device went or failed. The engine has closed
// it and paused at the position last heard; Resume opens a device again and
// goes on from there.
type DeviceLost struct {
	ID uint64
}

func (Started) event()    {}
func (Buffering) event()  {}
func (Ended) event()      {}
func (Failed) event()     {}
func (OutputRate) event() {}
func (DeviceLost) event() {}

// An Engine plays a current track and, if given one, its successor. Its
// methods are safe for concurrent use and return at once: the engine
// goroutine runs them in order. That goroutine waits for a device's Write
// for about chunkMillis at a time, and the macOS device's Pause, Flush and
// Close may take a few tens of milliseconds (they fade), and opening a
// device whose sample rate is matched waits for the rate to change; a
// command waits behind those at most.
type Engine struct {
	cfg Config

	mu    sync.Mutex
	inbox []func()
	// clockMu guards clock, and Position holds it while it reads the device,
	// so that a reading is all of one clock or all of the next: the engine
	// replaces the clock before it flushes, reopens or closes the device.
	clockMu   sync.Mutex
	clock     clock
	wake      chan struct{} // poked when the inbox gets a command
	progress  chan struct{} // poked by the workers
	quit      chan struct{}
	done      chan struct{}
	closeOnce sync.Once
	workers   sync.WaitGroup

	// Everything below belongs to the engine goroutine.
	cur  *track // nil when nothing plays
	next *track // the successor; its worker runs once cur has started
	dev  output.Device
	// asked is the rate dev was opened for; written counts the frames
	// written to it since it opened or was last flushed or reopened.
	asked   int
	written int64
	rs      *resample.Resampler // nil when dev plays at cur's rate
	out     []float32           // a chunk at the device's rate
	// The output stream since the last start, seek or new device began at
	// device frame streamDev with frame inBase of cur. Through a gapless
	// join inBase goes negative: frame 0 of the successor follows the
	// previous track's last.
	streamDev, inBase int64
	fading            bool // the stream fades in, faded frames of it done
	faded             int
	paused            bool
	filling           bool // waiting for cur's ring to be ready after a seek or an underrun
	buffering         bool // Buffering{On: true} was sent and not yet ended
	// ending: cur's last frames are written, the resampler's tail too, and
	// the device drains. No successor joins the stream any more.
	ending bool
	// reported is the device rate the caller was last told for cur.
	reported int
	volume   float64
}

// New returns an Engine and starts its goroutine. It opens no device until
// something plays.
func New(cfg Config) *Engine {
	if cfg.Client == nil {
		cfg.Client = http.DefaultClient
	}
	if cfg.Open == nil {
		cfg.Open = output.Open
	}
	e := &Engine{
		cfg:      cfg,
		wake:     make(chan struct{}, 1),
		progress: make(chan struct{}, 1),
		quit:     make(chan struct{}),
		done:     make(chan struct{}),
		volume:   1,
	}
	go e.run()
	return e
}

// Play replaces what plays with t, starting at at, and drops the successor.
// With paused, the track is opened and its first frames are queued, but it
// waits for Resume. The device stays open when it was opened for t's rate.
func (e *Engine) Play(t Track, at time.Duration, paused bool) {
	e.post(func() { e.play(t, at, paused) })
}

// SetNext sets the track to go on with after the current one, or none for
// the zero Track. It replaces a successor that has not started; one that has
// started is the current track, and t follows it.
func (e *Engine) SetNext(t Track) {
	e.post(func() { e.setNext(t) })
}

// Pause stops the sound at once.
func (e *Engine) Pause() {
	e.post(func() { e.setPaused(true) })
}

// Resume goes on from the frame where Pause stopped, opening a device if
// the last was lost.
func (e *Engine) Resume() {
	e.post(func() { e.setPaused(false) })
}

// Seek moves the current track to at. The audio queued is discarded without
// a click, and playback fades in over 10 ms unless at is the start. Position
// is at until the audio there is heard. Paused stays paused. A seek to the
// end or past it ends the track.
func (e *Engine) Seek(at time.Duration) {
	e.post(func() { e.seek(at) })
}

// Stop stops playback and closes the tracks and the device.
func (e *Engine) Stop() {
	e.post(func() { e.stop(0) })
}

// SetVolume sets the gain, 0 to 1, of the device and of every device opened
// later. At 1 the samples pass unchanged.
func (e *Engine) SetVolume(gain float64) {
	e.post(func() {
		e.volume = gain
		if e.dev != nil {
			e.dev.SetVolume(gain)
		}
	})
}

// SetOutput changes the device to play on. Playback moves to it and goes on
// from where it was heard.
func (e *Engine) SetOutput(opts output.Options) {
	e.post(func() {
		e.cfg.Output = opts
		e.change()
	})
}

// Position returns the position of the current track that is heard now:
// exact to the frame from what the device has played, the target of a seek
// until its audio is heard, negative right after a gapless transition. A
// command shows in it once the engine goroutine has run it, a moment after
// the call.
func (e *Engine) Position() time.Duration {
	e.clockMu.Lock()
	defer e.clockMu.Unlock()
	return e.clock.position()
}

// Close stops playback, ends the engine goroutine and the workers, and
// waits for them. Later calls do nothing.
func (e *Engine) Close() {
	e.closeOnce.Do(func() {
		close(e.quit)
		<-e.done
		e.workers.Wait()
	})
}

func (e *Engine) post(f func()) {
	e.mu.Lock()
	e.inbox = append(e.inbox, f)
	e.mu.Unlock()
	poke(e.wake)
}

func (e *Engine) emit(ev Event) { e.cfg.Events(ev) }

// A clock is what Position reads: a position that stands, or one that
// follows the device.
type clock struct {
	dev output.Device // nil: the position stands at at
	at  time.Duration
	// Frame frame of the track is heard at device frame base.
	base, frame   int64
	rate, devRate int
	length        int64 // the track's frames, or -1
}

func (c clock) position() time.Duration {
	if c.dev == nil {
		return c.at
	}
	f := c.frame + (c.dev.Position()-c.base)*int64(c.rate)/int64(c.devRate)
	if c.length >= 0 {
		f = min(f, c.length)
	}
	return duration(f, c.rate)
}

// hold makes the position stand at at.
func (e *Engine) hold(at time.Duration) {
	e.clockMu.Lock()
	e.clock = clock{at: at}
	e.clockMu.Unlock()
}

// follow makes the position follow the device through the current stream.
func (e *Engine) follow() {
	t := e.cur
	e.clockMu.Lock()
	e.clock = clock{
		dev:     e.dev,
		base:    e.streamDev,
		frame:   e.inBase,
		rate:    t.format.Rate,
		devRate: e.dev.Rate(),
		length:  t.length,
	}
	e.clockMu.Unlock()
}

func (e *Engine) run() {
	defer close(e.done)
	for {
		select {
		case <-e.quit:
			e.stop(0)
			return
		default:
		}
		e.mu.Lock()
		inbox := e.inbox
		e.inbox = nil
		e.mu.Unlock()
		for _, f := range inbox {
			f()
		}
		var events <-chan output.Event
		if e.dev != nil {
			events = e.dev.Events()
			select {
			case ev := <-events:
				e.deviceEvent(ev)
				continue
			default:
			}
		}
		w := e.step()
		if w == busy {
			continue
		}
		var poll <-chan time.Time
		if w == drain {
			poll = time.After(drainPoll)
		}
		select {
		case <-e.quit:
		case <-e.wake:
		case <-e.progress:
		case ev := <-events:
			e.deviceEvent(ev)
		case <-poll:
		}
	}
}

// A wait is what the engine waits for after a step.
type wait int

const (
	busy  wait = iota // nothing: it goes on at once
	idle              // a command, a worker or an event of the device
	drain             // the same, and the device: it looks again in drainPoll
)

// step does the next piece of playback and says what the engine waits for
// then. A wait for the device is decided from the reading of its position
// that found frames unheard, never from a later one: the device may finish
// in between, and only another step acts on that.
func (e *Engine) step() wait {
	t := e.cur
	if t == nil || t.started && e.paused {
		return idle
	}
	st := t.state()
	if !t.started {
		if !st.ready() {
			return idle
		}
		e.begin(t, st)
		return busy
	}
	if e.filling {
		if !st.ready() {
			return e.buffer()
		}
		e.filling = false
	}
	switch {
	case st.avail > 0:
		if e.dev == nil {
			if err := e.prepare(st.format.Rate); err != nil {
				e.fail(t, err)
				return busy
			}
			e.newStream(t.frame)
			e.follow()
			if r := e.dev.Rate(); r != e.reported {
				e.reported = r
				e.emit(OutputRate{ID: t.ID, Rate: r})
			}
		}
		e.setBuffering(false)
		e.render(t)
		return busy
	case !st.done():
		// An underrun.
		e.filling = true
		return e.buffer()
	}
	return e.end(t, st)
}

// buffer waits for a worker, with Buffering sent. The device plays out what
// it holds meanwhile, and the engine keeps looking at it until all is heard:
// the macOS device plays the last frames of a run only when asked again.
func (e *Engine) buffer() wait {
	e.setBuffering(true)
	if e.dev != nil && e.dev.Position() < e.written {
		return drain
	}
	return idle
}

// begin starts t, the current track or, after a change of rate, the
// successor: it readies the device for t's rate, queues t's first frames
// and sends Started.
func (e *Engine) begin(t *track, st trackState) {
	e.setBuffering(false)
	if t != e.cur {
		e.cur.close()
		e.cur, e.next = t, nil
		e.hold(0)
	}
	if st.failedEmpty() {
		e.fail(t, trackFailure(st.err))
		return
	}
	rate := st.format.Rate
	if err := e.prepare(rate); err != nil {
		e.fail(t, err)
		return
	}
	t.started = true
	t.frame = frameAt(t.at, rate)
	if st.length >= 0 {
		t.frame = min(t.frame, st.length)
	}
	e.filling, e.ending = false, false
	e.newStream(t.frame)
	e.follow()
	e.reported = e.dev.Rate()
	e.emit(Started{ID: t.ID, Format: st.format, Duration: duration(max(st.length, 0), rate), Output: e.reported})
	if e.next != nil {
		e.open(e.next)
	}
	if st.avail > 0 {
		// Into an empty device, so it does not block even while paused.
		e.render(t)
	}
}

// end goes on after the last frame of t has gone into the output: it joins
// the successor, or lets the device play out and then ends, fails or starts
// the successor at its rate.
func (e *Engine) end(t *track, st trackState) wait {
	n := e.next
	var ns trackState
	if n != nil {
		ns = n.state()
	}
	// The engine waits for a successor that may join this stream, but not for
	// one known to be at another rate.
	mayJoin := n != nil && st.err == nil && (!ns.opened || ns.format.Rate == t.format.Rate)
	if e.dev != nil && !e.ending && mayJoin {
		if !ns.ready() {
			return e.buffer()
		}
		if ns.opened && ns.format.Rate == t.format.Rate && !ns.failedEmpty() {
			e.commit(n, ns)
			return busy
		}
	}
	if e.dev != nil {
		// No successor joins this stream any more: flush the resampler's
		// tail and let the device play out.
		e.ending = true
		if e.rs != nil {
			if k := e.rs.Flush(e.out); k > 0 {
				e.setBuffering(false)
				e.write(e.out[:k*output.Channels])
				return busy
			}
		}
		if e.dev.Position() < e.written {
			e.dev.Drain()
			return drain
		}
	}
	// Every frame of t has been heard.
	switch {
	case st.err != nil:
		e.fail(t, trackFailure(st.err))
	case n == nil:
		e.stop(duration(t.frame, t.format.Rate))
		e.emit(Ended{ID: t.ID})
	case !ns.ready():
		return e.buffer()
	default:
		e.begin(n, ns)
	}
	return busy
}

// commit makes the successor, whose rate is the current track's, the
// current track. Its frames follow the current track's last in the same
// stream, through the same resampler.
func (e *Engine) commit(n *track, ns trackState) {
	e.setBuffering(false)
	e.inBase -= e.cur.frame
	e.cur.close()
	e.cur, e.next = n, nil
	n.started, n.frame = true, 0
	e.follow()
	e.reported = e.dev.Rate()
	e.emit(Started{ID: n.ID, Format: ns.format, Duration: duration(max(ns.length, 0), ns.format.Rate), Output: e.reported})
}

// render takes the next frames of t's ring and writes them to the device,
// resampled when its rate differs.
func (e *Engine) render(t *track) {
	src := t.frames()
	var out []float32
	var took int
	if e.rs == nil {
		n := min(len(src), len(e.out))
		out = e.out[:copy(e.out, src[:n])]
		took = n / output.Channels
	} else {
		w, r := e.rs.Process(e.out, src)
		out, took = e.out[:w*output.Channels], r
	}
	t.take(took)
	t.frame += int64(took)
	if len(out) > 0 {
		e.write(out)
	}
}

// write writes p to the device, faded in at the start of a stream that
// fades. A device that fails is lost.
func (e *Engine) write(p []float32) {
	if e.fading {
		n := e.dev.Rate() * fadeMillis / 1000
		for i := 0; i < len(p) && e.faded < n; i += output.Channels {
			g := float32(e.faded) / float32(n)
			p[i] *= g
			p[i+1] *= g
			e.faded++
		}
		e.fading = e.faded < n
	}
	if err := e.dev.Write(p); err != nil {
		e.lose()
		return
	}
	e.written += int64(len(p) / output.Channels)
}

// newStream starts the output stream afresh at frame of the current track,
// at the frames written so far.
func (e *Engine) newStream(frame int64) {
	e.streamDev, e.inBase = e.written, frame
	if e.rs != nil {
		e.rs.Reset()
	}
	e.fading, e.faded = frame > 0, 0
}

// prepare readies the device for a stream at rate: the device in use when
// it was opened for rate, the same device reopened when not, so that a
// matched sample rate is not put back in between, or a new one. What was
// written to the device in use has been heard or flushed. The error is the
// Failed error of the track to play.
func (e *Engine) prepare(rate int) error {
	switch {
	case e.dev == nil:
		dev, err := e.cfg.Open(e.cfg.Output, rate)
		if err != nil {
			return deviceFailure(err)
		}
		dev.SetVolume(e.volume)
		e.dev = dev
	case e.asked != rate:
		e.hold(max(e.Position(), 0))
		if err := e.dev.Reopen(rate); err != nil {
			return deviceFailure(err)
		}
	default:
		return nil
	}
	if e.paused {
		e.dev.Pause()
	}
	e.asked, e.written, e.ending = rate, 0, false
	e.out = make([]float32, max(e.dev.Rate()*chunkMillis/1000, 1)*output.Channels)
	e.rs = nil
	if e.dev.Rate() != rate {
		rs, err := resample.New(rate, e.dev.Rate())
		if err != nil {
			return err
		}
		e.rs = rs
	}
	return nil
}

// closeDevice closes the device, keeping the position heard.
func (e *Engine) closeDevice() {
	e.hold(max(e.Position(), 0))
	e.dev.Close()
	e.dev, e.written, e.ending = nil, 0, false
}

// reopen closes the device and makes the current track go on, on the next
// device opened, from the frame last heard.
func (e *Engine) reopen() {
	if e.dev == nil {
		return
	}
	e.closeDevice()
	if e.cur != nil && e.cur.started {
		e.seek(e.Position())
	}
}

// change moves playback to a device opened afresh, after SetOutput or a
// Changed device. The device is paused first: it fades out, and what it
// plays meanwhile counts as heard, so that the next device does not play it
// again.
func (e *Engine) change() {
	if e.dev != nil && !e.paused {
		e.dev.Pause()
	}
	e.reopen()
}

// lose follows a device that went or failed: playback pauses at the
// position last known.
func (e *Engine) lose() {
	e.reopen()
	e.paused, e.buffering = true, false
	if e.cur != nil {
		e.emit(DeviceLost{ID: e.cur.ID})
	}
}

func (e *Engine) deviceEvent(ev output.Event) {
	switch ev {
	case output.Lost:
		e.lose()
	case output.Changed:
		e.change()
	}
}

// setBuffering sends Buffering when the wait begins or ends. The device
// plays out what it holds while the engine waits.
func (e *Engine) setBuffering(on bool) {
	if on == e.buffering {
		return
	}
	e.buffering = on
	if on && e.dev != nil {
		e.dev.Drain()
	}
	e.emit(Buffering{ID: e.cur.ID, On: on})
}

func (e *Engine) open(t *track) {
	e.workers.Go(func() { t.run(e.cfg.Client, e.progress) })
}

func (e *Engine) play(t Track, at time.Duration, paused bool) {
	at = max(at, 0)
	e.hold(at)
	for _, old := range []*track{e.cur, e.next} {
		if old != nil {
			old.close()
		}
	}
	e.cur, e.next = newTrack(t, at), nil
	e.open(e.cur)
	if e.dev != nil {
		e.dev.Flush()
		e.written = 0
	}
	e.setPaused(paused)
	e.filling, e.buffering, e.ending = false, false, false
}

func (e *Engine) setNext(t Track) {
	if e.next != nil {
		e.next.close()
		e.next = nil
	}
	if t == (Track{}) || e.cur == nil {
		return
	}
	e.next = newTrack(t, 0)
	if e.cur.started {
		e.open(e.next)
	}
}

func (e *Engine) setPaused(paused bool) {
	if paused == e.paused {
		return
	}
	e.paused = paused
	if paused {
		// A pause ends a wait for audio, and says so: the caller may not
		// have had the wait's Buffering yet when it sent the pause.
		e.setBuffering(false)
	}
	if e.dev != nil {
		if paused {
			e.dev.Pause()
		} else {
			e.dev.Resume()
		}
	}
}

func (e *Engine) seek(at time.Duration) {
	t := e.cur
	if t == nil {
		return
	}
	at = max(at, 0)
	t.seek(at)
	if !t.started {
		t.at = at
		e.hold(at)
		return
	}
	t.frame = frameAt(at, t.format.Rate)
	if t.length >= 0 {
		t.frame = min(t.frame, t.length)
	}
	e.hold(duration(t.frame, t.format.Rate))
	if e.dev != nil {
		e.dev.Flush()
		e.written = 0
	}
	e.ending, e.filling = false, true
	e.newStream(t.frame)
	if e.dev != nil {
		e.follow()
	}
}

// stop closes the tracks and the device and leaves the position at at.
func (e *Engine) stop(at time.Duration) {
	e.hold(at)
	if e.dev != nil {
		e.dev.Close()
	}
	for _, t := range []*track{e.cur, e.next} {
		if t != nil {
			t.close()
		}
	}
	e.cur, e.next, e.dev, e.rs = nil, nil, nil, nil
	e.written = 0
	e.paused, e.filling, e.buffering, e.ending = false, false, false, false
}

func (e *Engine) fail(t *track, err error) {
	e.stop(e.Position())
	e.emit(Failed{ID: t.ID, Err: err})
}

// duration returns the time of frame f at rate, rounded up to the
// nanosecond so that frameAt gives f back.
func duration(f int64, rate int) time.Duration {
	r := int64(rate)
	q, m := f/r, f%r
	if m < 0 {
		q, m = q-1, m+r
	}
	return time.Duration(q)*time.Second + time.Duration((m*int64(time.Second)+r-1)/r)
}

// frameAt returns the frame at time at, which is not negative, at rate.
func frameAt(at time.Duration, rate int) int64 {
	r := int64(rate)
	return int64(at/time.Second)*r + int64(at%time.Second)*r/int64(time.Second)
}
