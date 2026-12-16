package output

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
)

// macOS plays through an Audio Queue bound to one device by its UID. The
// queue's buffer callback is dispatch_semaphore_signal, its semaphore the
// user data (C on arm64 and x86-64 ignores the queue and buffer passed after
// it), so no Go runs on the queue's thread: Write waits on the semaphore in
// C for a buffer to come back. The queue plays buffers in order, so each
// signal frees the oldest.

type audioStreamBasicDescription struct {
	sampleRate       float64
	formatID         uint32
	formatFlags      uint32
	bytesPerPacket   uint32
	framesPerPacket  uint32
	bytesPerFrame    uint32
	channelsPerFrame uint32
	bitsPerChannel   uint32
	_                uint32
}

// audioQueueBuffer is the start of AudioQueueBuffer, as far as the fields
// used. The queue allocates it, in C memory.
type audioQueueBuffer struct {
	_    uint32 // capacity
	data unsafe.Pointer
	size uint32
}

// audioTimeStamp is AudioTimeStamp, 64 bytes, of which only the sample time
// is read.
type audioTimeStamp struct {
	sampleTime float64
	_          [56]byte
}

type propertyAddress struct {
	selector, scope, element uint32
}

type valueRange struct{ min, max float64 }

const (
	formatLinearPCM  = 0x6C70636D // 'lpcm'
	formatFloatFlags = 1 | 8      // float, packed

	systemObject = 1

	scopeGlobal = 0x676C6F62 // 'glob'
	scopeOutput = 0x6F757470 // 'outp'

	propDevices        = 0x64657623 // 'dev#'
	propDefaultOutput  = 0x644F7574 // 'dOut'
	propName           = 0x6C6E616D // 'lnam'
	propUID            = 0x75696420 // 'uid '
	propStreams        = 0x73746D23 // 'stm#'
	propNominalRate    = 0x6E737274 // 'nsrt'
	propAvailableRates = 0x6E737223 // 'nsr#'
	propAlive          = 0x6C69766E // 'livn'

	queueCurrentDevice = 0x61716364 // 'aqcd'
	queueVolume        = 1
	queueVolumeRamp    = 4

	cfStringUTF8 = 0x08000100

	dispatchNow     = 0
	dispatchForever = ^uint64(0)
)

const (
	// bufferMillis is the length of one queue buffer: Write blocks for about
	// this long at a time.
	bufferMillis = 10
	// volumeRamp is how long SetVolume takes to reach its gain, and how long
	// the sound fades out before the queue stops.
	volumeRamp = 30 * time.Millisecond
	// stalled is how long a playing queue may keep every buffer before Write
	// gives up on it, as when its device went.
	stalled = time.Second
	// rateSettles is how long the device may take to report a nominal rate
	// set on it.
	rateSettles = 3 * time.Second
	// dryBuffers is how many buffers the queue must still hold for a buffer
	// enqueued now to be heard whole: more than it renders ahead of what is
	// heard, an IO cycle or two.
	dryBuffers = 5
	// fadeMargin is how long a fade waits beyond its ramp before the queue
	// stops. The queue applies a volume change to what it renders next, which
	// is heard about 17 ms later at 48 kHz and 3 ms at 192 kHz (measured); the
	// margin lets the ramp be heard whole even where stopping drops what was
	// rendered ahead. BlackHole plays it out.
	fadeMargin = 20 * time.Millisecond
)

var (
	loadOnce sync.Once
	loadErr  error

	audioQueueNewOutput         func(format *audioStreamBasicDescription, callback, user, runLoop, runLoopMode uintptr, flags uint32, out *uintptr) int32
	audioQueueSetProperty       func(q uintptr, id uint32, data unsafe.Pointer, size uint32) int32
	audioQueueAllocateBuffer    func(q uintptr, size uint32, out **audioQueueBuffer) int32
	audioQueueEnqueueBuffer     func(q uintptr, b *audioQueueBuffer, packets uint32, descs uintptr) int32
	audioQueueStart             func(q uintptr, at uintptr) int32
	audioQueueStop              func(q uintptr, immediate bool) int32
	audioQueueDispose           func(q uintptr, immediate bool) int32
	audioQueueSetParameter      func(q uintptr, id uint32, value float32) int32
	audioQueueGetCurrentTime    func(q uintptr, timeline uintptr, ts *audioTimeStamp, discontinuity uintptr) int32
	audioObjectGetPropertyData  func(obj uint32, addr *propertyAddress, qualSize uint32, qual uintptr, size *uint32, data unsafe.Pointer) int32
	audioObjectGetPropertySize  func(obj uint32, addr *propertyAddress, qualSize uint32, qual uintptr, size *uint32) int32
	audioObjectSetPropertyData  func(obj uint32, addr *propertyAddress, qualSize uint32, qual uintptr, size uint32, data unsafe.Pointer) int32
	audioObjectAddListener      func(obj uint32, addr *propertyAddress, proc, client uintptr) int32
	audioObjectRemoveListener   func(obj uint32, addr *propertyAddress, proc, client uintptr) int32
	cfStringCreateWithCString   func(alloc uintptr, s string, encoding uint32) uintptr
	cfStringGetLength           func(s uintptr) int
	cfStringGetMaximumSize      func(length int, encoding uint32) int
	cfStringGetCString          func(s uintptr, buf *byte, size int, encoding uint32) bool
	cfRelease                   func(obj uintptr)
	dispatchSemaphoreCreate     func(value int) uintptr
	dispatchSemaphoreWait       func(sema uintptr, timeout uint64) int
	dispatchTime                func(when uint64, delta int64) uint64
	dispatchRelease             func(obj uintptr)
	dispatchSemaphoreSignalFunc uintptr // every queue's callback

	listenerProc uintptr // every device's property listener
)

func load() error {
	loadOnce.Do(func() {
		at, err := purego.Dlopen("/System/Library/Frameworks/AudioToolbox.framework/AudioToolbox", purego.RTLD_LAZY|purego.RTLD_GLOBAL)
		if err != nil {
			loadErr = err
			return
		}
		ca, err := purego.Dlopen("/System/Library/Frameworks/CoreAudio.framework/CoreAudio", purego.RTLD_LAZY|purego.RTLD_GLOBAL)
		if err != nil {
			loadErr = err
			return
		}
		cf, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_LAZY|purego.RTLD_GLOBAL)
		if err != nil {
			loadErr = err
			return
		}
		purego.RegisterLibFunc(&audioQueueNewOutput, at, "AudioQueueNewOutput")
		purego.RegisterLibFunc(&audioQueueSetProperty, at, "AudioQueueSetProperty")
		purego.RegisterLibFunc(&audioQueueAllocateBuffer, at, "AudioQueueAllocateBuffer")
		purego.RegisterLibFunc(&audioQueueEnqueueBuffer, at, "AudioQueueEnqueueBuffer")
		purego.RegisterLibFunc(&audioQueueStart, at, "AudioQueueStart")
		purego.RegisterLibFunc(&audioQueueStop, at, "AudioQueueStop")
		purego.RegisterLibFunc(&audioQueueDispose, at, "AudioQueueDispose")
		purego.RegisterLibFunc(&audioQueueSetParameter, at, "AudioQueueSetParameter")
		purego.RegisterLibFunc(&audioQueueGetCurrentTime, at, "AudioQueueGetCurrentTime")
		purego.RegisterLibFunc(&audioObjectGetPropertyData, ca, "AudioObjectGetPropertyData")
		purego.RegisterLibFunc(&audioObjectGetPropertySize, ca, "AudioObjectGetPropertyDataSize")
		purego.RegisterLibFunc(&audioObjectSetPropertyData, ca, "AudioObjectSetPropertyData")
		purego.RegisterLibFunc(&audioObjectAddListener, ca, "AudioObjectAddPropertyListener")
		purego.RegisterLibFunc(&audioObjectRemoveListener, ca, "AudioObjectRemovePropertyListener")
		purego.RegisterLibFunc(&cfStringCreateWithCString, cf, "CFStringCreateWithCString")
		purego.RegisterLibFunc(&cfStringGetLength, cf, "CFStringGetLength")
		purego.RegisterLibFunc(&cfStringGetMaximumSize, cf, "CFStringGetMaximumSizeForEncoding")
		purego.RegisterLibFunc(&cfStringGetCString, cf, "CFStringGetCString")
		purego.RegisterLibFunc(&cfRelease, cf, "CFRelease")
		purego.RegisterLibFunc(&dispatchSemaphoreCreate, purego.RTLD_DEFAULT, "dispatch_semaphore_create")
		purego.RegisterLibFunc(&dispatchSemaphoreWait, purego.RTLD_DEFAULT, "dispatch_semaphore_wait")
		purego.RegisterLibFunc(&dispatchTime, purego.RTLD_DEFAULT, "dispatch_time")
		purego.RegisterLibFunc(&dispatchRelease, purego.RTLD_DEFAULT, "dispatch_release")
		dispatchSemaphoreSignalFunc, loadErr = purego.Dlsym(purego.RTLD_DEFAULT, "dispatch_semaphore_signal")
		// Runs on a HAL notification thread, not a realtime one.
		listenerProc = purego.NewCallback(func(obj, n uint32, addrs, client uintptr) int32 {
			if d, ok := listening.Load(client); ok {
				d.(*aqDevice).check(client)
			}
			return 0
		})
	})
	return loadErr
}

// An aqDevice is an Audio Queue on one device. A run is the frames played
// from one start of the queue until it runs out. A queue that runs out plays
// on in silence, and a buffer enqueued after it rendered the last one loses
// its first frames (measured: 64 frames when enqueued at once after the last
// callback), so the queue is stopped once a run has played and primed again
// for the next.
//
// The queue renders about 15 to 20 ms ahead of what is heard at 48 kHz (a
// buffer's callback comes that long before its last frame is heard), and its
// timeline, mSampleTime of AudioQueueGetCurrentTime, names the frame at the
// device's IO boundary: through BlackHole it matched the input's timestamps
// to 0.01 ms. A run's timeline starts at zero with its first frame, after
// some negative time while the queue starts, so Position is the timeline
// capped at the frames enqueued, summed over the runs.
type aqDevice struct {
	id       uint32 // the device's AudioObjectID
	uid      string
	match    bool         // MatchRate
	followed bool         // the device is the system default, played as such
	opened   atomic.Int64 // rate, for check
	played   atomic.Int64 // the run's timeline when last read, for timeline
	q, sema  uintptr
	bufs     []*audioQueueBuffer
	frames   int // per buffer
	events   *eventSender
	key      uintptr // in listening, 0 while not listening
	matched  float64 // the rate MatchRate set last, or 0
	restore  float64 // the rate the device had before MatchRate first set one

	mu      sync.Mutex // guards what Position reads against Write
	rate    int        // the queue's and the device's
	next    int        // the buffer filled next; those before it are queued
	fill    int        // frames in it
	queued  int        // buffers enqueued whose callback has not come yet
	run     int64      // frames enqueued in this run
	base    int64      // frames heard in the runs before it since Open, Reopen or Flush
	started bool       // the run has begun to play
	drained bool
	pending bool // bufs[next] waits, from Drain, for the run to end and begins the next
	paused  bool // the queue is stopped and primed with the rest of the run
	gain    float32
	closed  bool
	err     error // the first failure, which Write returns from then on
}

var (
	listening sync.Map // key → *aqDevice, for listenerProc
	lastKey   atomic.Uintptr
)

func openSystem(opts Options, rate int) (Device, error) {
	if err := load(); err != nil {
		return nil, err
	}
	id, uid, err := findDevice(opts.Device)
	if err != nil {
		return nil, err
	}
	d := &aqDevice{
		id:       id,
		uid:      uid,
		match:    opts.MatchRate,
		followed: opts.Device == "",
		gain:     1,
		events:   newEventSender(),
		// Fails only for a negative value.
		sema: dispatchSemaphoreCreate(0),
	}
	if err := d.openQueue(rate); err != nil {
		d.Close()
		return nil, err
	}
	d.listen()
	return d, nil
}

// openQueue sets the device's rate for audio at rate if MatchRate asks for
// it, and makes the queue at the rate the device has, at the gain set last.
func (d *aqDevice) openQueue(rate int) error {
	nominal, err := nominalRate(d.id)
	if err != nil {
		return err
	}
	if d.match {
		want, err := matchingRate(d.id, rate)
		if err != nil {
			return err
		}
		if want != nominal {
			if err := setNominalRate(d.id, want); err != nil {
				return err
			}
			if d.matched == 0 {
				d.restore = nominal
			}
			d.matched, nominal = want, want
		}
	}
	d.rate = int(nominal)
	d.opened.Store(int64(d.rate))
	desc := audioStreamBasicDescription{
		sampleRate:       nominal,
		formatID:         formatLinearPCM,
		formatFlags:      formatFloatFlags,
		bytesPerPacket:   Channels * 4,
		framesPerPacket:  1,
		bytesPerFrame:    Channels * 4,
		channelsPerFrame: Channels,
		bitsPerChannel:   32,
	}
	if st := audioQueueNewOutput(&desc, dispatchSemaphoreSignalFunc, d.sema, 0, 0, 0, &d.q); st != 0 {
		return fmt.Errorf("output: AudioQueueNewOutput failed (OSStatus %d)", st)
	}
	cfUID := cfStringCreateWithCString(0, d.uid, cfStringUTF8)
	st := audioQueueSetProperty(d.q, queueCurrentDevice, unsafe.Pointer(&cfUID), uint32(unsafe.Sizeof(cfUID)))
	cfRelease(cfUID)
	if st != 0 {
		return fmt.Errorf("output: setting the audio queue's device failed (OSStatus %d)", st)
	}
	d.frames = d.rate * bufferMillis / 1000
	d.bufs = make([]*audioQueueBuffer, fillMillis/bufferMillis)
	for i := range d.bufs {
		if st := audioQueueAllocateBuffer(d.q, uint32(d.frames*Channels*4), &d.bufs[i]); st != 0 {
			return fmt.Errorf("output: AudioQueueAllocateBuffer failed (OSStatus %d)", st)
		}
	}
	audioQueueSetParameter(d.q, queueVolume, d.gain)
	return nil
}

// Reopen makes a new queue: one is made at a sample rate and keeps it.
func (d *aqDevice) Reopen(rate int) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return ErrClosed
	}
	if d.err != nil {
		return d.err
	}
	d.stop()
	if d.err != nil {
		return d.err
	}
	d.unlisten()
	// Synchronous: no callback runs once it returns.
	audioQueueDispose(d.q, true)
	d.q = 0
	d.next, d.fill, d.run, d.base = 0, 0, 0, 0
	d.started, d.drained, d.paused, d.pending = false, false, false, false
	if err := d.openQueue(rate); err != nil {
		d.fail(err)
		return err
	}
	d.listen()
	return nil
}

func (d *aqDevice) Rate() int { return d.rate }

func (d *aqDevice) Events() <-chan Event { return d.events.ch }

func (d *aqDevice) Write(p []float32) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	for len(p) > 0 {
		if d.closed {
			return ErrClosed
		}
		if d.fill == 0 {
			d.fail(d.take())
		}
		if d.err != nil {
			return d.err
		}
		n := copy(d.samples(d.next)[d.fill*Channels:], p)
		d.fill += n / Channels
		p = p[n:]
		if d.fill == d.frames {
			d.pending = false
			if d.late() {
				d.fail(d.endRun())
			}
			if d.err == nil {
				d.fail(d.enqueue())
			}
		}
	}
	return d.err
}

// fail keeps the first error and reports the device lost: a queue that
// fails is one whose device went.
func (d *aqDevice) fail(err error) {
	if err == nil || d.err != nil {
		return
	}
	d.err = err
	d.events.send(Lost)
}

// samples returns the whole of buffer i.
func (d *aqDevice) samples(i int) []float32 {
	return unsafe.Slice((*float32)(d.bufs[i].data), d.frames*Channels)
}

// take waits until bufs[next] is free. The caller holds mu, which take
// lets go of while it waits.
//
// It yields to the Go scheduler before each wait. A writer that waits here
// for every buffer is never rescheduled otherwise, and the runtime takes a
// goroutine that has not been for 10 ms for one that runs too long: it takes
// the processor from the thread waiting in C, and its monitor thread then
// polls every 20 µs for a millisecond. That was thousands of wakeups a
// second and a third of the cost of playing a 44.1 kHz file (measured).
func (d *aqDevice) take() error {
	d.reap()
	for d.queued == len(d.bufs) {
		d.mu.Unlock()
		runtime.Gosched()
		timeout := dispatchForever
		if !d.paused {
			timeout = dispatchTime(dispatchNow, int64(stalled))
		}
		got := dispatchSemaphoreWait(d.sema, timeout) == 0
		d.mu.Lock()
		if !got {
			return errors.New("output: the audio queue stopped playing")
		}
		d.queued--
	}
	return nil
}

// reap counts the callbacks that came.
func (d *aqDevice) reap() {
	for d.queued > 0 && dispatchSemaphoreWait(d.sema, dispatchNow) == 0 {
		d.queued--
	}
}

// late reports, just before a buffer is enqueued, whether the run holds
// too little to be sure that buffer is still heard: the writer was late,
// and the buffer begins the next run once this one has been heard. A queue
// that ran dry plays on in silence, and a buffer enqueued then loses its
// first frames, all of them 50 ms after the last callback.
func (d *aqDevice) late() bool {
	d.reap()
	return d.started && !d.paused && d.queued < dryBuffers
}

// awaitAll waits for the callback of every buffer enqueued, which a
// stopped queue makes at once.
func (d *aqDevice) awaitAll() error {
	for ; d.queued > 0; d.queued-- {
		if dispatchSemaphoreWait(d.sema, dispatchTime(dispatchNow, int64(stalled))) != 0 {
			d.queued = 0
			return errors.New("output: the audio queue stopped playing")
		}
	}
	return nil
}

// endRun waits until the run has been heard to its last frame and stops the
// queue. The caller holds mu, which endRun lets go of while it waits. A run
// that did not play to its end counts only the frames the timeline reached.
func (d *aqDevice) endRun() error {
	d.mu.Unlock()
	err := d.awaitAll()
	for deadline := time.Now().Add(stalled); err == nil && d.timeline() < d.run; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			err = errors.New("output: the audio queue stopped playing")
		}
	}
	d.mu.Lock()
	audioQueueStop(d.q, true)
	if err != nil {
		d.base += min(d.played.Load(), d.run)
	} else {
		d.base += d.run
	}
	d.run, d.started, d.drained = 0, false, false
	return err
}

// timeline returns the frame of the run the queue plays now, or 0 while it
// is starting. When the queue cannot say, as in its first millisecond, it
// returns what it said last.
func (d *aqDevice) timeline() int64 {
	var ts audioTimeStamp
	if audioQueueGetCurrentTime(d.q, 0, &ts, 0) != 0 {
		return d.played.Load()
	}
	t := max(int64(ts.sampleTime), 0)
	d.played.Store(t)
	return t
}

func (d *aqDevice) enqueue() error {
	b := d.bufs[d.next]
	b.size = uint32(d.fill * Channels * 4)
	if st := audioQueueEnqueueBuffer(d.q, b, 0, 0); st != 0 {
		return fmt.Errorf("output: AudioQueueEnqueueBuffer failed (OSStatus %d)", st)
	}
	d.queued++
	d.run += int64(d.fill)
	d.fill = 0
	d.next = (d.next + 1) % len(d.bufs)
	if !d.started && !d.paused && d.queued == len(d.bufs) {
		return d.start()
	}
	return nil
}

func (d *aqDevice) start() error {
	d.played.Store(0)
	if st := audioQueueStart(d.q, 0); st != 0 {
		return fmt.Errorf("output: AudioQueueStart failed (OSStatus %d)", st)
	}
	d.started = true
	return nil
}

func (d *aqDevice) Drain() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return
	}
	if d.fill > 0 && !d.pending {
		if d.late() {
			d.pending = true
		} else {
			d.fail(d.enqueue())
		}
	}
	d.drained = true
	d.finishDrain()
	if !d.started && !d.paused && d.run > 0 {
		d.fail(d.start())
	}
}

// finishDrain ends the run once it has been heard and plays the buffer Drain
// left for the next one. Drain does not wait for that, so Drain and
// Position, which the caller polls after it, do it when it is due.
func (d *aqDevice) finishDrain() {
	if !d.pending || d.paused || d.err != nil {
		return
	}
	if d.started {
		d.reap()
		if d.queued > 0 || d.timeline() < d.run {
			return
		}
		audioQueueStop(d.q, true)
		d.base += d.run
		d.run, d.started = 0, false
	}
	d.pending = false
	if err := d.enqueue(); err != nil {
		d.fail(err)
		return
	}
	d.fail(d.start())
}

func (d *aqDevice) Position() int64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.closed {
		d.finishDrain()
	}
	return d.positionLocked()
}

func (d *aqDevice) positionLocked() int64 {
	if !d.started || d.paused || d.closed {
		return d.base
	}
	return d.base + min(d.timeline(), d.run)
}

// fadeOut ramps the queue's volume to zero and waits until the ramp has
// been rendered, so that stopping the queue after it makes no click. Stop
// and Reset alone cut the sound at an IO cycle's edge; AudioQueuePause fades
// by itself, but the queue then drops what it rendered ahead (about 850
// frames at 48 kHz) and its timeline steps back when it starts again (from
// 6656 to 5186 in one measurement).
func (d *aqDevice) fadeOut() {
	audioQueueSetParameter(d.q, queueVolumeRamp, float32(volumeRamp.Seconds()))
	audioQueueSetParameter(d.q, queueVolume, 0)
	time.Sleep(volumeRamp + fadeMargin)
}

// Pause fades out, stops the queue and primes it again with the rest of the
// run, which fades in. The queue renders ahead, and what it rendered before
// the stop plays out after it at zero gain, so the frame where the fade ends
// is not known exactly. The rest starts where the ramp ends if it began at
// the end of the buffer the queue was rendering when Pause was called, so no
// frame of the fade plays twice and up to a buffer of the silence after it
// is skipped; and never before the frame the timeline names at the stop,
// so that Position does not step back. Write reuses no buffer meanwhile,
// so the frames from that buffer on are all still there.
func (d *aqDevice) Pause() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed || d.paused {
		return
	}
	d.paused = true
	if !d.started {
		return
	}
	d.reap()
	n := len(d.bufs)
	first, rest := (d.next-d.queued+n)%n, d.queued
	var unrendered int64
	for i := range rest {
		unrendered += int64(d.bufs[(first+i)%n].size) / (Channels * 4)
	}
	d.fadeOut()
	at := d.timeline()
	audioQueueStop(d.q, true)
	d.fail(d.awaitAll())
	audioQueueSetParameter(d.q, queueVolumeRamp, 0)
	audioQueueSetParameter(d.q, queueVolume, d.gain)

	rendering := d.run - unrendered
	ramp := int64(d.rate) * int64(volumeRamp/time.Millisecond) / 1000
	heard := min(max(rendering+int64(d.frames)+ramp, at), d.run)
	d.base += heard
	d.run -= heard
	if d.run == 0 {
		d.started, d.drained = false, false
		return
	}
	// Drop the buffers heard, and the frames heard of the next.
	skip := heard - rendering
	for skip >= int64(d.bufs[first].size)/(Channels*4) {
		skip -= int64(d.bufs[first].size) / (Channels * 4)
		first, rest = (first+1)%n, rest-1
	}
	b := d.bufs[first]
	s := d.samples(first)
	copy(s, s[skip*Channels:b.size/4])
	b.size -= uint32(skip * Channels * 4)
	fade := int(ramp)
	done := 0
	for i := range rest {
		k := (first + i) % n
		s := d.samples(k)[:d.bufs[k].size/4]
		for j := 0; j < len(s) && done < fade; j += Channels {
			g := float32(done) / float32(fade)
			s[j] *= g
			s[j+1] *= g
			done++
		}
		if st := audioQueueEnqueueBuffer(d.q, d.bufs[k], 0, 0); st != 0 {
			d.fail(fmt.Errorf("output: AudioQueueEnqueueBuffer failed (OSStatus %d)", st))
			return
		}
		d.queued++
	}
}

func (d *aqDevice) Resume() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed || !d.paused {
		return
	}
	d.paused = false
	if d.started || d.run > 0 && (d.drained || d.queued == len(d.bufs)) {
		d.fail(d.start())
	}
}

func (d *aqDevice) Flush() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return
	}
	d.stop()
	d.fill, d.run, d.base = 0, 0, 0
	d.started, d.drained, d.pending = false, false, false
}

// stop silences the queue without a click and takes every buffer back.
func (d *aqDevice) stop() {
	if d.q == 0 {
		return // a Reopen failed
	}
	if d.started && !d.paused && d.timeline() < d.run {
		d.fadeOut()
	}
	// Synchronous: every callback has come when it returns.
	audioQueueStop(d.q, true)
	d.fail(d.awaitAll())
	audioQueueSetParameter(d.q, queueVolumeRamp, 0)
	audioQueueSetParameter(d.q, queueVolume, d.gain)
}

func (d *aqDevice) SetVolume(gain float64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return
	}
	d.gain = float32(min(max(gain, 0), 1))
	// A ramp set while the queue is stopped runs on from its start
	// (measured), so the first frames would play at the old gain.
	ramp := 0.0
	if d.started && !d.paused {
		ramp = volumeRamp.Seconds()
	}
	if d.q != 0 {
		audioQueueSetParameter(d.q, queueVolumeRamp, float32(ramp))
		audioQueueSetParameter(d.q, queueVolume, d.gain)
	}
}

func (d *aqDevice) Close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return
	}
	d.base = d.positionLocked()
	d.closed = true
	d.unlisten()
	if d.q != 0 {
		d.stop()
		audioQueueDispose(d.q, true)
	}
	// Every buffer's callback has been waited for, so the semaphore is back
	// at its initial value, as dispatch_release requires.
	dispatchRelease(d.sema)
	if d.matched != 0 {
		if r, err := nominalRate(d.id); err == nil && r == d.matched {
			_ = setNominalRate(d.id, d.restore) // nobody to tell
		}
	}
}

// Listening. The HAL calls listenerProc on its notification thread when a
// property the device depends on changes; check then says what happened.

var (
	addrDefaultOutput = propertyAddress{propDefaultOutput, scopeGlobal, 0}
	addrDevices       = propertyAddress{propDevices, scopeGlobal, 0}
	addrNominalRate   = propertyAddress{propNominalRate, scopeGlobal, 0}
	addrAlive         = propertyAddress{propAlive, scopeGlobal, 0}
)

// listen registers the device's listeners under a new key, then checks once
// for what changed before they were in place, as the default output may
// have since findDevice.
func (d *aqDevice) listen() {
	key := lastKey.Add(1)
	listening.Store(key, d)
	d.key = key
	d.events.listen(key)
	for _, l := range d.listeners() {
		audioObjectAddListener(l.obj, l.addr, listenerProc, key)
	}
	d.check(key)
}

func (d *aqDevice) unlisten() {
	key := d.key
	if key == 0 {
		return
	}
	d.key = 0
	d.events.listen(0)
	listening.Delete(key)
	for _, l := range d.listeners() {
		audioObjectRemoveListener(l.obj, l.addr, listenerProc, key)
	}
}

// listeners names the properties the device listens to.
func (d *aqDevice) listeners() []struct {
	obj  uint32
	addr *propertyAddress
} {
	return []struct {
		obj  uint32
		addr *propertyAddress
	}{
		{systemObject, &addrDevices},
		{systemObject, &addrDefaultOutput},
		{d.id, &addrNominalRate},
		{d.id, &addrAlive},
	}
}

// check reports a lost device or one that plays on but not as opened, for
// the listeners registered under key: a callback still running from before
// a Reopen says nothing. It reads only what does not change while the
// device is open.
func (d *aqDevice) check(key uintptr) {
	var ev Event
	if !alive(d.id) {
		ev = Lost
	} else if r, err := nominalRate(d.id); err == nil && int64(r) != d.opened.Load() {
		ev = Changed
	} else if def, err := defaultOutput(); d.followed && err == nil && def != d.id {
		ev = Changed
	} else {
		return
	}
	d.events.sendFrom(key, ev)
}

// The HAL's devices.

func getProperty[T any](obj uint32, addr propertyAddress, v *T) error {
	size := uint32(unsafe.Sizeof(*v))
	if st := audioObjectGetPropertyData(obj, &addr, 0, 0, &size, unsafe.Pointer(v)); st != 0 {
		return fmt.Errorf("output: reading audio property %q failed (OSStatus %d)", fourCC(addr.selector), st)
	}
	return nil
}

func getArray[T any](obj uint32, addr propertyAddress) ([]T, error) {
	var size uint32
	if st := audioObjectGetPropertySize(obj, &addr, 0, 0, &size); st != 0 {
		return nil, fmt.Errorf("output: reading audio property %q failed (OSStatus %d)", fourCC(addr.selector), st)
	}
	var zero T
	vs := make([]T, int(size)/int(unsafe.Sizeof(zero)))
	if len(vs) == 0 {
		return nil, nil
	}
	if st := audioObjectGetPropertyData(obj, &addr, 0, 0, &size, unsafe.Pointer(&vs[0])); st != 0 {
		return nil, fmt.Errorf("output: reading audio property %q failed (OSStatus %d)", fourCC(addr.selector), st)
	}
	return vs[:int(size)/int(unsafe.Sizeof(zero))], nil
}

func getString(obj uint32, sel uint32) (string, error) {
	var cf uintptr
	if err := getProperty(obj, propertyAddress{sel, scopeGlobal, 0}, &cf); err != nil {
		return "", err
	}
	if cf == 0 {
		return "", nil
	}
	defer cfRelease(cf)
	buf := make([]byte, cfStringGetMaximumSize(cfStringGetLength(cf), cfStringUTF8)+1)
	if !cfStringGetCString(cf, &buf[0], len(buf), cfStringUTF8) {
		return "", errors.New("output: converting a device's string failed")
	}
	for i, c := range buf {
		if c == 0 {
			return string(buf[:i]), nil
		}
	}
	return string(buf), nil
}

func fourCC(sel uint32) string {
	return string([]byte{byte(sel >> 24), byte(sel >> 16), byte(sel >> 8), byte(sel)})
}

func systemDevices() ([]Info, error) {
	if err := load(); err != nil {
		return nil, err
	}
	ids, err := getArray[uint32](systemObject, addrDevices)
	if err != nil {
		return nil, err
	}
	var infos []Info
	for _, id := range ids {
		streams, err := getArray[uint32](id, propertyAddress{propStreams, scopeOutput, 0})
		if err != nil || len(streams) == 0 {
			continue
		}
		uid, err := getString(id, propUID)
		if err != nil || uid == "" {
			continue
		}
		name, err := getString(id, propName)
		if err != nil {
			continue
		}
		infos = append(infos, Info{UID: uid, Name: name})
	}
	return infos, nil
}

// findDevice returns the output device with uid, or the system default
// output for "".
func findDevice(uid string) (uint32, string, error) {
	if uid == "" {
		id, err := defaultOutput()
		if err != nil {
			return 0, "", err
		}
		uid, err := getString(id, propUID)
		return id, uid, err
	}
	ids, err := getArray[uint32](systemObject, addrDevices)
	if err != nil {
		return 0, "", err
	}
	for _, id := range ids {
		if u, err := getString(id, propUID); err == nil && u == uid {
			return id, uid, nil
		}
	}
	return 0, "", fmt.Errorf("output: no audio device %q", uid)
}

func defaultOutput() (uint32, error) {
	var id uint32
	if err := getProperty(systemObject, addrDefaultOutput, &id); err != nil {
		return 0, err
	}
	if id == 0 {
		return 0, errors.New("output: there is no default audio output")
	}
	return id, nil
}

func alive(id uint32) bool {
	var v uint32
	return getProperty(id, addrAlive, &v) == nil && v != 0
}

func nominalRate(id uint32) (float64, error) {
	var r float64
	err := getProperty(id, addrNominalRate, &r)
	return r, err
}

// matchingRate returns the lowest rate the device offers that is at least
// rate, or its highest if it offers none.
func matchingRate(id uint32, rate int) (float64, error) {
	ranges, err := getArray[valueRange](id, propertyAddress{propAvailableRates, scopeGlobal, 0})
	if err != nil {
		return 0, err
	}
	want := float64(rate)
	best, highest := 0.0, 0.0
	for _, r := range ranges {
		highest = max(highest, r.max)
		switch {
		case r.min <= want && want <= r.max:
			return want, nil
		case r.min > want && (best == 0 || r.min < best):
			best = r.min
		}
	}
	if best == 0 {
		best = highest
	}
	if best == 0 {
		return 0, errors.New("output: the device offers no sample rate")
	}
	return best, nil
}

// setNominalRate sets the device's rate and waits until it reports it.
func setNominalRate(id uint32, rate float64) error {
	if st := audioObjectSetPropertyData(id, &addrNominalRate, 0, 0, 8, unsafe.Pointer(&rate)); st != 0 {
		return fmt.Errorf("output: setting the device's sample rate failed (OSStatus %d)", st)
	}
	for deadline := time.Now().Add(rateSettles); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if r, err := nominalRate(id); err == nil && r == rate {
			return nil
		}
	}
	return fmt.Errorf("output: the device did not take the sample rate %g", rate)
}
