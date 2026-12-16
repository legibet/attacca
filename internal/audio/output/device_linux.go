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

// Linux plays through one PulseAudio stream on libpulse's threaded main
// loop. PipeWire's pulse server serves it as well as PulseAudio does. The
// stream goes to the server's default sink, or to $PULSE_SINK, and plays at
// the rate asked for: the server resamples it, or switches the device's
// rate, as it is configured to. Options.Device and Options.MatchRate do
// not apply.
//
// libpulse's main loop holds a pthread mutex, which only the thread that
// locked it may unlock, so every section under it runs on a locked OS
// thread. Its callbacks run on the loop's own thread, not a realtime one,
// and only wake the goroutine that waits.

type paSampleSpec struct {
	format   int32
	rate     uint32
	channels uint8
}

type paBufferAttr struct {
	maxLength, tLength, preBuf, minReq, fragSize uint32
}

// paTimingInfo is the start of pa_timing_info, read through libpulse's
// pointer, with the fields that are not read left as padding.
type paTimingInfo struct {
	_          [24]byte // timestamp, synchronized_clocks
	sinkUsec   uint64
	_          [24]byte // source_usec, transport_usec, playing, write_index_corrupt
	writeIndex int64
	_          [8]byte // read_index_corrupt
	readIndex  int64
}

const (
	// PA_SAMPLE_FLOAT32LE: native on every architecture Attacca builds for.
	paSampleFloat32NE = 5

	paContextNoAutospawn = 1
	paContextReady       = 4
	paContextFailed      = 5

	paStreamReady  = 2
	paStreamFailed = 3

	paOperationRunning = 0
	paOperationDone    = 1

	paStreamStartCorked       = 0x0001
	paStreamInterpolateTiming = 0x0002
	paStreamAutoTimingUpdate  = 0x0008
	paStreamEarlyRequests     = 0x4000

	paSeekRelative = 0

	frameBytes = Channels * 4
)

const (
	// minReqMillis is the least the server asks for at a time. With early
	// requests it is also the latency the stream asks of the graph, so the
	// server reads no more than this ahead in a cycle: PipeWire runs the
	// graph at the largest power of two quantum within it, 1024 frames at
	// 48 kHz.
	minReqMillis = 25
	// volumeRamp is how long a change of volume takes, and how long the sound
	// fades out before it stops.
	volumeRamp = 30 * time.Millisecond
)

var (
	loadOnce sync.Once
	loadErr  error

	paThreadedMainloopNew     func() uintptr
	paThreadedMainloopFree    func(m uintptr)
	paThreadedMainloopStart   func(m uintptr) int32
	paThreadedMainloopStop    func(m uintptr)
	paThreadedMainloopLock    func(m uintptr)
	paThreadedMainloopUnlock  func(m uintptr)
	paThreadedMainloopGetAPI  func(m uintptr) uintptr
	paContextNew              func(api uintptr, name string) uintptr
	paContextSetStateCallback func(c, cb, user uintptr)
	paContextConnect          func(c uintptr, server *byte, flags int32, api uintptr) int32
	paContextGetState         func(c uintptr) int32
	paContextErrno            func(c uintptr) int32
	paContextDisconnect       func(c uintptr)
	paContextUnref            func(c uintptr)
	paStreamNew               func(c uintptr, name string, ss *paSampleSpec, channelMap uintptr) uintptr
	paStreamSetStateCallback  func(s, cb, user uintptr)
	paStreamConnectPlayback   func(s uintptr, dev *byte, attr *paBufferAttr, flags uint32, volume, sync uintptr) int32
	paStreamGetState          func(s uintptr) int32
	paStreamGetBufferAttr     func(s uintptr) *paBufferAttr
	paStreamWritableSize      func(s uintptr) uintptr
	paStreamBeginWrite        func(s uintptr, data *unsafe.Pointer, n *uintptr) int32
	paStreamWrite             func(s uintptr, data unsafe.Pointer, n, free uintptr, offset int64, seek int32) int32
	paStreamDrain             func(s, cb, user uintptr) uintptr
	paStreamCork              func(s uintptr, cork int32, cb, user uintptr) uintptr
	paStreamFlush             func(s, cb, user uintptr) uintptr
	paStreamUpdateTimingInfo  func(s, cb, user uintptr) uintptr
	paStreamGetTimingInfo     func(s uintptr) *paTimingInfo
	paStreamGetTime           func(s uintptr, usec *uint64) int32
	paStreamDisconnect        func(s uintptr) int32
	paStreamUnref             func(s uintptr)
	paOperationGetState       func(o uintptr) int32
	paOperationUnref          func(o uintptr)
	paStrerror                func(err int32) string

	// The callbacks of every device, made once: purego makes a limited
	// number. The user data is the device's key in devices.
	contextStateCB, streamStateCB, wakeCB uintptr
)

var (
	devices sync.Map // key → *paDevice, for the callbacks
	lastKey atomic.Uintptr
)

func load() error {
	loadOnce.Do(func() {
		lib, err := purego.Dlopen("libpulse.so.0", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			loadErr = err
			return
		}
		purego.RegisterLibFunc(&paThreadedMainloopNew, lib, "pa_threaded_mainloop_new")
		purego.RegisterLibFunc(&paThreadedMainloopFree, lib, "pa_threaded_mainloop_free")
		purego.RegisterLibFunc(&paThreadedMainloopStart, lib, "pa_threaded_mainloop_start")
		purego.RegisterLibFunc(&paThreadedMainloopStop, lib, "pa_threaded_mainloop_stop")
		purego.RegisterLibFunc(&paThreadedMainloopLock, lib, "pa_threaded_mainloop_lock")
		purego.RegisterLibFunc(&paThreadedMainloopUnlock, lib, "pa_threaded_mainloop_unlock")
		purego.RegisterLibFunc(&paThreadedMainloopGetAPI, lib, "pa_threaded_mainloop_get_api")
		purego.RegisterLibFunc(&paContextNew, lib, "pa_context_new")
		purego.RegisterLibFunc(&paContextSetStateCallback, lib, "pa_context_set_state_callback")
		purego.RegisterLibFunc(&paContextConnect, lib, "pa_context_connect")
		purego.RegisterLibFunc(&paContextGetState, lib, "pa_context_get_state")
		purego.RegisterLibFunc(&paContextErrno, lib, "pa_context_errno")
		purego.RegisterLibFunc(&paContextDisconnect, lib, "pa_context_disconnect")
		purego.RegisterLibFunc(&paContextUnref, lib, "pa_context_unref")
		purego.RegisterLibFunc(&paStreamNew, lib, "pa_stream_new")
		purego.RegisterLibFunc(&paStreamSetStateCallback, lib, "pa_stream_set_state_callback")
		purego.RegisterLibFunc(&paStreamConnectPlayback, lib, "pa_stream_connect_playback")
		purego.RegisterLibFunc(&paStreamGetState, lib, "pa_stream_get_state")
		purego.RegisterLibFunc(&paStreamGetBufferAttr, lib, "pa_stream_get_buffer_attr")
		purego.RegisterLibFunc(&paStreamWritableSize, lib, "pa_stream_writable_size")
		purego.RegisterLibFunc(&paStreamBeginWrite, lib, "pa_stream_begin_write")
		purego.RegisterLibFunc(&paStreamWrite, lib, "pa_stream_write")
		purego.RegisterLibFunc(&paStreamDrain, lib, "pa_stream_drain")
		purego.RegisterLibFunc(&paStreamCork, lib, "pa_stream_cork")
		purego.RegisterLibFunc(&paStreamFlush, lib, "pa_stream_flush")
		purego.RegisterLibFunc(&paStreamUpdateTimingInfo, lib, "pa_stream_update_timing_info")
		purego.RegisterLibFunc(&paStreamGetTimingInfo, lib, "pa_stream_get_timing_info")
		purego.RegisterLibFunc(&paStreamGetTime, lib, "pa_stream_get_time")
		purego.RegisterLibFunc(&paStreamDisconnect, lib, "pa_stream_disconnect")
		purego.RegisterLibFunc(&paStreamUnref, lib, "pa_stream_unref")
		purego.RegisterLibFunc(&paOperationGetState, lib, "pa_operation_get_state")
		purego.RegisterLibFunc(&paOperationUnref, lib, "pa_operation_unref")
		purego.RegisterLibFunc(&paStrerror, lib, "pa_strerror")
		contextStateCB = purego.NewCallback(func(c, key uintptr) {
			if d, ok := devices.Load(key); ok {
				d.(*paDevice).notify(paContextGetState(c) >= paContextFailed)
			}
		})
		streamStateCB = purego.NewCallback(func(s, key uintptr) {
			if d, ok := devices.Load(key); ok {
				d.(*paDevice).notify(paStreamGetState(s) >= paStreamFailed)
			}
		})
		// An operation's end: (s, success, key). An operation the server
		// refused leaves the stream in a state not known.
		wakeCB = purego.NewCallback(func(_ uintptr, success int32, key uintptr) {
			if d, ok := devices.Load(key); ok {
				d.(*paDevice).notify(success == 0)
			}
		})
	})
	return loadErr
}

// A paDevice is one playback stream. Frames are numbered from Open as they
// are written, and frame n sits at index n+shift of the stream, the
// server's count of frames in it; time is counted in the same index. A
// segment is a stretch of frames at consecutive indexes, from frame segAt
// on; a new one begins where a run begins after a drain and where Pause
// puts back what it took out.
//
// What PipeWire does, as measured, and where PulseAudio differs, by its
// source:
//   - Corked, the stream stops at once, at the edge of a quantum, and plays
//     on from the next frame when uncorked: nothing lost or repeated, and
//     a click. Flushed, the same click. PulseAudio rewinds what the sink
//     had mixed and not played, and plays it after the uncork.
//   - Run dry by a late writer, it holds what is left and plays it, and
//     the rest, when more come: nothing lost or repeated, and the read
//     index, so the time, stands still meanwhile. PipeWire holds back the
//     frames short of a quantum; PulseAudio waits until prebuf is queued.
//   - Drained, PipeWire plays the last frames short of a quantum padded
//     with silence to a whole one, and its read index runs that far past
//     the write index: the next frames must be written at the read index
//     or their start is lost. PulseAudio's read index stops at the write
//     index. On both, a drain left pending ends at the stream's next run
//     dry, which is why it is waited out before a new run or a flush.
//   - The stream's own volume steps at the edge of a quantum, without a
//     ramp, and WirePlumber saves it per application.
//
// So the gain is applied here, and every fade and change of volume is made
// by writing the queued frames again from a little past the read index,
// which the server takes in place of what it held: the listener hears a
// change of volume about 50 ms after it is made. The time is libpulse's
// interpolated stream time. On PipeWire it runs a few milliseconds past
// the read index when the stream runs dry, then waits for it; on
// PulseAudio, while playing, it is at or behind the read index and never
// goes back for the life of the stream.
type paDevice struct {
	key    uintptr
	loop   uintptr
	ctx    uintptr
	events *eventSender
	wake   chan struct{} // Resume, Close or a change of state
	done   chan struct{} // an operation's end or a change of state
	lost   atomic.Bool

	mu      sync.Mutex
	s       uintptr
	rate    int
	minReq  int64 // frames
	ramp    int64 // frames
	hist    []float32
	written int64 // frames written since Open
	sw      int64 // the stream's write index
	shift   int64
	segAt   int64
	from    int64 // the first frame since Open, Reopen or Flush
	synced  bool  // shift and sw are the server's; false until the next Write after a drain or flush
	running bool  // the run has started: the stream plays unless paused
	paused  bool
	drained bool    // Drain was called in this run
	drain   uintptr // the pending drain operation
	over    time.Time
	t       int64 // the stream time read last, in frames
	last    int64 // Position returned last
	volFrom float32
	volTo   float32
	volAt   int64 // the frame where the change of volume starts
	fadeAt  int64 // the frame where the sound fades in again after a pause
	closed  bool
	err     error
}

func openSystem(_ Options, rate int) (Device, error) {
	if err := load(); err != nil {
		return nil, err
	}
	d := &paDevice{
		key:     lastKey.Add(1),
		events:  newEventSender(),
		wake:    make(chan struct{}, 1),
		done:    make(chan struct{}, 1),
		volFrom: 1,
		volTo:   1,
	}
	devices.Store(d.key, d)
	d.loop = paThreadedMainloopNew()
	if d.loop == 0 {
		devices.Delete(d.key)
		return nil, errors.New("output: making the PulseAudio main loop failed")
	}
	d.lock()
	d.ctx = paContextNew(paThreadedMainloopGetAPI(d.loop), "Attacca")
	if d.ctx == 0 {
		d.unlock()
		d.Close()
		return nil, errors.New("output: making a PulseAudio context failed")
	}
	paContextSetStateCallback(d.ctx, contextStateCB, d.key)
	ok := paContextConnect(d.ctx, nil, paContextNoAutospawn, 0) >= 0 && paThreadedMainloopStart(d.loop) >= 0
	d.unlock()
	if !ok {
		err := d.paError("connecting to the sound server")
		d.Close()
		return nil, err
	}
	for {
		d.lock()
		st := paContextGetState(d.ctx)
		d.unlock()
		if st == paContextReady {
			break
		}
		if st >= paContextFailed {
			err := d.paError("connecting to the sound server")
			d.Close()
			return nil, err
		}
		<-d.done
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.openStream(rate); err != nil {
		d.closeLocked()
		return nil, err
	}
	return d, nil
}

// openStream makes the stream for audio at rate, corked, and waits until it
// is ready.
func (d *paDevice) openStream(rate int) error {
	d.rate = rate
	d.minReq = int64(rate * minReqMillis / 1000)
	d.ramp = int64(rate) * int64(volumeRamp/time.Millisecond) / 1000
	spec := paSampleSpec{format: paSampleFloat32NE, rate: uint32(rate), channels: Channels}
	attr := paBufferAttr{
		maxLength: ^uint32(0),
		tLength:   uint32(rate * fillMillis / 1000 * frameBytes),
		// One request: PulseAudio waits for this much at every uncork,
		// unless draining, and every time the stream runs dry; its default,
		// tlength - minreq, held a resumed or late run back until 225 ms
		// were queued again. Not 0: an empty stream would then play
		// silence in place of the frames still to come.
		preBuf:   uint32(d.minReq * frameBytes),
		minReq:   uint32(d.minReq * frameBytes),
		fragSize: ^uint32(0),
	}
	d.lock()
	d.s = paStreamNew(d.ctx, "Playback", &spec, 0)
	ok := d.s != 0
	if ok {
		paStreamSetStateCallback(d.s, streamStateCB, d.key)
		ok = paStreamConnectPlayback(d.s, nil, &attr, paStreamStartCorked|paStreamInterpolateTiming|paStreamAutoTimingUpdate|paStreamEarlyRequests, 0, 0) >= 0
	}
	d.unlock()
	if !ok {
		return d.fail(d.paError("opening a playback stream"))
	}
	for {
		d.lock()
		st := paStreamGetState(d.s)
		d.unlock()
		if st == paStreamReady {
			break
		}
		if st >= paStreamFailed {
			return d.fail(d.paError("opening a playback stream"))
		}
		<-d.done
	}
	d.lock()
	tlength := int64(0)
	if a := paStreamGetBufferAttr(d.s); a != nil {
		tlength = int64(a.tLength) / frameBytes
	}
	d.unlock()
	if tlength == 0 {
		return d.fail(errors.New("output: the playback stream has no buffer"))
	}
	// The server holds no more than its target length, which it raises when
	// the graph's quantum grows: twice that is kept for writing again.
	d.hist = make([]float32, 2*tlength*Channels)
	d.written, d.sw, d.shift, d.segAt, d.from = 0, 0, 0, 0, 0
	d.synced, d.running, d.paused, d.drained = true, false, false, false
	d.over = time.Time{}
	d.t, d.last = 0, 0
	d.volFrom, d.volAt, d.fadeAt = d.volTo, 0, -d.ramp
	return nil
}

// closeStream disconnects the stream, after which none of its callbacks run.
func (d *paDevice) closeStream() {
	if d.s == 0 {
		return
	}
	d.lock()
	if d.drain != 0 {
		paOperationUnref(d.drain)
		d.drain = 0
	}
	paStreamSetStateCallback(d.s, 0, 0)
	paStreamDisconnect(d.s)
	paStreamUnref(d.s)
	d.unlock()
	d.s = 0
}

func (d *paDevice) lock() {
	runtime.LockOSThread()
	paThreadedMainloopLock(d.loop)
}

func (d *paDevice) unlock() {
	paThreadedMainloopUnlock(d.loop)
	runtime.UnlockOSThread()
}

// notify wakes whoever waits on the device, and reports it lost when the
// stream or the connection failed. It runs on the main loop's thread.
func (d *paDevice) notify(failed bool) {
	if failed {
		d.lost.Store(true)
		d.events.send(Lost)
	}
	select {
	case d.wake <- struct{}{}:
	default:
	}
	select {
	case d.done <- struct{}{}:
	default:
	}
}

func (d *paDevice) paError(doing string) error {
	d.lock()
	defer d.unlock()
	return fmt.Errorf("output: %s failed: %s", doing, paStrerror(paContextErrno(d.ctx)))
}

// fail keeps the first error and reports the device lost.
func (d *paDevice) fail(err error) error {
	if err != nil && d.err == nil {
		d.err = err
		d.lost.Store(true)
		d.events.send(Lost)
	}
	return err
}

// check returns the error that ends the device's use, if there is one.
func (d *paDevice) check() error {
	switch {
	case d.closed:
		return ErrClosed
	case d.err != nil:
		return d.err
	case d.lost.Load():
		return errLost
	}
	return nil
}

// await waits for the operation o to end and releases it. An operation
// ends, cancelled, when the connection fails.
func (d *paDevice) await(o uintptr) error {
	if o == 0 {
		return d.fail(d.paError("an operation on the stream"))
	}
	for {
		d.lock()
		st := paOperationGetState(o)
		d.unlock()
		if st != paOperationRunning {
			break
		}
		<-d.done
	}
	d.lock()
	paOperationUnref(o)
	d.unlock()
	return d.check()
}

// cork corks or uncorks the stream without waiting for the server.
func (d *paDevice) cork(on bool) {
	b := int32(0)
	if on {
		b = 1
	}
	d.lock()
	if o := paStreamCork(d.s, b, 0, 0); o != 0 {
		paOperationUnref(o)
	}
	d.unlock()
}

// indexes asks the server for its read and write indexes, in frames.
func (d *paDevice) indexes() (read, write int64, err error) {
	d.lock()
	o := paStreamUpdateTimingInfo(d.s, wakeCB, d.key)
	d.unlock()
	if err := d.await(o); err != nil {
		return 0, 0, err
	}
	d.lock()
	defer d.unlock()
	ti := paStreamGetTimingInfo(d.s)
	if ti == nil {
		return 0, 0, d.fail(errors.New("output: the stream's timing is unknown"))
	}
	return ti.readIndex / frameBytes, ti.writeIndex / frameBytes, nil
}

// gain returns the gain of frame n: its volume, times the fade in after a
// pause.
func (d *paDevice) gain(n int64) float32 {
	g := d.volume(n)
	if k := n - d.fadeAt; k >= 0 && k < d.ramp {
		g *= float32(k) / float32(d.ramp)
	}
	return g
}

// send writes frames [from, to) to the stream at index at, with their
// gains, and fading them out to silence when fade. Writing at an index
// before the write index takes the place of what the stream held from
// there; libpulse and the server both count it so, and request no more for
// it.
func (d *paDevice) send(from, to, at int64, fade bool) error {
	c := int64(len(d.hist) / Channels)
	offset := (at - d.sw) * frameBytes
	d.lock()
	defer d.unlock()
	for n := from; n < to; {
		var buf unsafe.Pointer
		size := uintptr((to - n) * frameBytes)
		if paStreamBeginWrite(d.s, &buf, &size) < 0 {
			return d.fail(errors.New("output: writing to the stream failed"))
		}
		k := min(int64(size)/frameBytes, to-n)
		out := unsafe.Slice((*float32)(buf), k*Channels)
		for i := range k {
			g := d.gain(n + i)
			if fade {
				g *= float32(to-n-i-1) / float32(to-from)
			}
			j := (n + i) % c * Channels
			l, r := d.hist[j], d.hist[j+1]
			if g != 1 {
				l, r = l*g, r*g
			}
			out[2*i], out[2*i+1] = l, r
		}
		if paStreamWrite(d.s, buf, uintptr(k*frameBytes), 0, offset, paSeekRelative) < 0 {
			return d.fail(errors.New("output: writing to the stream failed"))
		}
		offset = 0
		n += k
	}
	d.sw = at + to - from
	return nil
}

// sendSilence writes frames of silence at the write index.
func (d *paDevice) sendSilence(frames int64) error {
	d.lock()
	defer d.unlock()
	for left := frames; left > 0; {
		var buf unsafe.Pointer
		size := uintptr(left * frameBytes)
		if paStreamBeginWrite(d.s, &buf, &size) < 0 {
			return d.fail(errors.New("output: writing to the stream failed"))
		}
		k := min(int64(size)/frameBytes, left)
		clear(unsafe.Slice((*float32)(buf), k*Channels))
		if paStreamWrite(d.s, buf, uintptr(k*frameBytes), 0, 0, paSeekRelative) < 0 {
			return d.fail(errors.New("output: writing to the stream failed"))
		}
		left -= k
	}
	d.sw += frames
	return nil
}

// segment makes frame n and those after it go at the first index that the
// server has not read and the time has not passed, and not before at. A
// drain leaves PipeWire's read index past the write index, a flush leaves
// it before, and the time, interpolated, may have run a few milliseconds
// past PipeWire's read index where the stream ran dry: frames written
// behind the read index are not played, and frames behind the time would
// count as heard.
func (d *paDevice) segment(n, at int64) error {
	read, write, err := d.indexes()
	if err != nil {
		return err
	}
	d.sw = write
	d.shift = max(read, d.time(), at) - n
	d.segAt = n
	d.synced = true
	d.over = time.Time{}
	return nil
}

// time returns the stream's time in frames, or the time read last when
// libpulse cannot say, as just after a cork or a flush.
func (d *paDevice) time() int64 {
	var usec uint64
	d.lock()
	if paStreamGetTime(d.s, &usec) == 0 {
		d.t = int64(usec) * int64(d.rate) / 1e6
	}
	d.unlock()
	return d.t
}

func (d *paDevice) Rate() int { return d.rate }

func (d *paDevice) Events() <-chan Event { return d.events.ch }

func (d *paDevice) Write(p []float32) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	c := int64(len(d.hist) / Channels)
	for len(p) > 0 {
		if err := d.check(); err != nil {
			return err
		}
		// What is written now goes after a drained run, once it has played.
		d.awaitDrain()
		if !d.synced {
			if err := d.segment(d.written, 0); err != nil {
				return err
			}
		}
		d.lock()
		size := paStreamWritableSize(d.s)
		d.unlock()
		if size == ^uintptr(0) {
			return d.fail(errors.New("output: the stream failed"))
		}
		k := min(int64(size)/frameBytes, int64(len(p)/Channels))
		if k == 0 {
			// Full: the server makes room as it plays.
			d.start()
			paused := d.paused
			d.mu.Unlock()
			if paused {
				<-d.wake
			} else {
				// The server takes at most minReq at a time, so sleep that
				// long. Waiting on libpulse's write requests instead, each a
				// call from C into Go, woke the process 1,300 to 1,500 times a
				// second against 300 to 400 (PipeWire 1.6, 44.1 to 192 kHz).
				time.Sleep(time.Duration(d.minReq) * time.Second / time.Duration(d.rate))
			}
			d.mu.Lock()
			continue
		}
		for i := range k {
			j := (d.written + i) % c * Channels
			d.hist[j], d.hist[j+1] = p[2*i], p[2*i+1]
		}
		if err := d.send(d.written, d.written+k, d.shift+d.written, false); err != nil {
			return err
		}
		d.written += k
		d.drained = false
		p = p[k*Channels:]
		if k == int64(size)/frameBytes {
			d.start()
		}
	}
	return nil
}

func (d *paDevice) Drain() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.check() != nil || d.drain != 0 || !d.synced || d.written == d.segAt {
		return
	}
	d.drained = true
	d.start()
	d.startDrain()
}

// start starts the run, unless it has started or the device is paused.
func (d *paDevice) start() {
	if !d.running && !d.paused {
		d.running = true
		d.cork(false)
	}
}

// startDrain asks the server to play what the stream holds to its end.
func (d *paDevice) startDrain() {
	d.lock()
	d.drain = paStreamDrain(d.s, wakeCB, d.key)
	d.unlock()
	if d.drain == 0 {
		_ = d.fail(errors.New("output: draining the stream failed"))
	}
}

// finishDrain reports whether the pending drain has ended. Then the run is
// over: it is heard to its end once the sink's latency has passed, and the
// next frames begin a new run, from the read index. A drain cancelled or
// refused heard nothing to its end: the device is lost.
func (d *paDevice) finishDrain() bool {
	d.lock()
	state := paOperationGetState(d.drain)
	var latency time.Duration
	if state != paOperationRunning {
		paOperationUnref(d.drain)
		if ti := paStreamGetTimingInfo(d.s); ti != nil {
			latency = time.Duration(ti.sinkUsec) * time.Microsecond
		}
	}
	d.unlock()
	if state == paOperationRunning {
		return false
	}
	d.drain = 0
	if state != paOperationDone || d.lost.Load() {
		_ = d.fail(errors.New("output: draining the stream failed"))
		return true
	}
	d.over = time.Now().Add(latency)
	d.synced = false
	d.running = false
	d.cork(true)
	return true
}

// awaitDrain waits until the pending drain, if there is one, has ended.
func (d *paDevice) awaitDrain() {
	for d.drain != 0 && !d.finishDrain() {
		d.mu.Unlock()
		<-d.done
		d.mu.Lock()
	}
}

func (d *paDevice) Position() int64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed || d.s == 0 {
		return d.last
	}
	if d.drain != 0 {
		d.finishDrain()
	}
	var pos int64
	if !d.over.IsZero() && !time.Now().Before(d.over) {
		pos = d.written
	} else {
		pos = min(max(d.time()-d.shift, d.segAt), d.written)
	}
	d.last = max(d.last, pos-d.from)
	return d.last
}

// stop fades out what plays and corks the stream once the fade has been
// read, keeping the frames after the fade. It returns the first of them.
// The fade starts minReq past the read index, where the server is sure not
// to have read yet when the frames come.
func (d *paDevice) stop() (int64, error) {
	read, _, err := d.indexes()
	if err != nil {
		return 0, err
	}
	c := int64(len(d.hist) / Channels)
	from := min(max(read+d.minReq-d.shift, d.segAt, d.written-c), d.written)
	end := min(from+d.ramp, d.written)
	// When the server holds nothing past where the fade would start, the
	// rest plays out.
	if end > from {
		if err := d.send(from, end, d.shift+from, true); err != nil {
			return 0, err
		}
	}
	if d.drain != 0 {
		// The stream runs dry after the fade, which ends the drain.
		d.awaitDrain()
		return end, d.check()
	}
	// Silence after the fade keeps the stream from running dry before the
	// cork, which would end a drain.
	if err := d.sendSilence(2 * d.minReq); err != nil {
		return 0, err
	}
	wait := time.Duration(d.shift+end-read+d.minReq) * time.Second / time.Duration(d.rate)
	d.mu.Unlock()
	time.Sleep(wait)
	d.mu.Lock()
	d.lock()
	o := paStreamCork(d.s, 1, wakeCB, d.key)
	d.unlock()
	return end, d.await(o)
}

// Pause fades out and corks the stream, then writes the frames after the
// fade again, fading in, to play from where the fade ended: around the
// pause, 30 ms of frames are heard faded out and 30 ms faded in. Nothing
// is lost or repeated.
func (d *paDevice) Pause() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.check() != nil || d.paused {
		return
	}
	d.paused = true
	if !d.running {
		return
	}
	drained := d.drained
	end, err := d.stop()
	if err != nil {
		return
	}
	if end == d.written {
		if d.over.IsZero() {
			d.over = time.Now()
		}
		d.synced, d.running = false, false
		return
	}
	if d.segment(end, d.shift+end) != nil {
		return
	}
	d.fadeAt = end
	if d.send(end, d.written, d.shift+end, false) != nil {
		return
	}
	d.running = true
	if drained && d.drain == 0 {
		d.startDrain()
	}
}

func (d *paDevice) Resume() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.check() != nil || !d.paused {
		return
	}
	d.paused = false
	if d.running || d.drain != 0 {
		d.running = true
		d.cork(false)
	}
	d.notify(false)
}

func (d *paDevice) Flush() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.check() != nil {
		return
	}
	if d.running && !d.paused {
		if _, err := d.stop(); err != nil {
			return
		}
	} else {
		d.lock()
		o := paStreamFlush(d.s, wakeCB, d.key)
		d.unlock()
		if d.await(o) != nil {
			return
		}
		if d.drain != 0 {
			// A pending drain ends only on a stream that plays, now empty.
			d.cork(false)
			d.awaitDrain()
		}
	}
	d.from, d.segAt, d.fadeAt = d.written, d.written, d.written-d.ramp
	d.synced, d.running, d.drained = false, false, false
	d.over = time.Time{}
	d.last = 0
}

func (d *paDevice) SetVolume(gain float64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	g := float32(min(max(gain, 0), 1))
	if d.check() != nil || g == d.volTo {
		return
	}
	playing := d.running && !d.paused
	if !d.synced || d.written == d.segAt {
		d.volFrom, d.volTo, d.volAt = g, g, d.written
		return
	}
	read, _, err := d.indexes()
	if err != nil {
		return
	}
	c := int64(len(d.hist) / Channels)
	margin := int64(0)
	if playing {
		margin = d.minReq
	}
	from := min(max(read+margin-d.shift, d.segAt, d.written-c), d.written)
	d.volFrom, d.volTo, d.volAt = d.volume(from), g, from
	if !playing {
		d.volFrom = g
	}
	if from < d.written {
		_ = d.send(from, d.written, d.shift+from, false) // a failure ends the device's use
	}
}

// volume returns the volume of frame n, changing over a ramp from volAt.
func (d *paDevice) volume(n int64) float32 {
	if k := n - d.volAt; k < d.ramp {
		return d.volFrom + (d.volTo-d.volFrom)*float32(max(k, 0))/float32(d.ramp)
	}
	return d.volTo
}

func (d *paDevice) Reopen(rate int) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.check(); err != nil {
		return err
	}
	if d.running && !d.paused {
		if _, err := d.stop(); err != nil {
			return err
		}
	}
	d.closeStream()
	return d.openStream(rate)
}

func (d *paDevice) Close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.closeLocked()
}

func (d *paDevice) closeLocked() {
	if d.closed {
		return
	}
	if d.check() == nil && d.running && !d.paused {
		_, _ = d.stop() // the device ends either way
	}
	d.closed = true
	d.closeStream()
	if d.ctx != 0 {
		d.lock()
		paContextSetStateCallback(d.ctx, 0, 0)
		paContextDisconnect(d.ctx)
		paContextUnref(d.ctx)
		d.unlock()
	}
	// Not under the loop's lock: stop waits for its thread to end.
	paThreadedMainloopStop(d.loop)
	paThreadedMainloopFree(d.loop)
	devices.Delete(d.key)
	d.notify(false)
}

// Linux offers no choice of device: the server's default sink is used.
func systemDevices() ([]Info, error) { return nil, nil }
