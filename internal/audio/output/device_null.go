package output

import (
	"errors"
	"sync"
	"time"
)

// A NullDevice plays on a clock and sends the sound nowhere. Open gives one
// on the real clock for Options.Device Null; NewNull gives one for tests,
// whose clock runs only when the test calls Play and which keeps what it
// plays. It keeps every promise of a Device, so that tests of what drives a
// device mean something.
type NullDevice struct {
	opts   Options
	follow bool // plays at each rate asked
	keep   bool // record what plays, for Heard
	events *eventSender
	stop   chan struct{} // ends the real clock

	mu       sync.Mutex
	cond     sync.Cond // signalled when frames play or the state changes
	asked    int
	rate     int
	fill     int // frames held before playback starts
	rates    []RateAt
	queue    []float32 // written and not yet heard
	heard    []float32
	pos      int64
	started  bool      // the run plays
	began    time.Time // when it last started or resumed, for the real clock
	clocked  int64     // frames the real clock has played since
	drained  bool
	paused   bool
	closed   bool
	gain     float32
	writeErr error
}

// errLost is what a null device's Write returns once it was sent Lost.
var errLost = errors.New("output: the device is gone")

// tick is how often the real clock plays.
const tick = 5 * time.Millisecond

// NewNull returns a null device for tests, opened with opts for audio at
// asked and playing at rate. Its clock stands still until Play. Made with
// asked equal to rate, it plays at every rate asked, as a device whose rate
// is matched to the audio; otherwise it keeps rate through Reopen, as a
// device that does not take the audio's rate.
func NewNull(opts Options, asked, rate int) *NullDevice {
	return newNull(opts, asked, rate, false)
}

func newNull(opts Options, asked, rate int, realClock bool) *NullDevice {
	n := &NullDevice{
		opts:   opts,
		follow: asked == rate,
		keep:   !realClock,
		asked:  asked,
		rate:   rate,
		fill:   rate * fillMillis / 1000,
		rates:  []RateAt{{0, rate}},
		events: newEventSender(),
		gain:   1,
	}
	n.cond.L = &n.mu
	if realClock {
		n.stop = make(chan struct{})
		go n.run()
	}
	return n
}

// run plays on the real clock until Close: at each tick, what the time
// since the run last started or resumed says is due. The time is read with
// time.Now, not taken from the ticker, whose values can step back a few
// milliseconds under load: Go stamps a tick it delivers late with the time
// it was due, from a clock reading that may be older than the one before.
func (n *NullDevice) run() {
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		select {
		case <-n.stop:
			return
		case <-t.C:
			n.mu.Lock()
			if n.started && !n.paused {
				due := int64(time.Since(n.began).Seconds()*float64(n.rate)) - n.clocked
				n.clocked += due
				n.play(int(due))
			}
			n.mu.Unlock()
		}
	}
}

// Play advances the device's clock by frames at its rate and returns how
// many frames were heard meanwhile: none for frames of zero or fewer, and
// none while it is paused, has not started or has nothing queued. A run
// whose frames all play is over.
func (n *NullDevice) Play(frames int) int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.play(frames)
}

func (n *NullDevice) play(frames int) int {
	if frames <= 0 || !n.started || n.paused || n.closed {
		return 0
	}
	k := min(frames, len(n.queue)/Channels)
	if n.keep {
		for _, s := range n.queue[:k*Channels] {
			n.heard = append(n.heard, s*n.gain)
		}
	}
	n.queue = n.queue[k*Channels:]
	n.pos += int64(k)
	if len(n.queue) == 0 {
		n.started, n.drained = false, false
	}
	n.cond.Broadcast()
	return k
}

// Heard returns a copy of every frame the device played since NewNull, its
// gain applied, without the silence between runs.
func (n *NullDevice) Heard() []float32 {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]float32(nil), n.heard...)
}

// Queued returns how many frames were written and not yet heard.
func (n *NullDevice) Queued() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return len(n.queue) / Channels
}

// Options returns the options the device was opened with.
func (n *NullDevice) Options() Options { return n.opts }

// Asked returns the rate the device was opened or reopened for last, which
// Rate may differ from.
func (n *NullDevice) Asked() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.asked
}

// A RateAt says that from frame Frame of Heard on, the device played at
// Rate.
type RateAt struct{ Frame, Rate int }

// Rates returns the rates the device played at, one for Open and one for
// each Reopen.
func (n *NullDevice) Rates() []RateAt {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]RateAt(nil), n.rates...)
}

// Gain returns the gain SetVolume set last.
func (n *NullDevice) Gain() float64 {
	n.mu.Lock()
	defer n.mu.Unlock()
	return float64(n.gain)
}

// Paused reports whether the device is paused.
func (n *NullDevice) Paused() bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.paused
}

// Closed reports whether the device was closed.
func (n *NullDevice) Closed() bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.closed
}

// Send reports e on Events, as a device does when it is lost or changes.
// After Lost, Write and Reopen fail, as on a device that is gone.
func (n *NullDevice) Send(e Event) {
	if e == Lost {
		n.mu.Lock()
		n.writeErr = errLost
		n.cond.Broadcast()
		n.mu.Unlock()
	}
	n.events.send(e)
}

// FailWrites makes every Write from now on return err, or none when err is
// nil, as a device does once it is gone.
func (n *NullDevice) FailWrites(err error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.writeErr = err
	n.cond.Broadcast()
}

func (n *NullDevice) Rate() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.rate
}

func (n *NullDevice) Events() <-chan Event { return n.events.ch }

func (n *NullDevice) Write(p []float32) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	for {
		if n.closed {
			return ErrClosed
		}
		if n.writeErr != nil {
			return n.writeErr
		}
		room := (n.fill - len(n.queue)/Channels) * Channels
		k := min(room, len(p))
		n.queue = append(n.queue, p[:k]...)
		p = p[k:]
		if !n.paused && len(n.queue)/Channels >= n.fill {
			n.start()
		}
		if len(p) == 0 {
			return nil
		}
		n.cond.Wait()
	}
}

func (n *NullDevice) Drain() {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.drained = true
	if !n.paused && len(n.queue) > 0 {
		n.start()
	}
}

// start starts the run if it is not playing yet.
func (n *NullDevice) start() {
	if !n.started {
		n.started = true
		n.began, n.clocked = time.Now(), 0
	}
}

func (n *NullDevice) Position() int64 {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.pos
}

func (n *NullDevice) Pause() {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.paused = true
}

func (n *NullDevice) Resume() {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.paused {
		n.paused = false
		n.began, n.clocked = time.Now(), 0
	}
	if len(n.queue) > 0 && (n.drained || len(n.queue)/Channels >= n.fill) {
		n.start()
	}
	n.cond.Broadcast()
}

func (n *NullDevice) Flush() {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.queue = n.queue[:0]
	n.pos = 0
	n.started, n.drained = false, false
	n.cond.Broadcast()
}

// Reopen keeps the gain and what was heard. It fails as Write does.
func (n *NullDevice) Reopen(rate int) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed {
		return ErrClosed
	}
	if n.writeErr != nil {
		return n.writeErr
	}
	n.asked = rate
	if n.follow {
		n.rate = rate
		n.fill = rate * fillMillis / 1000
	}
	n.rates = append(n.rates, RateAt{len(n.heard) / Channels, n.rate})
	n.queue = n.queue[:0]
	n.pos = 0
	n.started, n.drained, n.paused = false, false, false
	n.cond.Broadcast()
	return nil
}

// SetVolume applies gain at once, without a ramp.
func (n *NullDevice) SetVolume(gain float64) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.gain = float32(min(max(gain, 0), 1))
}

func (n *NullDevice) Close() {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed {
		return
	}
	n.closed = true
	if n.stop != nil {
		close(n.stop)
	}
	n.cond.Broadcast()
}
