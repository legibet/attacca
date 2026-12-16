package output

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"
)

// Windows plays through WASAPI in shared mode on the system's default
// output, at the rate of the system's mix, so the engine resamples each
// track to it. Options.Device and Options.MatchRate do not apply.
//
// Every call on the audio client is made by the device's goroutine, on a
// thread of its own in COM's multithreaded apartment. It wakes each period
// of the audio engine (10 ms), gives the client's buffer, about 30 ms, the
// next frames of the device's ring at their gain, and reads the client's
// clock. The methods of the Device change the ring and the state under mu
// and wake it: they make no COM call, so they may run on any thread, the
// window's included.

type guid struct {
	data1        uint32
	data2, data3 uint16
	data4        [8]byte
}

type waveFormatExtensible struct {
	formatTag      uint16
	channels       uint16
	samplesPerSec  uint32
	avgBytesPerSec uint32
	blockAlign     uint16
	bitsPerSample  uint16
	size           uint16
	validBits      uint16
	channelMask    uint32
	subFormat      guid
}

var (
	clsidMMDeviceEnumerator  = guid{0xbcde0395, 0xe52f, 0x467c, [8]byte{0x8e, 0x3d, 0xc4, 0x57, 0x92, 0x91, 0x69, 0x2e}}
	iidIUnknown              = guid{0x00000000, 0x0000, 0x0000, [8]byte{0xc0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
	iidIMMDeviceEnumerator   = guid{0xa95664d2, 0x9614, 0x4f35, [8]byte{0xa7, 0x46, 0xde, 0x8d, 0xb6, 0x36, 0x17, 0xe6}}
	iidIMMNotificationClient = guid{0x7991eec9, 0x7e89, 0x4d85, [8]byte{0x83, 0x90, 0x6c, 0x70, 0x3c, 0xec, 0x60, 0xc0}}
	iidIAudioClient          = guid{0x1cb9ad4c, 0xdbfa, 0x4c32, [8]byte{0xb1, 0x78, 0xc2, 0xf5, 0x68, 0xa7, 0x03, 0xb2}}
	iidIAudioRenderClient    = guid{0xf294acfc, 0x3146, 0x4483, [8]byte{0xa7, 0xbf, 0xad, 0xdc, 0xa7, 0xc2, 0x60, 0xe2}}
	iidIAudioClock           = guid{0xcd63314f, 0x3fba, 0x4a1b, [8]byte{0x81, 0x2c, 0xef, 0x96, 0x35, 0x87, 0x28, 0xe7}}
	ksDataFormatSubtypeFloat = guid{0x00000003, 0x0000, 0x0010, [8]byte{0x80, 0x00, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71}}

	ole32                      = syscall.NewLazyDLL("ole32.dll")
	kernel32                   = syscall.NewLazyDLL("kernel32.dll")
	procCoInitializeEx         = ole32.NewProc("CoInitializeEx")
	procCoUninitialize         = ole32.NewProc("CoUninitialize")
	procCoCreateInstance       = ole32.NewProc("CoCreateInstance")
	procCoTaskMemFree          = ole32.NewProc("CoTaskMemFree")
	procCreateEventW           = kernel32.NewProc("CreateEventW")
	procSetEvent               = kernel32.NewProc("SetEvent")
	procWaitForMultipleObjects = kernel32.NewProc("WaitForMultipleObjects")
)

const (
	coinitMultithreaded = 0
	clsctxAll           = 0x17

	eRender  = 0
	eConsole = 0

	deviceStateActive = 1

	waveFormatExtensibleTag = 0xfffe
	speakerFrontLeft        = 0x1
	speakerFrontRight       = 0x2

	audclntShareModeShared          = 0
	audclntStreamFlagsLoopback      = 0x00020000
	audclntStreamFlagsEventCallback = 0x00040000
	audclntStreamFlagsNoPersist     = 0x00080000
	audclntStreamFlagsAutoConvert   = 0x80000000

	eNotFound     = 0x80070490
	eNoInterface  = 0x80004002
	infinite      = 0xffffffff
	reftimeMillis = 10_000 // REFERENCE_TIME, in 100 ns, per millisecond

	// clientMillis is the length of the client's buffer, which the
	// goroutine keeps full: a change of gain is heard about this long after
	// it is made, and the audio engine's latency after that.
	clientMillis = 30
	// rampMillis is how long a change of volume takes, and how long the
	// sound fades out before it stops and in when it goes on.
	rampMillis = 30
)

// call calls method i of the COM interface obj. Pointers converted to
// uintptr in its arguments stay valid until it returns.
//
//go:uintptrescapes
func call(obj uintptr, i int, args ...uintptr) uintptr {
	vtbl := *(*uintptr)(native(obj))
	method := *(*uintptr)(native(vtbl + uintptr(i)*unsafe.Sizeof(uintptr(0))))
	r, _, _ := syscall.SyscallN(method, append([]uintptr{obj}, args...)...)
	return r
}

// native converts an address that Windows gave to a pointer.
func native(addr uintptr) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Pointer(&addr)) }

func failed(hr uintptr) bool { return int32(uint32(hr)) < 0 }

func hresult(what string, hr uintptr) error {
	return fmt.Errorf("output: %s failed (HRESULT %#08x)", what, uint32(hr))
}

func release(obj uintptr) {
	if obj != 0 {
		call(obj, 2)
	}
}

// utf16At reads the string that Windows gave at p.
func utf16At(p uintptr) string {
	if p == 0 {
		return ""
	}
	n := 0
	for *(*uint16)(native(p + uintptr(2*n))) != 0 {
		n++
	}
	return syscall.UTF16ToString(unsafe.Slice((*uint16)(native(p)), n))
}

// A wsDevice is one shared-mode stream. Frames are numbered from Open as
// they are written, from zero again at Flush and Reopen. The client's
// stream index counts the frames given to it since it was last reset,
// silence included, and its clock names the index heard; runs map indexes
// to frames.
type wsDevice struct {
	events *eventSender
	lost   atomic.Bool   // the device went, as the system told
	wake   uintptr       // an event that wakes the goroutine
	buffer uintptr       // the client's event: it has room
	exited chan struct{} // the goroutine has ended

	// Set by the goroutine before Open returns.
	enumerator, device, client, render, clock uintptr
	notifier                                  *notifier
	id                                        string
	rate                                      int
	frames                                    int64  // the client's buffer
	freq                                      uint64 // the clock's units per second
	ramp                                      int64  // frames
	lead                                      int64  // the audio engine's period, in frames

	mu       sync.Mutex
	cond     sync.Cond // the goroutine served, or the state changed
	ring     []float32 // the frames written and not yet given, queued from head
	head     int64
	queued   int64
	written  int64
	given    int64 // frames given to the client: written - queued
	heard    int64
	stream   int64 // the client's stream index
	runs     []run // the stretches given and not yet all heard
	started  bool  // the run has begun: it plays unless paused
	running  bool  // the client runs
	paused   bool
	stopping bool // Flush, Reopen or Close fades out and stops the client
	cut      bool // Pause faded the sound out: it fades in at Resume
	fadeOut  int64
	fadeLen  int64
	fadeIn   int64 // frames of the fade in given, ramp when there is none
	vol      float32
	volTo    float32
	volStep  float32
	closed   bool
	err      error
}

// A run is frames n to n+k, given at stream indexes from at.
type run struct{ at, n, k int64 }

func openSystem(Options, int) (Device, error) {
	d := &wsDevice{events: newEventSender(), exited: make(chan struct{}), vol: 1, volTo: 1}
	d.cond.L = &d.mu
	ready := make(chan error)
	go d.run(ready)
	if err := <-ready; err != nil {
		<-d.exited
		return nil, err
	}
	return d, nil
}

// run is the device's goroutine: it opens the client, serves it each time
// it or a method wakes it, and releases it at Close.
func (d *wsDevice) run(ready chan<- error) {
	defer close(d.exited)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if hr, _, _ := procCoInitializeEx.Call(0, coinitMultithreaded); failed(hr) {
		ready <- hresult("CoInitializeEx", hr)
		return
	}
	defer procCoUninitialize.Call()
	err := d.open()
	defer d.release()
	ready <- err
	if err != nil {
		return
	}
	handles := [2]uintptr{d.wake, d.buffer}
	for {
		procWaitForMultipleObjects.Call(2, uintptr(unsafe.Pointer(&handles[0])), 0, infinite)
		d.mu.Lock()
		if d.closed {
			if d.running {
				call(d.client, 11) // Stop
			}
			d.mu.Unlock()
			return
		}
		if d.err == nil {
			d.fail(d.serve())
		}
		d.cond.Broadcast()
		d.mu.Unlock()
	}
}

func (d *wsDevice) open() error {
	if hr, _, _ := procCoCreateInstance.Call(uintptr(unsafe.Pointer(&clsidMMDeviceEnumerator)), 0, clsctxAll,
		uintptr(unsafe.Pointer(&iidIMMDeviceEnumerator)), uintptr(unsafe.Pointer(&d.enumerator))); failed(hr) {
		return hresult("making the device enumerator", hr)
	}
	if hr := call(d.enumerator, 4, eRender, eConsole, uintptr(unsafe.Pointer(&d.device))); failed(hr) { // GetDefaultAudioEndpoint
		if uint32(hr) == eNotFound {
			return errors.New("output: there is no audio output")
		}
		return hresult("finding the default audio output", hr)
	}
	var id uintptr
	if hr := call(d.device, 5, uintptr(unsafe.Pointer(&id))); failed(hr) { // GetId
		return hresult("reading the audio output's ID", hr)
	}
	d.id = utf16At(id)
	procCoTaskMemFree.Call(id)
	if hr := call(d.device, 3, uintptr(unsafe.Pointer(&iidIAudioClient)), clsctxAll, 0, uintptr(unsafe.Pointer(&d.client))); failed(hr) { // Activate
		return hresult("activating the audio client", hr)
	}
	var mix uintptr
	if hr := call(d.client, 8, uintptr(unsafe.Pointer(&mix))); failed(hr) { // GetMixFormat
		return hresult("reading the mix format", hr)
	}
	m := (*waveFormatExtensible)(native(mix))
	d.rate = int(m.samplesPerSec)
	channels := m.channels
	procCoTaskMemFree.Call(mix)
	f := waveFormatExtensible{
		formatTag:      waveFormatExtensibleTag,
		channels:       Channels,
		samplesPerSec:  uint32(d.rate),
		avgBytesPerSec: uint32(d.rate * Channels * 4),
		blockAlign:     Channels * 4,
		bitsPerSample:  32,
		size:           22,
		validBits:      32,
		channelMask:    speakerFrontLeft | speakerFrontRight,
		subFormat:      ksDataFormatSubtypeFloat,
	}
	flags := uintptr(audclntStreamFlagsEventCallback | audclntStreamFlagsNoPersist)
	if channels != Channels {
		// The rates are the same, so this adds only a channel matrix.
		flags |= audclntStreamFlagsAutoConvert
	}
	if hr := call(d.client, 3, audclntShareModeShared, flags, clientMillis*reftimeMillis, 0, uintptr(unsafe.Pointer(&f)), 0); failed(hr) { // Initialize
		return hresult("opening the audio stream", hr)
	}
	var frames uint32
	if hr := call(d.client, 4, uintptr(unsafe.Pointer(&frames))); failed(hr) { // GetBufferSize
		return hresult("reading the stream's buffer size", hr)
	}
	d.frames = int64(frames)
	if hr := call(d.client, 14, uintptr(unsafe.Pointer(&iidIAudioRenderClient)), uintptr(unsafe.Pointer(&d.render))); failed(hr) { // GetService
		return hresult("getting the render client", hr)
	}
	if hr := call(d.client, 14, uintptr(unsafe.Pointer(&iidIAudioClock)), uintptr(unsafe.Pointer(&d.clock))); failed(hr) {
		return hresult("getting the audio clock", hr)
	}
	if hr := call(d.clock, 3, uintptr(unsafe.Pointer(&d.freq))); failed(hr) { // GetFrequency
		return hresult("reading the clock's frequency", hr)
	}
	for _, h := range []*uintptr{&d.wake, &d.buffer} {
		if *h, _, _ = procCreateEventW.Call(0, 0, 0, 0); *h == 0 {
			return errors.New("output: making an event failed")
		}
	}
	if hr := call(d.client, 13, d.buffer); failed(hr) { // SetEventHandle
		return hresult("setting the stream's event", hr)
	}
	d.ring = make([]float32, d.rate*fillMillis/1000*Channels)
	d.ramp = int64(d.rate * rampMillis / 1000)
	var period int64
	if hr := call(d.client, 9, uintptr(unsafe.Pointer(&period)), 0); failed(hr) { // GetDevicePeriod
		return hresult("reading the audio engine's period", hr)
	}
	d.lead = period * int64(d.rate) / (1000 * reftimeMillis)
	d.fadeIn = d.ramp
	return d.listen()
}

// release releases what open made, in the goroutine's thread.
func (d *wsDevice) release() {
	d.unlisten()
	for _, obj := range []uintptr{d.clock, d.render, d.client, d.device, d.enumerator} {
		release(obj)
	}
	for _, h := range []uintptr{d.wake, d.buffer} {
		if h != 0 {
			_ = syscall.CloseHandle(syscall.Handle(h))
		}
	}
}

// poke wakes the goroutine.
func (d *wsDevice) poke() { procSetEvent.Call(d.wake) }

// fail keeps the first error and reports the device lost.
func (d *wsDevice) fail(err error) {
	if err != nil && d.err == nil {
		d.err = err
		d.events.send(Lost)
	}
}

func (d *wsDevice) check() error {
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

// serve starts the client when the run plays, gives it what it has room
// for and reads its clock. It stops and resets the client when every frame
// given has been heard and no more are to come: the run ran dry, or the
// sound faded out for Pause, Flush, Reopen or Close.
func (d *wsDevice) serve() error {
	if d.lost.Load() {
		return errLost
	}
	if !d.running {
		if !d.started || d.paused {
			return nil
		}
		// The audio engine fades a stream in over its first period as it
		// starts (measured): that period is silence.
		if err := d.give(d.lead); err != nil {
			return err
		}
		if hr := call(d.client, 10); failed(hr) { // Start
			return hresult("starting the audio stream", hr)
		}
		d.running = true
		return nil
	}
	if err := d.give(0); err != nil {
		return err
	}
	if err := d.count(); err != nil {
		return err
	}
	quiet := d.paused || d.stopping
	if d.heard < d.given || d.fadeOut > 0 || !quiet && d.queued > 0 {
		return nil
	}
	if hr := call(d.client, 11); failed(hr) { // Stop
		return hresult("stopping the audio stream", hr)
	}
	if hr := call(d.client, 12); failed(hr) { // Reset
		return hresult("resetting the audio stream", hr)
	}
	d.running, d.stopping = false, false
	d.stream, d.runs = 0, d.runs[:0]
	if d.queued == 0 {
		d.started = false
	}
	return nil
}

// give fills the client's buffer, after lead frames of silence, with the
// ring's frames at their gain, and with silence when there are none or the
// sound has faded out.
func (d *wsDevice) give(lead int64) error {
	var padding uint32
	if hr := call(d.client, 6, uintptr(unsafe.Pointer(&padding))); failed(hr) { // GetCurrentPadding
		return hresult("reading the stream's padding", hr)
	}
	n := d.frames - int64(padding)
	if n <= 0 {
		return nil
	}
	var data unsafe.Pointer
	if hr := call(d.render, 3, uintptr(n), uintptr(unsafe.Pointer(&data))); failed(hr) { // GetBuffer
		return hresult("getting the stream's buffer", hr)
	}
	out := unsafe.Slice((*float32)(data), n*Channels)
	k := d.queued
	if d.paused || d.stopping {
		k = d.fadeOut
	}
	k = min(k, n-lead)
	clear(out[:lead*Channels])
	c := int64(len(d.ring) / Channels)
	for i := range k {
		j := (d.head + i) % c * Channels
		l, r := d.ring[j], d.ring[j+1]
		if g := d.gain(); g != 1 {
			l, r = l*g, r*g
		}
		out[2*(lead+i)], out[2*(lead+i)+1] = l, r
	}
	clear(out[(lead+k)*Channels:])
	if hr := call(d.render, 4, uintptr(n), 0); failed(hr) { // ReleaseBuffer
		return hresult("releasing the stream's buffer", hr)
	}
	if k > 0 {
		if i := len(d.runs) - 1; i >= 0 && d.runs[i].at+d.runs[i].k == d.stream+lead && d.runs[i].n+d.runs[i].k == d.given {
			d.runs[i].k += k
		} else {
			d.runs = append(d.runs, run{d.stream + lead, d.given, k})
		}
	}
	d.head = (d.head + k) % c
	d.queued -= k
	d.given += k
	d.stream += n
	return nil
}

// gain returns the gain of the next frame given, and moves the ramps on.
func (d *wsDevice) gain() float32 {
	if d.vol != d.volTo {
		d.vol += d.volStep
		if (d.volStep > 0) == (d.vol >= d.volTo) {
			d.vol = d.volTo
		}
	}
	g := d.vol
	if d.fadeIn < d.ramp {
		g *= float32(d.fadeIn) / float32(d.ramp)
		d.fadeIn++
	}
	if d.fadeOut > 0 {
		d.fadeOut--
		g *= float32(d.fadeOut) / float32(d.fadeLen)
	}
	return g
}

// count counts the frames given that the clock has passed.
func (d *wsDevice) count() error {
	var pos uint64
	if hr := call(d.clock, 4, uintptr(unsafe.Pointer(&pos)), 0); failed(hr) { // GetPosition
		return hresult("reading the audio clock", hr)
	}
	at := int64(pos * uint64(d.rate) / d.freq)
	for len(d.runs) > 0 {
		r := d.runs[0]
		if at < r.at+r.k {
			if at > r.at {
				d.heard = r.n + at - r.at
			}
			break
		}
		d.heard = r.n + r.k
		d.runs = d.runs[1:]
	}
	return nil
}

func (d *wsDevice) Rate() int { return d.rate }

func (d *wsDevice) Events() <-chan Event { return d.events.ch }

func (d *wsDevice) Write(p []float32) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	c := int64(len(d.ring) / Channels)
	for {
		if err := d.check(); err != nil {
			return err
		}
		k := min(c-d.queued, int64(len(p)/Channels))
		for i := range k {
			j := (d.head + d.queued + i) % c * Channels
			d.ring[j], d.ring[j+1] = p[2*i], p[2*i+1]
		}
		d.queued += k
		d.written += k
		p = p[k*Channels:]
		if d.queued == c && !d.started {
			d.started = true
			d.poke()
		}
		if len(p) == 0 {
			return nil
		}
		d.cond.Wait()
	}
}

func (d *wsDevice) Drain() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.check() == nil && d.queued > 0 && !d.started {
		d.started = true
		d.poke()
	}
}

func (d *wsDevice) Position() int64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.heard
}

// quieten fades out what plays, over the next frames given, and waits
// until the fade has been heard and the client has stopped. The frames
// after the fade stay in the ring. Silence fills the client meanwhile.
func (d *wsDevice) quieten() {
	if !d.running {
		return
	}
	d.stopping = true
	d.fadeLen = min(d.ramp, d.queued)
	d.fadeOut = d.fadeLen
	d.poke()
	for d.running && d.err == nil {
		d.cond.Wait()
	}
	d.stopping = false
}

// Pause fades out over 30 ms, from the first frame the client does not hold
// yet, and waits until the fade has been heard: through Remote Audio the
// sound stops about 100 ms after the call (measured). Resume fades in from
// the frame after the fade. Nothing is lost or repeated.
func (d *wsDevice) Pause() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.check() != nil || d.paused {
		return
	}
	d.paused = true
	if d.running {
		d.quieten()
		d.cut = d.queued > 0
	}
}

func (d *wsDevice) Resume() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.check() != nil || !d.paused {
		return
	}
	d.paused = false
	if d.cut {
		d.fadeIn, d.cut = 0, false
	}
	d.poke()
	d.cond.Broadcast()
}

func (d *wsDevice) Flush() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.check() != nil {
		return
	}
	d.quieten()
	d.reset()
}

// reset empties the device once the client has stopped.
func (d *wsDevice) reset() {
	d.head, d.queued, d.written, d.given, d.heard = 0, 0, 0, 0, 0
	d.started, d.cut = false, false
	d.fadeIn, d.fadeOut = d.ramp, 0
	d.cond.Broadcast()
}

func (d *wsDevice) SetVolume(gain float64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.volTo = float32(min(max(gain, 0), 1))
	if d.running && !d.paused {
		d.volStep = (d.volTo - d.vol) / float32(d.ramp)
	} else {
		d.vol = d.volTo
	}
}

// Reopen keeps the stream: its rate is the system's mix rate, which the
// app does not choose, and Close and Open would open it at the same rate.
// It empties the device as Flush does.
func (d *wsDevice) Reopen(int) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.check(); err != nil {
		return err
	}
	d.quieten()
	d.reset()
	d.paused = false
	return d.err
}

func (d *wsDevice) Close() {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return
	}
	if d.check() == nil {
		d.quieten()
	}
	d.closed = true
	d.poke()
	d.cond.Broadcast()
	d.mu.Unlock()
	<-d.exited
}

// Listening. The system calls a notifier, an IMMNotificationClient made in
// Go, on a thread of its own when an output's state or the default output
// changes. Its methods only read and send: they must not block.

type notifier struct {
	vtbl *[8]uintptr
}

var (
	notifierOnce sync.Once
	notifierVtbl [8]uintptr
	notifiers    sync.Map // *notifier → *wsDevice
)

func notified(this uintptr) *wsDevice {
	if d, ok := notifiers.Load(this); ok {
		return d.(*wsDevice)
	}
	return nil
}

func makeNotifierVtbl() {
	refs := syscall.NewCallback(func(uintptr) uintptr { return 1 })
	// OnDeviceAdded, OnDeviceRemoved and OnPropertyValueChanged: each takes
	// at most three arguments, and the device asks nothing of them.
	ignore := syscall.NewCallback(func(_, _, _ uintptr) uintptr { return 0 })
	notifierVtbl = [8]uintptr{
		syscall.NewCallback(func(this, iid, out uintptr) uintptr { // QueryInterface
			if g := *(*guid)(native(iid)); g == iidIUnknown || g == iidIMMNotificationClient {
				*(*uintptr)(native(out)) = this
				return 0
			}
			*(*uintptr)(native(out)) = 0
			return eNoInterface
		}),
		refs, // AddRef: the device owns the notifier
		refs, // Release
		syscall.NewCallback(func(this, id, state uintptr) uintptr { // OnDeviceStateChanged
			if d := notified(this); d != nil && uint32(state) != deviceStateActive && utf16At(id) == d.id {
				d.lose()
			}
			return 0
		}),
		ignore,
		ignore,
		syscall.NewCallback(func(this, flow, role, id uintptr) uintptr { // OnDefaultDeviceChanged
			if d := notified(this); d != nil && uint32(flow) == eRender && uint32(role) == eConsole && (id == 0 || utf16At(id) != d.id) {
				var state uint32
				if hr := call(d.device, 6, uintptr(unsafe.Pointer(&state))); failed(hr) || state != deviceStateActive { // GetState
					d.lose()
				} else {
					d.events.send(Changed)
				}
			}
			return 0
		}),
		ignore,
	}
}

// lose reports the device gone, from the notifier's thread.
func (d *wsDevice) lose() {
	d.lost.Store(true)
	d.events.send(Lost)
	d.poke()
}

// listen registers the device's notifier.
func (d *wsDevice) listen() error {
	notifierOnce.Do(makeNotifierVtbl)
	d.notifier = &notifier{vtbl: &notifierVtbl}
	this := uintptr(unsafe.Pointer(d.notifier))
	notifiers.Store(this, d)
	if hr := call(d.enumerator, 6, this); failed(hr) { // RegisterEndpointNotificationCallback
		notifiers.Delete(this)
		d.notifier = nil
		return hresult("listening to the audio outputs", hr)
	}
	return nil
}

func (d *wsDevice) unlisten() {
	if d.notifier == nil {
		return
	}
	this := uintptr(unsafe.Pointer(d.notifier))
	notifiers.Delete(this)
	call(d.enumerator, 7, this) // UnregisterEndpointNotificationCallback
	d.notifier = nil
}

// Windows offers no choice of device: the default output is used.
func systemDevices() ([]Info, error) { return nil, nil }
