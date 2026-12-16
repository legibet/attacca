//go:build loopback && darwin

package output

import (
	"fmt"
	"math"
	"os"
	"slices"
	"testing"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
)

// blackHoleState is what the tests may change on BlackHole: TestMain
// compares it before and after them, and puts the rate back.
type blackHoleState struct {
	rate          float64
	volume, muted [2]uint32 // input, output; volume as float32 bits
}

func readBlackHole() (uint32, blackHoleState, error) {
	if err := load(); err != nil {
		return 0, blackHoleState{}, err
	}
	id, _, err := findDevice(blackHoleUID)
	if err != nil {
		return 0, blackHoleState{}, err
	}
	var s blackHoleState
	if s.rate, err = nominalRate(id); err != nil {
		return 0, s, err
	}
	for i, scope := range []uint32{0x696E7074, scopeOutput} { // 'inpt'
		if err := getProperty(id, propertyAddress{0x766F6C6D, scope, 0}, &s.volume[i]); err != nil { // 'volm'
			return 0, s, err
		}
		if err := getProperty(id, propertyAddress{0x6D757465, scope, 0}, &s.muted[i]); err != nil { // 'mute'
			return 0, s, err
		}
	}
	return id, s, nil
}

// blackHoleBusy says why the tests must leave BlackHole alone, if they
// must: they change its rate and volume, which would disturb whatever uses
// it, and the system's sound must never go to it.
func blackHoleBusy(id uint32) string {
	for _, sel := range []uint32{propDefaultOutput, 0x734F7574, 0x64496E20} { // 'sOut', 'dIn '
		var def uint32
		if err := getProperty(systemObject, propertyAddress{sel, scopeGlobal, 0}, &def); err != nil {
			return err.Error()
		}
		if def == id {
			return "BlackHole is a system default device"
		}
	}
	var running uint32
	if err := getProperty(id, propertyAddress{0x676F6E65, scopeGlobal, 0}, &running); err != nil { // 'gone'
		return err.Error()
	}
	if running != 0 {
		return "BlackHole is in use"
	}
	return ""
}

func TestMain(m *testing.M) {
	id, before, err := readBlackHole()
	if err == nil {
		if why := blackHoleBusy(id); why != "" {
			fmt.Printf("%s: the loopback tests do not run\n", why)
			os.Exit(1)
		}
	}
	code := m.Run()
	if err == nil {
		// A rate set late in the tests may still bring back a volume saved
		// earlier: see settle in the capture helper.
		time.Sleep(600 * time.Millisecond)
		_, after, _ := readBlackHole()
		restored := after
		if after != before {
			restored = putBack(id, before)
		}
		fmt.Printf("BlackHole before %+v, after %+v, at the end %+v\n", before, after, restored)
		if restored != before {
			code = 1
		}
	}
	os.Exit(code)
}

// putBack sets BlackHole to s, waits for it to hold, and returns its state.
func putBack(id uint32, s blackHoleState) blackHoleState {
	if err := setNominalRate(id, s.rate); err != nil {
		fmt.Println(err)
	}
	for k := range 20 {
		for i, scope := range []uint32{0x696E7074, scopeOutput} {
			audioObjectSetPropertyData(id, &propertyAddress{0x766F6C6D, scope, 0}, 0, 0, 4, unsafe.Pointer(&s.volume[i]))
			audioObjectSetPropertyData(id, &propertyAddress{0x6D757465, scope, 0}, 0, 0, 4, unsafe.Pointer(&s.muted[i]))
		}
		time.Sleep(100 * time.Millisecond)
		if _, now, err := readBlackHole(); err == nil && now == s && k > 0 {
			break
		}
	}
	_, now, _ := readBlackHole()
	return now
}

// openBlackHole opens BlackHole for audio at rate, its rate matched to it,
// and starts capturing once it plays at that rate.
func openBlackHole(t *testing.T, rate int, seconds float64) (*aqDevice, *capture) {
	t.Helper()
	if err := load(); err != nil {
		t.Skip(err)
	}
	if _, _, err := findDevice(blackHoleUID); err != nil {
		t.Skip(err)
	}
	dev, err := openSystem(Options{Device: blackHoleUID, MatchRate: true}, rate)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(dev.Close)
	d := dev.(*aqDevice)
	if d.Rate() != rate {
		t.Fatalf("Rate() = %d, want %d", d.Rate(), rate)
	}
	return d, startCapture(t, seconds)
}

func TestLoopbackBitExact(t *testing.T) {
	for _, rate := range []int{44100, 96000, 192000} {
		t.Run(fmt.Sprint(rate), func(t *testing.T) {
			d, c := openBlackHole(t, rate, 3)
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
		first     int  // frames written before the gap, 24000 being 50 buffers
		last      bool // the writer drains after the gap and writes no more
	}{
		{"announced", true, 100 * time.Millisecond, 24000, false},
		{"late", false, 400 * time.Millisecond, 24000, false},
		// About as long as the device holds: the queue runs out about as
		// the writer comes back.
		{"late by 200 ms", false, 200 * time.Millisecond, 24000, false},
		{"late by 230 ms", false, 230 * time.Millisecond, 24000, false},
		{"late by 245 ms", false, 245 * time.Millisecond, 24000, false},
		{"late by 260 ms", false, 260 * time.Millisecond, 24000, false},
		// A buffer partly filled at the gap.
		{"announced after 24001", true, 100 * time.Millisecond, 24001, false},
		{"late after 24001", false, 400 * time.Millisecond, 24001, false},
		{"announced after 24479", true, 100 * time.Millisecond, 24479, false},
		{"late after 24479", false, 400 * time.Millisecond, 24479, false},
		{"announced after 12001", true, 100 * time.Millisecond, 12001, false},
		{"late after 12001", false, 400 * time.Millisecond, 12001, false},
		{"late by 245 ms after 24240", false, 245 * time.Millisecond, 24240, false},
		// Drain finds the run over, or ending.
		{"drained late after 24001", false, 400 * time.Millisecond, 24001, true},
		{"drained late by 240 ms after 24001", false, 240 * time.Millisecond, 24001, true},
		{"drained late by 230 ms after 24479", false, 230 * time.Millisecond, 24479, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, c := openBlackHole(t, rate, 4)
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
			}
			play(t, d, src[tt.first*Channels:], &written)
			finish(t, d, written)
			d.Close()
			checkWhole(t, src, c.stop())
		})
	}
}

func TestLoopbackPause(t *testing.T) {
	for _, rate := range []int{44100, 192000} {
		t.Run(fmt.Sprint(rate), func(t *testing.T) {
			d, c := openBlackHole(t, rate, 4)
			src := pattern(rate*3/2, 37)
			var written int64
			play(t, d, src[:rate*Channels*6/10], &written)
			before := d.Position()
			d.Pause()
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
			// The queue resumes past the fade, in the silence it rendered
			// at zero gain before the stop: some milliseconds of that
			// silence are skipped, and no frame is heard twice.
			got := c.stop()
			lost, repeated, unplaced := heardOnce(src, got)
			if repeated > 0 || unplaced > 0 || lost > rate*30/1000 {
				ss, _ := spans(locate(src, got))
				t.Errorf("lost %d frames, repeated %d, could not place %d; paused at %d, stretches %v", lost, repeated, unplaced, paused, ss)
			}
			t.Logf("lost %d frames (%.1f ms)", lost, float64(lost)*1000/float64(rate))
		})
	}
}

func TestLoopbackFlush(t *testing.T) {
	const rate = 48000
	d, c := openBlackHole(t, rate, 4)
	a, b := pattern(rate, 41), pattern(rate/2, 43)
	var written int64
	play(t, d, a[:rate/2*Channels], &written)
	for d.Position() < rate/4 {
		time.Sleep(time.Millisecond)
	}
	d.Flush()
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
	// b plays whole, from its first frame.
	tail := got[2*end:]
	checkWhole(t, b, tail)
}

func TestLoopbackVolume(t *testing.T) {
	const rate = 48000
	d, c := openBlackHole(t, rate, 4)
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
	if lag := onset - setAt; lag < 0 || lag > rate*50/1000 {
		t.Errorf("the change is heard %d frames after SetVolume, want within 50 ms", lag)
	}
	half := -1
	for k := ss[0].n; k < ss[1].from; k++ {
		c := ss[0].at + k - ss[0].from
		if math.Abs(float64(got[2*c]/src[2*k])-0.5) < 1e-6 && math.Abs(float64(got[2*c+1]/src[2*k+1])-0.5) < 1e-6 {
			half = k
			break
		}
	}
	if ramp := half - ss[0].n; half < 0 || ramp > rate*40/1000 {
		t.Errorf("gain 0.5 reached %d frames after the change began, want within 40 ms", ramp)
	}
	if back := int64(ss[1].from) - backAt; back < 0 || back > rate*90/1000 {
		t.Errorf("full level comes back %d frames after SetVolume(1), want within 90 ms", back)
	}
}

func TestLoopbackMatchRate(t *testing.T) {
	id, before, err := readBlackHole()
	if err != nil {
		t.Skip(err)
	}
	if before.rate != 48000 {
		t.Skipf("BlackHole plays at %g, not 48 kHz", before.rate)
	}
	for _, tt := range []struct {
		asked int
		want  float64
	}{
		{44100, 44100},
		{50000, 88200}, // the lowest rate offered above
		{48000, 48000},
	} {
		start := time.Now()
		d, err := Open(Options{Device: blackHoleUID, MatchRate: true}, tt.asked)
		if err != nil {
			t.Fatal(err)
		}
		took := time.Since(start)
		r, _ := nominalRate(id)
		if r != tt.want || d.Rate() != int(tt.want) {
			t.Errorf("asked for %d: BlackHole at %g, Rate() %d, want %g", tt.asked, r, d.Rate(), tt.want)
		}
		d.Close()
		if r, _ := nominalRate(id); r != before.rate {
			t.Errorf("after Close BlackHole is at %g, want %g back", r, before.rate)
		}
		t.Logf("asked for %d: opened at %g in %v", tt.asked, tt.want, took)
	}
	d, err := Open(Options{Device: blackHoleUID}, 96000)
	if err != nil {
		t.Fatal(err)
	}
	d.Close()
	if d.Rate() != int(before.rate) {
		t.Errorf("without MatchRate Rate() = %d, want BlackHole's %g", d.Rate(), before.rate)
	}
}

func TestLoopbackChanged(t *testing.T) {
	id, before, err := readBlackHole()
	if err != nil {
		t.Skip(err)
	}
	d, err := Open(Options{Device: blackHoleUID, MatchRate: true}, 44100)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		d.Close()
		if err := setNominalRate(id, before.rate); err != nil {
			t.Error(err)
		}
	})
	start := time.Now()
	if err := setNominalRate(id, 96000); err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-d.Events():
		if ev != Changed {
			t.Errorf("event %v, want changed", ev)
		}
		t.Logf("changed reported %v after the rate was set", time.Since(start))
	case <-time.After(2 * time.Second):
		t.Fatal("no event for a rate changed from outside")
	}
	// Close leaves a rate it did not set.
	d.Close()
	if r, _ := nominalRate(id); r != 96000 {
		t.Errorf("after Close BlackHole is at %g, want 96000 left alone", r)
	}
}

func TestLoopbackReopen(t *testing.T) {
	id, before, err := readBlackHole()
	if err != nil {
		t.Skip(err)
	}
	if before.rate == 96000 || before.rate == 44100 {
		t.Skipf("BlackHole plays at %g already", before.rate)
	}
	// Every rate BlackHole takes, polled each millisecond: a change of rate
	// takes it some milliseconds, and the changes are seconds apart.
	var rates []float64
	stop, polled := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(polled)
		for {
			if r, err := nominalRate(id); err == nil && (len(rates) == 0 || rates[len(rates)-1] != r) {
				rates = append(rates, r)
			}
			select {
			case <-stop:
				return
			case <-time.After(time.Millisecond):
			}
		}
	}()

	dev, err := Open(Options{Device: blackHoleUID, MatchRate: true}, 96000)
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	d := dev.(*aqDevice)
	c := startCapture(t, 2)
	a := pattern(96000/2, 53)
	var written int64
	play(t, d, a, &written)
	finish(t, d, written)
	checkWhole(t, a, c.stop())

	d.SetVolume(0.7)
	start := time.Now()
	if err := d.Reopen(44100); err != nil {
		t.Fatal(err)
	}
	t.Logf("Reopen took %v", time.Since(start))
	if d.Rate() != 44100 || d.Position() != 0 {
		t.Fatalf("after Reopen Rate() = %d, Position() = %d, want 44100 and 0", d.Rate(), d.Position())
	}
	var gain float32
	var getParameter func(q uintptr, id uint32, v *float32) int32
	purego.RegisterLibFunc(&getParameter, purego.RTLD_DEFAULT, "AudioQueueGetParameter")
	if getParameter(d.q, queueVolume, &gain); gain != 0.7 {
		t.Errorf("the queue's volume after Reopen is %g, want the 0.7 set before", gain)
	}
	d.SetVolume(1)
	c = startCapture(t, 2)
	b := pattern(44100/2, 59)
	written = 0
	play(t, d, b, &written)
	finish(t, d, written)
	checkWhole(t, b, c.stop())

	d.Close()
	time.Sleep(100 * time.Millisecond)
	close(stop)
	<-polled
	if want := []float64{before.rate, 96000, 44100, before.rate}; !slices.Equal(rates, want) {
		t.Errorf("BlackHole took the rates %v, want %v", rates, want)
	}
}

// replace sets the binding *f to g until the returned function puts the
// HAL's back.
func replace[F any](f *F, g F) func() {
	old := *f
	*f = g
	return func() { *f = old }
}

func TestLoopbackListensFromOpen(t *testing.T) {
	id, before, err := readBlackHole()
	if err != nil {
		t.Skip(err)
	}
	defer func() {
		if err := setNominalRate(id, before.rate); err != nil {
			t.Error(err)
		}
	}()
	// The rate changes after Open found it and before its listeners are
	// in place: Open checks once they are.
	add := audioObjectAddListener
	changed := false
	restore := replace(&audioObjectAddListener, func(obj uint32, addr *propertyAddress, proc, client uintptr) int32 {
		if !changed {
			changed = true
			if err := setNominalRate(id, 44100); err != nil {
				t.Error(err)
			}
		}
		return add(obj, addr, proc, client)
	})
	d, err := Open(Options{Device: blackHoleUID}, int(before.rate))
	restore()
	if err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-d.Events():
		if ev != Changed {
			t.Errorf("event %v, want changed", ev)
		}
	default:
		t.Error("no event for the rate changed while Open registered its listeners")
	}
	d.Close()
}

func TestLoopbackMatchRateRefusedAtReopen(t *testing.T) {
	id, before, err := readBlackHole()
	if err != nil {
		t.Skip(err)
	}
	if before.rate != 48000 {
		t.Skipf("BlackHole plays at %g, not 48 kHz", before.rate)
	}
	d, err := Open(Options{Device: blackHoleUID, MatchRate: true}, 44100)
	if err != nil {
		t.Fatal(err)
	}
	// The HAL refuses 96 kHz: the device stays at the 44.1 kHz set before.
	set := audioObjectSetPropertyData
	defer replace(&audioObjectSetPropertyData, func(obj uint32, addr *propertyAddress, qualSize uint32, qual uintptr, size uint32, data unsafe.Pointer) int32 {
		if obj == id && addr.selector == propNominalRate && *(*float64)(data) == 96000 {
			return -1
		}
		return set(obj, addr, qualSize, qual, size, data)
	})()
	if err := d.Reopen(96000); err == nil {
		t.Error("Reopen succeeded although the rate was refused")
	}
	if r, _ := nominalRate(id); r != 44100 {
		t.Fatalf("BlackHole at %g after the refused Reopen, want 44100", r)
	}
	d.Close()
	if r, _ := nominalRate(id); r != before.rate {
		t.Errorf("after Close BlackHole is at %g, want %g back", r, before.rate)
	}
}
