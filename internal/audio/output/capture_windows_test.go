//go:build loopback && windows

package output

import (
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

// The loopback tests play on the Remote Audio output of a remote desktop
// session, whose client discards the sound, and run only in such a
// session: elsewhere the default output is heard. They capture its mix with
// WASAPI's loopback capture, in the mix's own format, which must be stereo
// float. A capture of the mix has packets only while a stream plays, so the
// capture also plays a stream of silence, which adds nothing to the mix.
// Nothing of the system is changed.

var (
	iidIAudioCaptureClient = guid{0xc8adbd64, 0xe71e, 0x48a0, [8]byte{0xa4, 0xde, 0x18, 0x5c, 0x39, 0x5c, 0xd3, 0x17}}

	procQueryPerformanceCounter   = kernel32.NewProc("QueryPerformanceCounter")
	procQueryPerformanceFrequency = kernel32.NewProc("QueryPerformanceFrequency")
	procGetSystemMetrics          = syscall.NewLazyDLL("user32.dll").NewProc("GetSystemMetrics")
)

const (
	bufferFlagsDiscontinuity = 1
	bufferFlagsSilent        = 2
)

// A capture records the default output's mix.
type capture struct {
	t    *testing.T
	rate int
	quit chan struct{}
	done chan struct{}

	mu    sync.Mutex
	got   []float32
	times []stamp // when each packet's first frame was mixed
	gaps  int     // packets the capture marked discontinuous
	err   error
}

// A stamp says that captured frame frame was mixed at time, in 100 ns units
// of the performance counter.
type stamp struct {
	frame int
	time  uint64
}

// now returns the performance counter in 100 ns units, as the capture's
// stamps are.
func now() uint64 {
	var c, f int64
	procQueryPerformanceCounter.Call(uintptr(unsafe.Pointer(&c)))
	procQueryPerformanceFrequency.Call(uintptr(unsafe.Pointer(&f)))
	return uint64(c) * 10_000_000 / uint64(f)
}

// startCapture captures the default output and returns once the capture
// runs. It skips the test outside a remote desktop session and when there
// is no output to capture.
func startCapture(t *testing.T) *capture {
	t.Helper()
	if remote, _, _ := procGetSystemMetrics.Call(0x1000); remote == 0 { // SM_REMOTESESSION
		t.Skip("not in a remote desktop session")
	}
	c := &capture{t: t, quit: make(chan struct{}), done: make(chan struct{})}
	ready := make(chan error)
	go c.run(ready)
	if err := <-ready; err != nil {
		<-c.done
		t.Skip("no capture of the default output: ", err)
	}
	t.Cleanup(func() {
		select {
		case <-c.quit:
		default:
			close(c.quit)
		}
		<-c.done
	})
	for deadline := time.Now().Add(3 * time.Second); c.frames() == 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the capture records nothing")
		}
	}
	return c
}

func (c *capture) frames() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.got) / Channels
}

func (c *capture) run(ready chan<- error) {
	defer close(c.done)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if hr, _, _ := procCoInitializeEx.Call(0, coinitMultithreaded); failed(hr) {
		ready <- hresult("CoInitializeEx", hr)
		return
	}
	defer procCoUninitialize.Call()
	var enumerator, device, capClient, capture, keepClient, keep uintptr
	defer func() {
		for _, obj := range []uintptr{keep, keepClient, capture, capClient, device, enumerator} {
			release(obj)
		}
	}()
	open := func() error {
		if hr, _, _ := procCoCreateInstance.Call(uintptr(unsafe.Pointer(&clsidMMDeviceEnumerator)), 0, clsctxAll,
			uintptr(unsafe.Pointer(&iidIMMDeviceEnumerator)), uintptr(unsafe.Pointer(&enumerator))); failed(hr) {
			return hresult("making the device enumerator", hr)
		}
		if hr := call(enumerator, 4, eRender, eConsole, uintptr(unsafe.Pointer(&device))); failed(hr) {
			return hresult("finding the default output", hr)
		}
		for _, client := range []*uintptr{&capClient, &keepClient} {
			if hr := call(device, 3, uintptr(unsafe.Pointer(&iidIAudioClient)), clsctxAll, 0, uintptr(unsafe.Pointer(client))); failed(hr) {
				return hresult("activating an audio client", hr)
			}
		}
		var mix uintptr
		if hr := call(capClient, 8, uintptr(unsafe.Pointer(&mix))); failed(hr) {
			return hresult("reading the mix format", hr)
		}
		defer procCoTaskMemFree.Call(mix)
		m := (*waveFormatExtensible)(native(mix))
		if m.channels != Channels || m.formatTag != waveFormatExtensibleTag || m.subFormat != ksDataFormatSubtypeFloat {
			return fmt.Errorf("the mix has %d channels, format %#x: not stereo float", m.channels, m.formatTag)
		}
		c.rate = int(m.samplesPerSec)
		if hr := call(capClient, 3, audclntShareModeShared, audclntStreamFlagsLoopback, 1000*reftimeMillis, 0, mix, 0); failed(hr) {
			return hresult("opening the loopback capture", hr)
		}
		if hr := call(capClient, 14, uintptr(unsafe.Pointer(&iidIAudioCaptureClient)), uintptr(unsafe.Pointer(&capture))); failed(hr) {
			return hresult("getting the capture client", hr)
		}
		if hr := call(keepClient, 3, audclntShareModeShared, 0, 100*reftimeMillis, 0, mix, 0); failed(hr) {
			return hresult("opening the stream of silence", hr)
		}
		if hr := call(keepClient, 14, uintptr(unsafe.Pointer(&iidIAudioRenderClient)), uintptr(unsafe.Pointer(&keep))); failed(hr) {
			return hresult("getting the render client", hr)
		}
		var frames uint32
		if hr := call(keepClient, 4, uintptr(unsafe.Pointer(&frames))); failed(hr) {
			return hresult("reading the buffer size", hr)
		}
		if err := silence(keepClient, keep, frames); err != nil {
			return err
		}
		if hr := call(keepClient, 10); failed(hr) {
			return hresult("starting the stream of silence", hr)
		}
		if hr := call(capClient, 10); failed(hr) {
			return hresult("starting the capture", hr)
		}
		return nil
	}
	err := open()
	ready <- err
	if err != nil {
		return
	}
	defer call(capClient, 11)
	defer call(keepClient, 11)
	var frames uint32
	call(keepClient, 4, uintptr(unsafe.Pointer(&frames)))
	for {
		select {
		case <-c.quit:
			return
		case <-time.After(2 * time.Millisecond):
		}
		if err := silence(keepClient, keep, frames); err != nil {
			c.fail(err)
			return
		}
		for {
			var data unsafe.Pointer
			var n, flags uint32
			var pos, qpc uint64
			hr := call(capture, 3, uintptr(unsafe.Pointer(&data)), uintptr(unsafe.Pointer(&n)), uintptr(unsafe.Pointer(&flags)),
				uintptr(unsafe.Pointer(&pos)), uintptr(unsafe.Pointer(&qpc)))
			if failed(hr) {
				c.fail(hresult("capturing", hr))
				return
			}
			if hr != 0 || n == 0 { // AUDCLNT_S_BUFFER_EMPTY
				break
			}
			c.mu.Lock()
			c.times = append(c.times, stamp{len(c.got) / Channels, qpc})
			if flags&bufferFlagsSilent != 0 {
				c.got = append(c.got, make([]float32, n*Channels)...)
			} else {
				c.got = append(c.got, unsafe.Slice((*float32)(data), n*Channels)...)
			}
			if flags&bufferFlagsDiscontinuity != 0 && len(c.times) > 1 {
				c.gaps++
			}
			c.mu.Unlock()
			call(capture, 4, uintptr(n))
		}
	}
}

// silence tops the render client up with silence.
func silence(client, render uintptr, frames uint32) error {
	var padding uint32
	if hr := call(client, 6, uintptr(unsafe.Pointer(&padding))); failed(hr) {
		return hresult("reading the padding", hr)
	}
	n := frames - padding
	if n == 0 {
		return nil
	}
	var data unsafe.Pointer
	if hr := call(render, 3, uintptr(n), uintptr(unsafe.Pointer(&data))); failed(hr) {
		return hresult("getting the buffer", hr)
	}
	if hr := call(render, 4, uintptr(n), bufferFlagsSilent); failed(hr) {
		return hresult("releasing the buffer", hr)
	}
	return nil
}

func (c *capture) fail(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.err = err
}

// stop ends the capture, after what was played last has reached it, and
// returns the frames captured, interleaved. It fails the test when the
// capture failed or missed packets.
func (c *capture) stop() []float32 {
	time.Sleep(200 * time.Millisecond)
	close(c.quit)
	<-c.done
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		c.t.Fatal(c.err)
	}
	if c.gaps > 0 {
		c.t.Errorf("the capture missed packets %d times", c.gaps)
	}
	return c.got
}

// mixedAt returns when captured frame i was mixed, in 100 ns units of the
// performance counter.
func (c *capture) mixedAt(i int) uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	k := 0
	for k+1 < len(c.times) && c.times[k+1].frame <= i {
		k++
	}
	s := c.times[k]
	return s.time + uint64(i-s.frame)*10_000_000/uint64(c.rate)
}
