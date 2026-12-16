package output

import (
	"errors"
	"slices"
	"sync"
	"testing"
	"time"
)

// The null device is the reference for what every device promises; these
// tests state it.

const testRate = 1000 // the null device holds 250 frames at it

// frames returns n frames whose samples count up from first.
func frames(first, n int) []float32 {
	p := make([]float32, 2*n)
	for i := range p {
		p[i] = float32(2*first + i)
	}
	return p
}

// write writes p to n, failing the test on an error.
func write(t *testing.T, n *NullDevice, p []float32) {
	t.Helper()
	if err := n.Write(p); err != nil {
		t.Fatal(err)
	}
}

func newTestNull(t *testing.T) *NullDevice {
	t.Helper()
	n := NewNull(Options{Device: "test"}, 44100, testRate)
	t.Cleanup(n.Close)
	return n
}

func TestNullStartsWhenFull(t *testing.T) {
	n := newTestNull(t)
	write(t, n, frames(0, 249))
	if got := n.Play(100); got != 0 {
		t.Fatalf("played %d frames before the device held its fill", got)
	}
	write(t, n, frames(249, 1))
	if got := n.Play(100); got != 100 {
		t.Fatalf("played %d frames once full, want 100", got)
	}
	if p := n.Position(); p != 100 {
		t.Fatalf("Position() = %d, want 100", p)
	}
}

func TestNullDrainPlaysToTheEnd(t *testing.T) {
	n := newTestNull(t)
	write(t, n, frames(0, 40))
	n.Drain()
	if got := n.Play(-1); got != 0 || n.Queued() != 40 {
		t.Fatalf("Play(-1) played %d frames, left %d queued, want none and 40", got, n.Queued())
	}
	if got := n.Play(100); got != 40 {
		t.Fatalf("played %d frames after Drain, want 40", got)
	}
	if p := n.Position(); p != 40 {
		t.Fatalf("Position() = %d, want 40", p)
	}
	// The run is over: the next starts from silence and waits for its fill.
	write(t, n, frames(40, 10))
	if got := n.Play(100); got != 0 {
		t.Fatalf("a new run played %d frames before its fill or Drain", got)
	}
	n.Drain()
	n.Play(100)
	if !slices.Equal(n.Heard(), frames(0, 50)) {
		t.Fatal("heard something other than what was written")
	}
}

func TestNullWriteBlocksWhileFull(t *testing.T) {
	n := newTestNull(t)
	done := make(chan error)
	go func() { done <- n.Write(frames(0, 400)) }()
	for n.Queued() < 250 {
		time.Sleep(time.Millisecond)
	}
	select {
	case err := <-done:
		t.Fatalf("Write returned %v before the device had room", err)
	case <-time.After(5 * time.Millisecond):
	}
	n.Play(150)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if q := n.Queued(); q != 250 {
		t.Fatalf("Queued() = %d, want 250", q)
	}
}

func TestNullLateWriterLosesNothing(t *testing.T) {
	n := newTestNull(t)
	write(t, n, frames(0, 250))
	// The writer is late: the device runs dry and plays silence.
	if got := n.Play(400); got != 250 {
		t.Fatalf("played %d frames, want 250", got)
	}
	write(t, n, frames(250, 100))
	if got := n.Play(50); got != 0 {
		t.Fatalf("played %d frames of a run that has not started", got)
	}
	write(t, n, frames(350, 150))
	n.Play(1000)
	if p := n.Position(); p != 500 {
		t.Fatalf("Position() = %d, want 500", p)
	}
	if !slices.Equal(n.Heard(), frames(0, 500)) {
		t.Fatal("heard something other than what was written")
	}
}

func TestNullPauseKeepsTheQueue(t *testing.T) {
	n := newTestNull(t)
	write(t, n, frames(0, 250))
	n.Play(100)
	n.Pause()
	if got := n.Play(100); got != 0 {
		t.Fatalf("played %d frames while paused", got)
	}
	if p := n.Position(); p != 100 {
		t.Fatalf("Position() = %d while paused, want 100", p)
	}
	n.Resume()
	n.Play(1000)
	if !slices.Equal(n.Heard(), frames(0, 250)) {
		t.Fatal("pause lost or repeated frames")
	}
}

func TestNullPausedBeforeStart(t *testing.T) {
	n := newTestNull(t)
	n.Pause()
	write(t, n, frames(0, 250))
	if got := n.Play(100); got != 0 {
		t.Fatalf("played %d frames while paused", got)
	}
	n.Resume()
	if got := n.Play(100); got != 100 {
		t.Fatalf("played %d frames after Resume, want 100", got)
	}
}

func TestNullFlushDiscardsWhatWasNotHeard(t *testing.T) {
	n := newTestNull(t)
	write(t, n, frames(0, 250))
	n.Play(100)
	n.Flush()
	if p := n.Position(); p != 0 {
		t.Fatalf("Position() = %d after Flush, want 0", p)
	}
	if got := n.Play(100); got != 0 {
		t.Fatalf("played %d flushed frames", got)
	}
	write(t, n, frames(1000, 60))
	n.Drain()
	n.Play(1000)
	if p := n.Position(); p != 60 {
		t.Fatalf("Position() = %d, want 60", p)
	}
	if want := append(frames(0, 100), frames(1000, 60)...); !slices.Equal(n.Heard(), want) {
		t.Fatal("heard flushed frames, or not the run after the flush from its first frame")
	}
}

func TestNullVolumeActsOnTheQueue(t *testing.T) {
	n := newTestNull(t)
	write(t, n, frames(0, 250))
	n.Play(100)
	n.SetVolume(0.5)
	n.Play(100)
	n.SetVolume(1)
	n.Play(100)
	want := frames(0, 250)
	for i := 200; i < 400; i++ {
		want[i] *= 0.5
	}
	if !slices.Equal(n.Heard(), want) {
		t.Fatal("the gain did not apply to the queued frames alone")
	}
}

func TestNullCloseAndFailures(t *testing.T) {
	n := newTestNull(t)
	broken := errors.New("gone")
	n.FailWrites(broken)
	if err := n.Write(frames(0, 1)); !errors.Is(err, broken) {
		t.Fatalf("Write() = %v, want the injected error", err)
	}
	n.FailWrites(nil)

	done := make(chan error)
	go func() { done <- n.Write(frames(0, 300)) }()
	for n.Queued() < 250 {
		time.Sleep(time.Millisecond)
	}
	n.Close()
	if err := <-done; !errors.Is(err, ErrClosed) {
		t.Fatalf("a blocked Write returned %v at Close, want ErrClosed", err)
	}
	if err := n.Write(frames(0, 1)); !errors.Is(err, ErrClosed) {
		t.Fatalf("Write() = %v after Close, want ErrClosed", err)
	}
}

func TestNullOpenPlaysOnTheRealClock(t *testing.T) {
	d, err := Open(Options{Device: Null}, 48000)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if d.Rate() != 48000 {
		t.Fatalf("Rate() = %d, want 48000", d.Rate())
	}
	if err := d.Write(make([]float32, 2*480)); err != nil {
		t.Fatal(err)
	}
	d.Drain()
	deadline := time.Now().Add(time.Second)
	for d.Position() < 480 {
		if time.Now().After(deadline) {
			t.Fatalf("Position() = %d after a second, want 480", d.Position())
		}
		time.Sleep(time.Millisecond)
	}
}

func TestNullReopenFollowsTheRateAsked(t *testing.T) {
	n := NewNull(Options{MatchRate: true}, testRate, testRate)
	defer n.Close()
	n.SetVolume(0.5)
	write(t, n, frames(0, 100))
	n.Drain()
	n.Play(100)
	write(t, n, frames(100, 10)) // not heard: Reopen discards it
	if err := n.Reopen(2 * testRate); err != nil {
		t.Fatal(err)
	}
	if n.Rate() != 2*testRate || n.Asked() != 2*testRate {
		t.Fatalf("Rate() = %d, Asked() = %d after Reopen(%d)", n.Rate(), n.Asked(), 2*testRate)
	}
	if p, q := n.Position(), n.Queued(); p != 0 || q != 0 {
		t.Fatalf("Position() = %d, Queued() = %d after Reopen, want 0 and 0", p, q)
	}
	// The fill follows the rate: 250 ms is 500 frames now.
	write(t, n, frames(1000, 499))
	if got := n.Play(100); got != 0 {
		t.Fatalf("played %d frames before the fill at the new rate", got)
	}
	write(t, n, frames(1499, 1))
	n.Play(500)
	want := append(frames(0, 100), frames(1000, 500)...)
	for i := range want {
		want[i] *= 0.5
	}
	if !slices.Equal(n.Heard(), want) {
		t.Fatal("Heard() is not what played before and after Reopen, at the gain set before")
	}
	if got := n.Rates(); !slices.Equal(got, []RateAt{{0, testRate}, {100, 2 * testRate}}) {
		t.Fatalf("Rates() = %v", got)
	}
}

func TestNullReopenKeepsAFixedRate(t *testing.T) {
	n := NewNull(Options{}, 44100, testRate)
	defer n.Close()
	if err := n.Reopen(96000); err != nil {
		t.Fatal(err)
	}
	if n.Rate() != testRate || n.Asked() != 96000 {
		t.Fatalf("Rate() = %d, Asked() = %d, want %d and 96000", n.Rate(), n.Asked(), testRate)
	}
	broken := errors.New("gone")
	n.FailWrites(broken)
	if err := n.Reopen(44100); !errors.Is(err, broken) {
		t.Fatalf("Reopen() = %v on a failed device, want its error", err)
	}
	n.Close()
	if err := n.Reopen(44100); !errors.Is(err, ErrClosed) {
		t.Fatalf("Reopen() = %v after Close, want ErrClosed", err)
	}
}

func TestNullLostFailsWrites(t *testing.T) {
	n := newTestNull(t)
	done := make(chan error)
	go func() { done <- n.Write(frames(0, 300)) }()
	for n.Queued() < 250 {
		time.Sleep(time.Millisecond)
	}
	n.Send(Changed)
	n.Send(Lost)
	if err := <-done; err == nil {
		t.Fatal("a blocked Write returned nil once the device was lost")
	}
	if err := n.Write(frames(0, 1)); err == nil {
		t.Fatal("Write succeeded on a lost device")
	}
	if err := n.Reopen(testRate); err == nil {
		t.Fatal("Reopen succeeded on a lost device")
	}
	if ev := <-n.Events(); ev != Lost {
		t.Fatalf("event %v, want lost in place of the change", ev)
	}
}

// The real clock keeps time while the device pauses, flushes, runs dry and
// changes rate under it, and never plays a frame before it is due. Many
// devices play at once: their tickers fire together, and the runtime then
// stamps some ticks later than the ones that follow.
func TestNullRealClockAcrossChanges(t *testing.T) {
	var wg sync.WaitGroup
	for range 64 {
		wg.Go(func() {
			d, err := Open(Options{Device: Null}, 48000)
			if err != nil {
				t.Error(err)
				return
			}
			defer d.Close()
			rates := []int{48000, 44100, 96000, 8000}
			end := time.Now().Add(time.Second)
			for i := 0; time.Now().Before(end); i++ {
				if err := d.Write(make([]float32, d.Rate()/100*Channels)); err != nil {
					t.Error(err)
					return
				}
				switch i % 6 {
				case 0:
					d.Drain()
				case 1:
					d.Pause()
					d.Resume()
				case 2:
					d.Flush()
				case 3:
					if err := d.Reopen(rates[i%len(rates)]); err != nil {
						t.Error(err)
						return
					}
				case 4:
					d.Drain()
					time.Sleep(tick) // runs dry
				}
			}
			// Played from a fresh start, a run takes as long as its frames
			// last.
			if err := d.Reopen(48000); err != nil {
				t.Error(err)
				return
			}
			start := time.Now()
			if err := d.Write(make([]float32, 4800*Channels)); err != nil {
				t.Error(err)
				return
			}
			d.Drain()
			for d.Position() < 4800 {
				time.Sleep(time.Millisecond)
			}
			if took := time.Since(start); took < 100*time.Millisecond {
				t.Errorf("100 ms of frames played in %v", took)
			}
		})
	}
	wg.Wait()
}
