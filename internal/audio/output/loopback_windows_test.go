//go:build loopback && windows

package output

import (
	"math"
	"os/exec"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

// openOutput opens the default output and starts capturing it.
func openOutput(t *testing.T) (*wsDevice, *capture) {
	t.Helper()
	c := startCapture(t)
	dev, err := openSystem(Options{}, 44100)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(dev.Close)
	d := dev.(*wsDevice)
	if d.rate != c.rate {
		t.Fatalf("the device plays at %d, the mix is at %d", d.rate, c.rate)
	}
	return d, c
}

// The device plays at the mix's rate, the samples pass unchanged, and
// Position names a frame that has been mixed, no more than a few periods
// before.
func TestLoopbackBitExact(t *testing.T) {
	d, c := openOutput(t)
	t.Logf("rate %d, client buffer %d frames, period %d frames", d.rate, d.frames, d.lead)
	src := pattern(d.rate*3/2, 7)
	type sample struct {
		at  uint64
		pos int64
	}
	var samples []sample
	done := make(chan struct{})
	go func() {
		defer close(done)
		for p := d.Position(); p < int64(len(src)/Channels); p = d.Position() {
			samples = append(samples, sample{now(), p})
			time.Sleep(3 * time.Millisecond)
		}
	}()
	var written int64
	play(t, d, src, &written)
	finish(t, d, written)
	<-done
	d.Close()
	got := c.stop()
	if ss := checkWhole(t, src, got); len(ss) != 1 {
		t.Errorf("played in %d stretches, want 1", len(ss))
	}
	where := make(map[int]int)
	for i, k := range locate(src, got) {
		if k >= 0 {
			where[k] = i
		}
	}
	early, late := math.Inf(1), math.Inf(-1)
	for _, s := range samples {
		if i, ok := where[int(s.pos-1)]; ok && s.pos > 0 {
			lag := (float64(s.at) - float64(c.mixedAt(i))) / 1e4 // ms
			early, late = min(early, lag), max(late, lag)
		}
	}
	// A packet's time is its first frame's; the frames after it are timed
	// from the rate, which leaves a fraction of a millisecond.
	if early < -1 || late > 25 {
		t.Errorf("Position names a frame mixed %.1f to %.1f ms before it is read, want 0 to 25", early, late)
	}
	t.Logf("Position names a frame mixed %.1f to %.1f ms before it is read", early, late)
}

func TestLoopbackUnderrun(t *testing.T) {
	tests := []struct {
		name      string
		announced bool
		gap       time.Duration
		first     int  // frames written before the gap, in ms
		last      bool // the writer drains after the gap and writes no more
	}{
		{"announced", true, 100 * time.Millisecond, 500, false},
		{"late", false, 400 * time.Millisecond, 500, false},
		// About as long as the device holds: it runs dry about as the
		// writer comes back.
		{"late by 250 ms", false, 250 * time.Millisecond, 500, false},
		{"late by 280 ms", false, 280 * time.Millisecond, 500, false},
		{"announced after a short run", true, 100 * time.Millisecond, 7, false},
		{"drained late", false, 400 * time.Millisecond, 500, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, c := openOutput(t)
			src := pattern(d.rate, 31)
			first := d.rate*tt.first/1000 + 1
			var written int64
			play(t, d, src[:first*Channels], &written)
			if tt.announced {
				finish(t, d, written)
			}
			time.Sleep(tt.gap)
			if p := d.Position(); p > written {
				t.Fatalf("Position() = %d after %d frames written", p, written)
			}
			if tt.last {
				src = src[:first*Channels]
			} else if tt.announced {
				// The next run's first frame is not heard before it plays.
				if err := d.Write(src[first*Channels : (first+1)*Channels]); err != nil {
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

// A drain whose writer comes back before it ended: the run goes on.
func TestLoopbackWriteWhileDraining(t *testing.T) {
	d, c := openOutput(t)
	src := pattern(d.rate, 33)
	var written int64
	play(t, d, src[:d.rate/2*Channels], &written)
	d.Drain()
	time.Sleep(20 * time.Millisecond)
	play(t, d, src[d.rate/2*Channels:], &written)
	finish(t, d, written)
	d.Close()
	if ss := checkWhole(t, src, c.stop()); len(ss) != 1 {
		t.Errorf("played in %d stretches, want 1", len(ss))
	}
}

func TestLoopbackPause(t *testing.T) {
	d, c := openOutput(t)
	rate := d.rate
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
	t.Logf("Pause took %v, %.1f ms of sound after it was called; lost %d frames",
		took, float64(paused-before)*1000/float64(rate), lost)
}

func TestLoopbackFlush(t *testing.T) {
	d, c := openOutput(t)
	rate := d.rate
	a, b := pattern(rate, 41), pattern(rate/2, 43)
	var written int64
	play(t, d, a[:rate/2*Channels], &written)
	for d.Position() < int64(rate/4) {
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

// A seek while paused: the device is emptied silently and plays the new
// frames whole, from the first, when resumed.
func TestLoopbackFlushWhilePaused(t *testing.T) {
	d, c := openOutput(t)
	rate := d.rate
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

// A Write while paused fills the device and waits for Resume; a Drain
// while paused waits for it too.
func TestLoopbackWriteWhilePaused(t *testing.T) {
	d, c := openOutput(t)
	rate := d.rate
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

// What the device holds plays after Resume without waiting for more.
func TestLoopbackResumePlaysWithoutMore(t *testing.T) {
	d, _ := openOutput(t)
	src := pattern(d.rate/2, 97)
	var written int64
	play(t, d, src, &written)
	for d.Position() < int64(d.rate/10) {
		time.Sleep(time.Millisecond)
	}
	d.Pause()
	paused := d.Position()
	d.Resume()
	time.Sleep(150 * time.Millisecond)
	if p := d.Position(); p < paused+int64(d.rate/20) {
		t.Errorf("Position() = %d 150 ms after Resume, paused at %d: what the device holds waits", p, paused)
	}
}

// A device written exactly full plays without another call.
func TestLoopbackStartsWhenFull(t *testing.T) {
	d, c := openOutput(t)
	n := len(d.ring) / Channels
	src := pattern(n, 103)
	if err := d.Write(src); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if p := d.Position(); p == 0 {
		t.Errorf("Position() = 0 200 ms after %d frames filled the device", n)
	}
	finish(t, d, int64(n))
	d.Close()
	checkWhole(t, src, c.stop())
}

// Pause after Drain, in the last 200 ms: the sound stops after the fade and
// stays stopped, Position holds, and Resume plays the rest to its end with
// no other call.
func TestLoopbackPauseWhileDraining(t *testing.T) {
	d, c := openOutput(t)
	rate := d.rate
	src := pattern(rate, 107)
	var written int64
	play(t, d, src, &written)
	d.Drain()
	for d.Position() < written-int64(rate*15/100) {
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
	d, c := openOutput(t)
	rate := d.rate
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
	// The client holds 30 ms, and Remote Audio's engine takes frames about
	// 40 ms before it mixes them: the change is heard about 75 ms after it
	// is made (measured).
	onset := int64(ss[0].n)
	if lag := onset - setAt; lag < 0 || lag > int64(rate*100/1000) {
		t.Errorf("the change is heard %d frames after SetVolume, want within 100 ms", lag)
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
	if back := int64(ss[1].from) - backAt; back < 0 || back > int64(rate*130/1000) {
		t.Errorf("full level comes back %d frames after SetVolume(1), want within 130 ms", back)
	}
	t.Logf("heard %.1f ms after SetVolume(0.5), full level %.1f ms after SetVolume(1)",
		float64(onset-setAt)*1000/float64(rate), float64(int64(ss[1].from)-backAt)*1000/float64(rate))
}

// Reopen at another rate keeps the mix's rate, starts Position again and
// keeps the volume.
func TestLoopbackReopen(t *testing.T) {
	d, c := openOutput(t)
	rate := d.rate
	a := pattern(rate/2, 53)
	var written int64
	play(t, d, a, &written)
	finish(t, d, written)
	d.SetVolume(0.7)
	if err := d.Reopen(rate * 2); err != nil {
		t.Fatal(err)
	}
	if d.Rate() != rate || d.Position() != 0 {
		t.Fatalf("after Reopen Rate() = %d, Position() = %d, want %d and 0", d.Rate(), d.Position(), rate)
	}
	if d.volTo != 0.7 {
		t.Errorf("the volume after Reopen is %g, want the 0.7 set before", d.volTo)
	}
	d.SetVolume(1)
	b := pattern(rate/2, 59)
	written = 0
	play(t, d, b, &written)
	finish(t, d, written)
	d.Close()
	got := c.stop()
	ss, _ := spans(locate(a, got))
	if len(ss) != 1 {
		t.Fatalf("a played in %v, want one stretch", ss)
	}
	checkWhole(t, b, got[2*(ss[0].at+ss[0].n):])
}

// Close releases the device: its thread, its handles and its notifier.
func TestLoopbackCloseReleases(t *testing.T) {
	startCapture(t)
	getHandles := kernel32.NewProc("GetProcessHandleCount")
	handles := func() int {
		var n uint32
		getHandles.Call(^uintptr(0), uintptr(unsafe.Pointer(&n)))
		return int(n)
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
	before := handles()
	for range 20 {
		open()
	}
	if after := handles(); after > before+10 {
		t.Errorf("%d handles after opening and closing 20 devices, %d before", after, before)
	}
	n := 0
	notifiers.Range(func(any, any) bool { n++; return true })
	if n != 0 {
		t.Errorf("%d notifiers still registered", n)
	}
}

// The default output moves to another device while the device plays on its
// own: it reports a change. With one output to play on, the test calls the
// notifier as the system would.
func TestLoopbackChanged(t *testing.T) {
	startCapture(t)
	dev, err := openSystem(Options{}, 48000)
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	d := dev.(*wsDevice)
	other, _ := syscall.UTF16PtrFromString("{0.0.0.00000000}.{another output}")
	ours, _ := syscall.UTF16PtrFromString(d.id)
	notify := func(flow, role uintptr, id *uint16) {
		syscall.SyscallN(notifierVtbl[6], uintptr(unsafe.Pointer(d.notifier)), flow, role, uintptr(unsafe.Pointer(id)))
	}
	notify(1, eConsole, other) // eCapture
	notify(eRender, 1, other)  // eMultimedia
	notify(eRender, eConsole, ours)
	select {
	case ev := <-d.Events():
		t.Fatalf("event %v for another flow or role, or for the device itself", ev)
	default:
	}
	notify(eRender, eConsole, other)
	select {
	case ev := <-d.Events():
		if ev != Changed {
			t.Errorf("event %v, want changed", ev)
		}
	default:
		t.Error("no event")
	}
	if err := d.Write(make([]float32, 480*Channels)); err != nil {
		t.Errorf("Write failed after a change: %v", err)
	}
}

// The output goes, as the remote desktop session whose audio it is
// disconnects: a device that plays and one that is paused are both lost.
// The test disconnects the session it runs in, so it runs last, and the
// session has to be connected again for the next run.
func TestLoopbackLost(t *testing.T) {
	startCapture(t)
	var devs []*wsDevice
	for range 2 {
		dev, err := openSystem(Options{}, 48000)
		if err != nil {
			t.Fatal(err)
		}
		defer dev.Close()
		devs = append(devs, dev.(*wsDevice))
	}
	playing, paused := devs[0], devs[1]
	src := pattern(playing.rate, 61)
	var written int64
	play(t, playing, src[:playing.rate/2*Channels], &written)
	paused.Pause()
	if err := paused.Write(src[:paused.rate/10*Channels]); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("tsdiscon").CombinedOutput(); err != nil {
		t.Fatalf("tsdiscon: %v %s", err, out)
	}
	gone := time.Now()
	for i, d := range devs {
		select {
		case ev := <-d.Events():
			if ev != Lost {
				t.Errorf("device %d: event %v, want lost", i, ev)
			}
			t.Logf("device %d: lost %v after the session was disconnected", i, time.Since(gone))
		case <-time.After(3 * time.Second):
			t.Fatalf("device %d: no event", i)
		}
		if err := d.Write(src[written*Channels:]); err == nil {
			t.Errorf("device %d: Write succeeded on a lost device", i)
		}
		if err := d.Reopen(48000); err == nil {
			t.Errorf("device %d: Reopen succeeded on a lost device", i)
		}
		start := time.Now()
		d.Close()
		if took := time.Since(start); took > 20*time.Millisecond {
			t.Errorf("device %d: Close took %v", i, took)
		}
	}
}
