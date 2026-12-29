package player

import (
	"math/rand/v2"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/legibet/attacca/internal/audio"
	"github.com/legibet/attacca/internal/audio/output"
)

// Reporter receives play reports. Each call runs on its own goroutine, so a
// slow server never holds up playback.
type Reporter interface {
	NowPlaying(trackID string)
	Submit(trackID string, listenStart time.Time)
}

// Config configures a Controller. StreamURL is required; the rest is optional.
type Config struct {
	// Output is the device to play on. Change it later with SetOutput.
	Output output.Options
	// StreamURL returns the URL the engine plays for a track. It is called
	// on the controller goroutine every time a track is given to the engine.
	StreamURL func(trackID string) string
	// Duration returns the library's duration of a track, or zero when it is
	// unknown. The file's own duration serves only a track the library gives
	// none.
	Duration func(trackID string) time.Duration
	// Reporter receives now-playing reports and play submissions.
	Reporter Reporter
	// OnChange is called with a new State after every change. It runs on the
	// controller goroutine and must not block or call back into the
	// Controller synchronously; the app posts the State to the UI thread.
	OnChange func(State)

	// Client reads the streams; http.DefaultClient when nil. It must have no
	// overall timeout: the stall timer decides how long silence may last.
	Client *http.Client
	// OpenDevice opens an output device; output.Open when nil.
	OpenDevice func(opts output.Options, rate int) (output.Device, error)
	// Rand draws shuffle orders; a randomly seeded source when nil.
	Rand *rand.Rand
	// StallTimeout is how long a track may load, or wait for audio, before
	// playback stops. Default 15 seconds.
	StallTimeout time.Duration
	// TickInterval is how often the listen tracker is fed while playing.
	// Default 1 second.
	TickInterval time.Duration
}

const (
	// previousRestarts is how much playback makes Previous restart the track.
	previousRestarts = 10 * time.Second
	// resyncDrift is how far the engine's position may be from the anchor's
	// before a tick moves the anchor.
	resyncDrift = 50 * time.Millisecond
)

// Status is the transport state.
type Status int

const (
	// Stopped means nothing is loaded. The queue may still have a current
	// entry, which Toggle starts.
	Stopped Status = iota
	// Loading means the current entry is being opened.
	Loading
	Playing
	Paused
)

func (s Status) String() string {
	return [...]string{"stopped", "loading", "playing", "paused"}[s]
}

// Anchor is a known playback position and the time it was read. While
// Advancing, the position grows with the clock. Position is negative right
// after a gapless transition, while the previous track's tail still plays;
// PositionAt holds such a position at zero.
type Anchor struct {
	Time      time.Time
	Position  time.Duration
	Advancing bool
}

// State is an immutable snapshot of the controller.
type State struct {
	Status Status
	// Current is the queue's current entry; its ID is zero when the queue is
	// empty.
	Current  Entry
	Rows     []Row // the queue in displayed order
	Anchor   Anchor
	Duration time.Duration // zero when unknown
	// Output is the sample rate the device plays the current track at, zero
	// until the track has started.
	Output  int
	Volume  int // 0 to 100
	Muted   bool
	Shuffle bool
	Repeat  Repeat
	// Error is a short message for the listener about the last failure. The
	// next start of playback clears it, and so does DismissError.
	Error string
}

// PositionAt returns the playback position at time t.
func (s State) PositionAt(t time.Time) time.Duration {
	pos := s.Anchor.Position
	if s.Anchor.Advancing && t.After(s.Anchor.Time) {
		pos += t.Sub(s.Anchor.Time)
	}
	if s.Duration > 0 {
		pos = min(pos, s.Duration)
	}
	return max(pos, 0)
}

// Controller plays the queue through the audio engine. It owns the engine,
// the queue and the listen tracker; all of its state changes on one
// goroutine, which sends the engine every command and handles its events in
// order. Its methods are safe for concurrent use and never wait for the
// engine.
type Controller struct {
	cfg Config

	mu        sync.Mutex
	inbox     []func()
	published State
	snapshot  Snapshot // queue snapshot taken with published
	wake      chan struct{}
	quit      chan struct{}
	done      chan struct{}
	closeOnce sync.Once

	// Everything below belongs to the controller goroutine.
	engine *audio.Engine
	queue  *Queue
	listen ListenTracker

	// cur is the entry the engine plays, and next the successor it was
	// given, each with the ID of its load; zero when there is none. loads
	// counts the loads, so that each has a new ID.
	cur, next loaded
	loads     uint64
	ready     bool // the engine has started cur
	// paused is the pause state last asked of the engine, which it takes
	// at once, so that a Toggle or a load that follows acts on it.
	paused    bool
	buffering bool // the engine waits for audio of cur

	anchor   Anchor
	duration time.Duration
	output   int
	volume   int
	muted    bool
	resume   time.Duration // where the current entry starts when nothing is loaded
	errText  string

	stallGen    int
	tickGen     int
	last        State  // last State given to OnChange
	lastRev     uint64 // c.queue.rev of c.snapshot
	lastRowsRev uint64 // c.queue.rowsRev of c.last.Rows
}

// loaded is a queue entry given to the engine, and the ID of that load.
type loaded struct {
	id    uint64
	entry Entry
}

// NewController returns a Controller with an empty queue. It opens no device
// until something plays.
func NewController(cfg Config) *Controller {
	if cfg.Rand == nil {
		cfg.Rand = rand.New(rand.NewPCG(rand.Uint64(), rand.Uint64()))
	}
	if cfg.StallTimeout <= 0 {
		cfg.StallTimeout = 15 * time.Second
	}
	if cfg.TickInterval <= 0 {
		cfg.TickInterval = time.Second
	}
	c := &Controller{
		cfg:    cfg,
		wake:   make(chan struct{}, 1),
		quit:   make(chan struct{}),
		done:   make(chan struct{}),
		queue:  New(cfg.Rand),
		volume: 100,
	}
	c.engine = audio.New(audio.Config{
		Client: cfg.Client,
		Open:   cfg.OpenDevice,
		Output: cfg.Output,
		Events: func(ev audio.Event) { c.post(func() { c.handle(ev) }) },
	})
	c.anchor = Anchor{Time: time.Now()}
	c.published = c.state(c.queue.Rows())
	c.last = c.published
	c.snapshot = c.queue.Snapshot()
	c.lastRev = c.queue.rev
	c.lastRowsRev = c.queue.rowsRev
	go c.run()
	return c
}

// State returns the latest State.
func (c *Controller) State() State {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.published
}

// Close stops playback, closes the engine and ends the controller
// goroutine, and waits for them. Later calls do nothing.
func (c *Controller) Close() {
	c.closeOnce.Do(func() {
		close(c.quit)
		<-c.done
	})
}

// Play replaces the queue with trackIDs and plays the entry at index start.
func (c *Controller) Play(trackIDs []string, start int) {
	c.post(func() {
		c.queue.Replace(trackIDs, start)
		if c.queue.Len() == 0 {
			c.stopPlayback()
			return
		}
		c.load(0, false)
	})
}

// PlayNext inserts trackIDs after the current entry, behind earlier PlayNext
// entries.
func (c *Controller) PlayNext(trackIDs []string) {
	c.post(func() { c.edit(func() { c.queue.PlayNext(trackIDs) }) })
}

// Add appends trackIDs to the queue. Adding to an empty queue does not start
// playback.
func (c *Controller) Add(trackIDs []string) {
	c.post(func() { c.edit(func() { c.queue.Add(trackIDs) }) })
}

// Toggle pauses or resumes; when nothing is loaded it plays the current entry
// from where it stopped.
func (c *Controller) Toggle() {
	c.post(func() {
		if c.cur.id == 0 {
			c.start()
			return
		}
		c.setPause(!c.paused)
	})
}

// Pause pauses playback.
func (c *Controller) Pause() {
	c.post(func() {
		if c.cur.id != 0 {
			c.setPause(true)
		}
	})
}

// Resume resumes playback, or starts the current entry when nothing is loaded.
func (c *Controller) Resume() {
	c.post(func() {
		if c.cur.id == 0 {
			c.start()
			return
		}
		c.setPause(false)
	})
}

// DismissError clears the error message, as the listener has read it.
// Playback goes on as it was.
func (c *Controller) DismissError() {
	c.post(func() { c.errText = "" })
}

// Next moves to the next entry. At the end of the queue with repeat off,
// playback stops at the first entry.
func (c *Controller) Next() {
	c.post(func() {
		if c.queue.Len() == 0 {
			return
		}
		if c.queue.Advance(Manual) {
			c.stopPlayback()
			return
		}
		c.navigate()
	})
}

// Previous restarts the track when more than 10 seconds have played, and
// otherwise moves to the previous entry.
func (c *Controller) Previous() {
	c.post(func() {
		before, ok := c.queue.Current()
		if !ok {
			return
		}
		if c.position() > previousRestarts {
			c.seek(0)
			return
		}
		c.queue.Previous()
		if cur, _ := c.queue.Current(); cur.ID == before.ID {
			c.seek(0)
			return
		}
		c.navigate()
	})
}

// Seek moves to a position in the current track.
func (c *Controller) Seek(position time.Duration) {
	c.post(func() { c.seek(position) })
}

// SetVolume sets the volume, from 0 to 100.
func (c *Controller) SetVolume(volume int) {
	c.post(func() {
		c.volume = max(0, min(volume, 100))
		c.applyVolume()
	})
}

// SetMuted mutes or unmutes.
func (c *Controller) SetMuted(muted bool) {
	c.post(func() {
		c.muted = muted
		c.applyVolume()
	})
}

// SetShuffle turns shuffle on or off.
func (c *Controller) SetShuffle(on bool) {
	c.post(func() { c.edit(func() { c.queue.SetShuffle(on) }) })
}

// SetRepeat sets the repeat mode.
func (c *Controller) SetRepeat(r Repeat) {
	c.post(func() { c.edit(func() { c.queue.SetRepeat(r) }) })
}

// Jump plays the entry id.
func (c *Controller) Jump(id EntryID) {
	c.post(func() {
		if _, ok := c.queue.tracks[id]; !ok {
			return
		}
		c.queue.Jump(id)
		c.load(0, false)
	})
}

// Remove removes entries. Removing the current entry moves to the entry that
// followed it, keeping the transport state.
func (c *Controller) Remove(ids ...EntryID) {
	c.post(func() { c.edit(func() { c.queue.Remove(ids...) }) })
}

// Move moves the entry id to index to of the displayed order.
func (c *Controller) Move(id EntryID, to int) {
	c.post(func() { c.edit(func() { c.queue.Move(id, to) }) })
}

// Clear empties the queue and stops playback. The channel it returns
// closes once both are done, after which nothing of the old queue asks for
// a stream URL.
func (c *Controller) Clear() <-chan struct{} {
	done := make(chan struct{})
	c.post(func() {
		c.queue.Clear()
		c.stopPlayback()
		close(done)
	})
	return done
}

// SetOutput changes the device to play on. Playback moves to it and goes on
// where it was, in the transport state it had.
func (c *Controller) SetOutput(opts output.Options) {
	c.post(func() { c.engine.SetOutput(opts) })
}

// post queues f to run on the controller goroutine.
func (c *Controller) post(f func()) {
	c.mu.Lock()
	c.inbox = append(c.inbox, f)
	c.mu.Unlock()
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

func (c *Controller) run() {
	defer close(c.done)
	for {
		select {
		case <-c.wake:
			c.mu.Lock()
			inbox := c.inbox
			c.inbox = nil
			c.mu.Unlock()
			for _, f := range inbox {
				f()
				c.publish()
			}
		case <-c.quit:
			c.engine.Close()
			return
		}
	}
}

// edit applies a queue edit and keeps the engine's tracks in step with it.
func (c *Controller) edit(f func()) {
	before, _ := c.queue.Current()
	f()
	cur, ok := c.queue.Current()
	switch {
	case !ok:
		c.stopPlayback()
	case cur.ID != before.ID:
		c.navigate()
	default:
		c.syncSuccessor()
	}
}

// navigate follows a change of the current entry made by the listener,
// keeping the transport state: stopped stays stopped, paused loads paused.
func (c *Controller) navigate() {
	if c.cur.id == 0 {
		c.stopAt(0)
		return
	}
	c.load(0, c.paused)
}

// start loads the current entry at the stopped position and plays it.
func (c *Controller) start() {
	if c.queue.Len() == 0 {
		return
	}
	c.load(c.resume, false)
}

// position returns the current playback position.
func (c *Controller) position() time.Duration {
	return State{Anchor: c.anchor, Duration: c.duration}.PositionAt(time.Now())
}

func (c *Controller) status() Status {
	switch {
	case c.cur.id == 0:
		return Stopped
	case !c.ready:
		return Loading
	case c.paused:
		return Paused
	default:
		return Playing
	}
}

// state builds a State from the controller's fields, reusing rows.
func (c *Controller) state(rows []Row) State {
	cur, _ := c.queue.Current()
	return State{
		Status:   c.status(),
		Current:  cur,
		Rows:     rows,
		Anchor:   c.anchor,
		Duration: c.duration,
		Output:   c.output,
		Volume:   c.volume,
		Muted:    c.muted,
		Shuffle:  c.queue.Shuffle(),
		Repeat:   c.queue.Repeat(),
		Error:    c.errText,
	}
}

func stateScalarsEqual(a, b State) bool {
	return a.Status == b.Status &&
		a.Current == b.Current &&
		a.Anchor == b.Anchor &&
		a.Duration == b.Duration &&
		a.Output == b.Output &&
		a.Volume == b.Volume &&
		a.Muted == b.Muted &&
		a.Shuffle == b.Shuffle &&
		a.Repeat == b.Repeat &&
		a.Error == b.Error
}

// publish records the state and calls OnChange when it changed.
func (c *Controller) publish() {
	rowsChanged := c.queue.rowsRev != c.lastRowsRev
	queueChanged := c.queue.rev != c.lastRev
	s := c.state(c.last.Rows)
	scalarsChanged := !stateScalarsEqual(s, c.last)
	if !rowsChanged && !queueChanged && !scalarsChanged {
		return
	}
	if rowsChanged {
		s.Rows = c.queue.Rows()
		c.lastRowsRev = c.queue.rowsRev
	}
	var snap Snapshot
	if queueChanged {
		snap = c.queue.Snapshot()
		c.lastRev = c.queue.rev
	}
	c.mu.Lock()
	c.published = s
	if queueChanged {
		c.snapshot = snap
	}
	c.mu.Unlock()
	if !scalarsChanged && (!rowsChanged || slices.Equal(s.Rows, c.last.Rows)) {
		return
	}
	c.last = s
	if c.cfg.OnChange != nil {
		c.cfg.OnChange(s)
	}
}

func (c *Controller) report(due Due) {
	r := c.cfg.Reporter
	if r == nil {
		return
	}
	if due.NowPlaying {
		go r.NowPlaying(due.TrackID)
	}
	if due.Submit {
		go r.Submit(due.TrackID, due.ListenStart)
	}
}
