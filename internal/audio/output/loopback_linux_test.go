//go:build loopback && linux

package output

import (
	"fmt"
	"math"
	"os"
	"testing"
	"time"

	"github.com/ebitengine/purego"
)

// openSink opens the device for audio at rate on a null sink of its own,
// and starts capturing the sink.
func openSink(t *testing.T, rate int) (*paDevice, *capture) {
	t.Helper()
	sink := testSink(t, rate)
	c := startCapture(t, sink, rate)
	dev, err := openSystem(Options{}, rate)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(dev.Close)
	return dev.(*paDevice), c
}

func TestLoopbackBitExact(t *testing.T) {
	for _, rate := range []int{44100, 48000, 96000, 192000} {
		t.Run(fmt.Sprint(rate), func(t *testing.T) {
			d, c := openSink(t, rate)
			src := pattern(rate*3/2, uint32(rate))
			var written int64
			play(t, d, src, &written)
			finish(t, d, written)
			d.Close()
			if ss := checkWhole(t, src, c.stop()); len(ss) != 1 {
				t.Errorf("played in %d stretches, want 1", len(ss))
			}
		})
	}
}

func TestLoopbackUnderrun(t *testing.T) {
	const rate = 48000
	tests := []struct {
		name      string
		announced bool
		gap       time.Duration
		first     int  // frames written before the gap
		last      bool // the writer drains after the gap and writes no more
	}{
		{"announced", true, 100 * time.Millisecond, 24000, false},
		{"late", false, 400 * time.Millisecond, 24000, false},
		// About as long as the stream holds: it runs dry about as the
		// writer comes back.
		{"late by 230 ms", false, 230 * time.Millisecond, 24000, false},
		{"late by 245 ms", false, 245 * time.Millisecond, 24000, false},
		{"late by 260 ms", false, 260 * time.Millisecond, 24000, false},
		// Frames short of a quantum left at the gap.
		{"announced after 24001", true, 100 * time.Millisecond, 24001, false},
		{"late after 24001", false, 400 * time.Millisecond, 24001, false},
		{"announced after 24479", true, 100 * time.Millisecond, 24479, false},
		{"late after 24479", false, 400 * time.Millisecond, 24479, false},
		{"announced after 12001", true, 100 * time.Millisecond, 12001, false},
		// Drain finds the run over, or ending.
		{"drained late after 24001", false, 400 * time.Millisecond, 24001, true},
		{"drained late by 240 ms after 24001", false, 240 * time.Millisecond, 24001, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, c := openSink(t, rate)
			src := pattern(rate, 31)
			var written int64
			play(t, d, src[:tt.first*Channels], &written)
			if tt.announced {
				finish(t, d, written)
			}
			time.Sleep(tt.gap)
			if p := d.Position(); p > written {
				t.Fatalf("Position() = %d after %d frames written", p, written)
			}
			if tt.last {
				src = src[:tt.first*Channels]
			} else if tt.announced {
				// The next run's first frame is not heard before it plays.
				if err := d.Write(src[tt.first*Channels : (tt.first+1)*Channels]); err != nil {
					t.Fatal(err)
				}
				if p := d.Position(); p != written {
					t.Errorf("Position() = %d once the next run's first frame is written, want %d", p, written)
				}
				written++
			}
			play(t, d, src[written*Channels:], &written)
			finish(t, d, written)
			d.Close()
			checkWhole(t, src, c.stop())
		})
	}
}

// A drain whose writer comes back before it ended: the new run waits for it.
func TestLoopbackWriteWhileDraining(t *testing.T) {
	const rate = 48000
	d, c := openSink(t, rate)
	src := pattern(rate, 33)
	var written int64
	play(t, d, src[:rate/2*Channels], &written)
	d.Drain()
	time.Sleep(20 * time.Millisecond)
	play(t, d, src[rate/2*Channels:], &written)
	finish(t, d, written)
	d.Close()
	checkWhole(t, src, c.stop())
}

func TestLoopbackPause(t *testing.T) {
	for _, rate := range []int{44100, 192000} {
		t.Run(fmt.Sprint(rate), func(t *testing.T) {
			d, c := openSink(t, rate)
			src := pattern(rate*3/2, 37)
			var written int64
			play(t, d, src[:rate*Channels*6/10], &written)
			before := d.Position()
			start := time.Now()
			d.Pause()
			took := time.Since(start)
			paused := d.Position()
			if paused < before {
				t.Errorf("Position() went back from %d to %d at Pause", before, paused)
			}
			time.Sleep(100 * time.Millisecond)
			if p := d.Position(); p != paused {
				t.Errorf("Position() moved from %d to %d while paused", paused, p)
			}
			d.Resume()
			play(t, d, src[rate*Channels*6/10:], &written)
			finish(t, d, written)
			d.Close()
			got := c.stop()
			lost, repeated, unplaced := heardOnce(src, got)
			// The fades' last and first frames are silent.
			if repeated > 0 || unplaced > 0 || lost > 2 {
				ss, _ := spans(locate(src, got))
				t.Errorf("lost %d frames, repeated %d, could not place %d; paused at %d, stretches %v", lost, repeated, unplaced, paused, ss)
			}
			checkFades(t, src, got, rate)
			t.Logf("Pause took %v; lost %d frames", took, lost)
		})
	}
}

func TestLoopbackFlush(t *testing.T) {
	const rate = 48000
	d, c := openSink(t, rate)
	a, b := pattern(rate, 41), pattern(rate/2, 43)
	var written int64
	play(t, d, a[:rate/2*Channels], &written)
	for d.Position() < rate/4 {
		time.Sleep(time.Millisecond)
	}
	start := time.Now()
	d.Flush()
	took := time.Since(start)
	if p := d.Position(); p != 0 {
		t.Fatalf("Position() = %d after Flush", p)
	}
	written = 0
	play(t, d, b, &written)
	finish(t, d, written)
	d.Close()
	got := c.stop()

	// a plays from its start, then fades: the last frames of a heard
	// before the silence are at a small fraction of their level.
	at := locate(a, got)
	ss, _ := spans(at)
	if len(ss) != 1 || ss[0].from != 0 {
		t.Fatalf("a played in %v, want one stretch from its start", ss)
	}
	end := ss[0].at + ss[0].n
	for end < len(at) && (got[2*end] != 0 || got[2*end+1] != 0) {
		end++
	}
	peak := 0.0
	for i := end - 24; i < end; i++ {
		peak = max(peak, math.Abs(float64(got[2*i])), math.Abs(float64(got[2*i+1])))
	}
	if peak > 0.05 {
		t.Errorf("a stops at a level of %.2f, want a fade to silence", peak)
	}
	checkFades(t, a, got[:2*end], rate)
	// b plays whole, from its first frame.
	checkWhole(t, b, got[2*end:])
	t.Logf("Flush took %v", took)
}

// A seek while paused: the stream is flushed silently and plays the new
// frames whole, from the first, when resumed.
func TestLoopbackFlushWhilePaused(t *testing.T) {
	const rate = 48000
	d, c := openSink(t, rate)
	a, b := pattern(rate/2, 73), pattern(rate/2, 79)
	var written int64
	play(t, d, a, &written)
	d.Pause()
	d.Flush()
	d.SetVolume(0.5)
	d.SetVolume(1)
	written = 0
	play(t, d, b[:rate/10*Channels], &written)
	time.Sleep(100 * time.Millisecond)
	if p := d.Position(); p != 0 {
		t.Errorf("Position() = %d while paused after Flush, want 0", p)
	}
	d.Resume()
	play(t, d, b[rate/10*Channels:], &written)
	finish(t, d, written)
	d.Close()
	got := c.stop()
	ss, _ := spans(locate(a, got))
	if len(ss) != 1 || ss[0].from != 0 {
		t.Fatalf("a played in %v, want one stretch from its start", ss)
	}
	checkFades(t, a, got, rate)
	end := ss[0].at + ss[0].n
	for end < len(got)/Channels && (got[2*end] != 0 || got[2*end+1] != 0) {
		end++
	}
	checkWhole(t, b, got[2*end:])
}

// A Write while paused fills the stream and waits for Resume; a Drain
// while paused waits for it too.
func TestLoopbackWriteWhilePaused(t *testing.T) {
	const rate = 48000
	d, c := openSink(t, rate)
	src := pattern(rate, 83)
	d.Pause()
	wrote := make(chan error)
	go func() { wrote <- d.Write(src[:rate/2*Channels]) }()
	time.Sleep(300 * time.Millisecond)
	select {
	case err := <-wrote:
		t.Fatalf("Write returned %v while paused with more than the fill to write", err)
	default:
	}
	if p := d.Position(); p != 0 {
		t.Errorf("Position() = %d while paused, want 0", p)
	}
	d.Resume()
	if err := <-wrote; err != nil {
		t.Fatal(err)
	}
	written := int64(rate / 2)
	play(t, d, src[rate/2*Channels:rate*6/10*Channels], &written)
	d.Pause()
	d.Drain()
	time.Sleep(100 * time.Millisecond)
	paused := d.Position()
	time.Sleep(100 * time.Millisecond)
	if p := d.Position(); p != paused || p >= written {
		t.Errorf("Position() = %d, then %d, while paused and drained, with %d written", paused, p, written)
	}
	d.Resume()
	finish(t, d, written)
	d.Close()
	lost, repeated, unplaced := heardOnce(src[:written*Channels], c.stop())
	if lost > 2 || repeated > 0 || unplaced > 0 {
		t.Errorf("lost %d frames, repeated %d, could not place %d", lost, repeated, unplaced)
	}
}

// What the stream holds plays without waiting for more: after Resume, and
// when a late writer's last frames come. PulseAudio prebuffers again at
// every uncork and every run dry.
func TestLoopbackPlaysWithoutMore(t *testing.T) {
	const rate = 48000
	t.Run("resume", func(t *testing.T) {
		d, _ := openSink(t, rate)
		src := pattern(rate/2, 97)
		var written int64
		play(t, d, src, &written)
		for d.Position() < rate/10 {
			time.Sleep(time.Millisecond)
		}
		d.Pause()
		paused := d.Position()
		d.Resume()
		time.Sleep(150 * time.Millisecond)
		if p := d.Position(); p < paused+rate/20 {
			t.Errorf("Position() = %d 150 ms after Resume, paused at %d: what the stream holds waits", p, paused)
		}
	})
	t.Run("late writer", func(t *testing.T) {
		d, _ := openSink(t, rate)
		src := pattern(rate, 101)
		var written int64
		play(t, d, src[:rate/2*Channels], &written)
		time.Sleep(700 * time.Millisecond)
		play(t, d, src[rate/2*Channels:(rate/2+rate/20)*Channels], &written)
		time.Sleep(300 * time.Millisecond)
		// PipeWire holds back what is short of a quantum.
		if p := d.Position(); p < written-d.minReq {
			t.Errorf("Position() = %d 300 ms after the late frames, with %d written: they wait", p, written)
		}
	})
}

// A stream written exactly full plays without another call.
func TestLoopbackStartsWhenFull(t *testing.T) {
	const rate = 48000
	d, c := openSink(t, rate)
	d.lock()
	n := int(paStreamWritableSize(d.s)) / frameBytes
	d.unlock()
	src := pattern(n, 103)
	if err := d.Write(src); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if p := d.Position(); p == 0 {
		t.Errorf("Position() = 0 200 ms after %d frames filled the stream", n)
	}
	finish(t, d, int64(n))
	d.Close()
	checkWhole(t, src, c.stop())
}

// Pause after Drain, in the last 200 ms: the sound stops after the fade and
// stays stopped, Position holds, and Resume plays the rest to its end with
// no other call.
func TestLoopbackPauseWhileDraining(t *testing.T) {
	const rate = 48000
	d, c := openSink(t, rate)
	src := pattern(rate, 107)
	var written int64
	play(t, d, src, &written)
	d.Drain()
	for d.Position() < written-rate*15/100 {
		time.Sleep(time.Millisecond)
	}
	d.Pause()
	paused := d.Position()
	time.Sleep(300 * time.Millisecond)
	if p := d.Position(); p != paused {
		t.Errorf("Position() moved from %d to %d while paused", paused, p)
	}
	d.Resume()
	deadline := time.Now().Add(3 * time.Second)
	for p := d.Position(); p < written; p = d.Position() {
		if time.Now().After(deadline) {
			t.Fatalf("Position() = %d after Resume, want %d", p, written)
		}
		time.Sleep(time.Millisecond)
	}
	d.Close()
	got := c.stop()
	lost, repeated, unplaced := heardOnce(src, got)
	if lost > 2 || repeated > 0 || unplaced > 0 {
		t.Errorf("lost %d frames, repeated %d, could not place %d", lost, repeated, unplaced)
	}
	// The longest silence inside the sound is the pause.
	first, last := -1, -1
	for i := range len(got) / Channels {
		if got[2*i] != 0 || got[2*i+1] != 0 {
			if first < 0 {
				first = i
			}
			last = i
		}
	}
	longest := 0
	for i, run := first, 0; i <= last; i++ {
		if got[2*i] == 0 && got[2*i+1] == 0 {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	if longest < rate/4 {
		t.Errorf("the longest silence in the sound is %d frames, want the pause of 300 ms", longest)
	}
}

func TestLoopbackVolume(t *testing.T) {
	const rate = 48000
	d, c := openSink(t, rate)
	src := pattern(rate*2, 47)
	var written int64
	play(t, d, src[:rate*Channels], &written)
	setAt := d.Position()
	d.SetVolume(0.5)
	play(t, d, src[rate*Channels:rate*3/2*Channels], &written)
	backAt := d.Position()
	d.SetVolume(1)
	play(t, d, src[rate*3/2*Channels:], &written)
	finish(t, d, written)
	d.Close()
	got := c.stop()

	ss, _ := spans(locate(src, got))
	if len(ss) != 2 || ss[0].from != 0 {
		t.Fatalf("played at full level in %v, want two stretches, the first from the start", ss)
	}
	// Between the stretches every frame plays once, scaled.
	gap := ss[1].from - (ss[0].from + ss[0].n)
	if ss[1].at-(ss[0].at+ss[0].n) != gap {
		t.Fatalf("stretches %v: frames lost or repeated between them", ss)
	}
	onset := int64(ss[0].n)
	if lag := onset - setAt; lag < 0 || lag > rate*60/1000 {
		t.Errorf("the change is heard %d frames after SetVolume, want within 60 ms", lag)
	}
	half := -1
	for k := ss[0].n; k < ss[1].from; k++ {
		c := ss[0].at + k - ss[0].from
		if math.Abs(float64(got[2*c]/src[2*k])-0.5) < 1e-6 && math.Abs(float64(got[2*c+1]/src[2*k+1])-0.5) < 1e-6 {
			half = k
			break
		}
	}
	if ramp := half - ss[0].n; half < 0 || ramp > rate*31/1000 || ramp < rate*29/1000 {
		t.Errorf("gain 0.5 reached %d frames after the change began, want a ramp of 30 ms", ramp)
	}
	// The ramp is smooth: no step larger than one of a linear 30 ms ramp.
	for k := ss[0].n; k < half; k++ {
		c := ss[0].at + k - ss[0].from
		g0, g1 := got[2*c]/src[2*k], got[2*c+2]/src[2*k+2]
		if math.Abs(float64(g1-g0)) > 0.5/float64(rate*30/1000)+1e-4 {
			t.Fatalf("the gain steps from %g to %g at source frame %d", g0, g1, k)
		}
	}
	if back := int64(ss[1].from) - backAt; back < 0 || back > rate*90/1000 {
		t.Errorf("full level comes back %d frames after SetVolume(1), want within 90 ms", back)
	}
	t.Logf("heard %.1f ms after SetVolume(0.5), full level %.1f ms after SetVolume(1)",
		float64(onset-setAt)*1000/rate, float64(int64(ss[1].from)-backAt)*1000/rate)
}

func TestLoopbackReopen(t *testing.T) {
	// The sink plays at 44.1 kHz: the server resamples the stream at 96 kHz,
	// and not the one at 44.1 kHz after Reopen.
	sink := testSink(t, 44100)
	c := startCapture(t, sink, 44100)
	dev, err := openSystem(Options{}, 96000)
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	d := dev.(*paDevice)
	if d.Rate() != 96000 {
		t.Fatalf("Rate() = %d, want the 96000 asked for", d.Rate())
	}
	a := pattern(96000/2, 53)
	var written int64
	play(t, d, a, &written)
	finish(t, d, written)
	c.stop()

	d.SetVolume(0.7)
	if err := d.Reopen(44100); err != nil {
		t.Fatal(err)
	}
	if d.Rate() != 44100 || d.Position() != 0 {
		t.Fatalf("after Reopen Rate() = %d, Position() = %d, want 44100 and 0", d.Rate(), d.Position())
	}
	if d.volTo != 0.7 {
		t.Errorf("the volume after Reopen is %g, want the 0.7 set before", d.volTo)
	}
	d.SetVolume(1)
	c = startCapture(t, sink, 44100)
	b := pattern(44100/2, 59)
	written = 0
	play(t, d, b, &written)
	finish(t, d, written)
	d.Close()
	checkWhole(t, b, c.stop())
}

// The stream or the connection is killed by the server, as asked through
// the device's own connection.
func TestLoopbackLost(t *testing.T) {
	lib, err := purego.Dlopen("libpulse.so.0", purego.RTLD_NOW)
	if err != nil {
		t.Skip(err)
	}
	var streamIndex, contextIndex func(uintptr) uint32
	var killSinkInput, killClient func(c uintptr, index uint32, cb, user uintptr) uintptr
	purego.RegisterLibFunc(&streamIndex, lib, "pa_stream_get_index")
	purego.RegisterLibFunc(&contextIndex, lib, "pa_context_get_index")
	purego.RegisterLibFunc(&killSinkInput, lib, "pa_context_kill_sink_input")
	purego.RegisterLibFunc(&killClient, lib, "pa_context_kill_client")
	for _, what := range []string{"stream", "connection"} {
		t.Run(what, func(t *testing.T) {
			const rate = 48000
			testSink(t, rate)
			dev, err := openSystem(Options{}, rate)
			if err != nil {
				t.Fatal(err)
			}
			defer dev.Close()
			d := dev.(*paDevice)
			src := pattern(rate, 61)
			var written int64
			play(t, d, src[:rate/2*Channels], &written)
			d.lock()
			if what == "stream" {
				paOperationUnref(killSinkInput(d.ctx, streamIndex(d.s), 0, 0))
			} else {
				paOperationUnref(killClient(d.ctx, contextIndex(d.ctx), 0, 0))
			}
			d.unlock()
			select {
			case ev := <-d.Events():
				if ev != Lost {
					t.Errorf("event %v, want lost", ev)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("no event")
			}
			if err := d.Write(src[rate/2*Channels:]); err == nil {
				t.Error("Write succeeded on a lost device")
			}
			if err := d.Reopen(rate); err == nil {
				t.Error("Reopen succeeded on a lost device")
			}
			// Close returns at once: there is no stream to fade.
			start := time.Now()
			d.Close()
			if took := time.Since(start); took > 20*time.Millisecond {
				t.Errorf("Close took %v", took)
			}
		})
	}
}

// Close releases the stream, the connection and the main loop's thread.
func TestLoopbackCloseReleases(t *testing.T) {
	testSink(t, 48000)
	threads := func() int {
		entries, err := os.ReadDir("/proc/self/task")
		if err != nil {
			t.Fatal(err)
		}
		return len(entries)
	}
	open := func() {
		dev, err := openSystem(Options{}, 48000)
		if err != nil {
			t.Fatal(err)
		}
		if err := dev.Write(make([]float32, 4800*Channels)); err != nil {
			t.Fatal(err)
		}
		dev.Drain()
		dev.Close()
	}
	open()
	before := threads()
	for range 20 {
		open()
	}
	if after := threads(); after > before+2 {
		t.Errorf("%d threads after opening and closing 20 devices, %d before", after, before)
	}
	n := 0
	devices.Range(func(any, any) bool { n++; return true })
	if n != 0 {
		t.Errorf("%d devices still registered", n)
	}
}
