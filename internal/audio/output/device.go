// Package output plays interleaved stereo float32 frames on an audio device:
// the system's output, or the null device, which plays on a clock and
// stands in for it in tests and development runs.
package output

import (
	"errors"
	"sync"
)

// A Device is an open audio output that takes interleaved stereo frames at
// Rate. Position may be called from any goroutine; the other methods are
// called from one goroutine at a time. Pause, Flush and Close may block for
// the few tens of milliseconds a fade takes.
type Device interface {
	// Rate is the rate the device plays at, in frames per second.
	Rate() int
	// Write queues frames, p holding whole ones, and blocks while the device
	// holds its fill (about 250 ms). Playback starts when it first holds its
	// fill, or at Drain. While paused, a Write that finds the device full
	// waits for Resume, so the caller writes nothing while it has paused.
	Write(p []float32) error
	// Drain lets what was written play to its end without waiting for more.
	// It does not block, and a device may start the last frames only at a
	// later call, so the caller keeps reading Position until it reaches the
	// frames written.
	Drain()
	// Position is how many of the frames written since Open, or since the
	// last Flush, have been heard. It never counts silence: it stops at the
	// frames written.
	//
	// After Drain, once Position has reached the frames written, the run is
	// over, and the next Write starts a new run from silence. A run also
	// ends when the writer was late and the device ran dry; nothing written
	// is lost or repeated either way, and Position stays exact across runs.
	Position() int64
	// Pause stops the sound at once and keeps what is queued. A device may
	// fade the sound out and in again around the pause, and skip the few
	// milliseconds it rendered silent in between, counted as heard.
	Pause()
	// Resume goes on from the frame where Pause stopped.
	Resume()
	// Flush discards what was written and not yet heard. The sound stops
	// without a click, and Position starts again from zero.
	Flush()
	// SetVolume sets the gain, 0 to 1, over a short ramp. It acts on what is
	// already queued. At 1 samples pass unchanged.
	SetVolume(gain float64)
	// Reopen prepares the device for audio at rate as Close and Open would,
	// but on the same device and without putting its sample rate back in
	// between. It discards what was written and not yet heard, so it comes
	// after Drain, once Position has reached the frames written. Position
	// then starts again from zero, Rate may have changed, and the volume
	// set last still applies. An error leaves the device failed.
	Reopen(rate int) error
	// Events reports that the device was lost or that its rate or the
	// default route changed. The channel is never closed.
	Events() <-chan Event
	// Close stops the sound and releases the device. Write returns
	// ErrClosed after it.
	Close()
}

// Options selects the device to open.
type Options struct {
	// Device is a device's UID, "" for the system default output, or Null
	// for the null device.
	Device string
	// MatchRate sets the device's sample rate to the rate asked for.
	MatchRate bool
}

// Null is the Options.Device of the null device, which plays on the real
// clock at the rate asked for and keeps nothing it plays.
const Null = "null"

// An Event is something that happened to an open device. The device stays
// open; its user closes it.
type Event int

const (
	// Lost means the device is gone or failed, and Write fails from now on.
	Lost Event = iota + 1
	// Changed means the device plays on but no longer as opened: its rate
	// changed, or the system default output moved to another device while
	// this one plays the default. Opening again plays on the device now
	// chosen at its rate.
	Changed
)

func (e Event) String() string {
	switch e {
	case Lost:
		return "lost"
	case Changed:
		return "changed"
	}
	return "unknown"
}

// Info describes an output device to choose from.
type Info struct {
	UID  string // what Options.Device takes
	Name string
}

// ErrClosed is what Write returns once the device is closed.
var ErrClosed = errors.New("output: the device is closed")

// Channels is the number of channels every device plays: frames are
// interleaved left and right samples.
const Channels = 2

// fillMillis is how much a device holds ahead of what is heard.
const fillMillis = 250

// Open opens the output for audio at rate. The device plays at Rate(), which
// differs from rate when the device does not take it or is not to be changed.
func Open(opts Options, rate int) (Device, error) {
	if opts.Device == Null {
		return newNull(opts, rate, rate, true), nil
	}
	return openSystem(opts, rate)
}

// Devices lists the system's outputs to choose from.
func Devices() ([]Info, error) {
	return systemDevices()
}

// eventSender delivers a device's events through a channel of one. Loss is
// final and stronger than a change: Lost takes the place of a Changed not
// yet received, and nothing is sent after it. Unplugging headphones changes
// the default output and kills the device at nearly the same moment, and the
// listener must hear that the device went, not that it should reopen on the
// speakers.
//
// A system device hears of changes through listeners it registers again at
// Reopen, and a listener still running from the registration before must
// not report on the new one.
type eventSender struct {
	mu   sync.Mutex
	ch   chan Event
	lost bool
	from uintptr // the registration sendFrom delivers for
}

func newEventSender() *eventSender {
	return &eventSender{ch: make(chan Event, 1)}
}

// listen makes sendFrom deliver only for registration from now on, and
// drops a change not yet received, which was about the registration before.
func (s *eventSender) listen(registration uintptr) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.from = registration
	if !s.lost {
		select {
		case <-s.ch:
		default:
		}
	}
}

// sendFrom sends e if it comes from the registration listened to.
func (s *eventSender) sendFrom(registration uintptr, e Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if registration == s.from {
		s.sendLocked(e)
	}
}

func (s *eventSender) send(e Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sendLocked(e)
}

func (s *eventSender) sendLocked(e Event) {
	if s.lost {
		return
	}
	if e == Lost {
		s.lost = true
		select {
		case <-s.ch:
		default:
		}
	}
	select {
	case s.ch <- e:
	default:
	}
}
