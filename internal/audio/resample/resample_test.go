package resample

import (
	"fmt"
	"math"
	"math/cmplx"
	"math/rand/v2"
	"testing"
)

// ratios are the conversions measured: up and down between the common rates,
// by small and large factors.
var ratios = [][2]int{
	{44100, 48000}, {44100, 96000}, {44100, 192000},
	{48000, 44100}, {96000, 44100}, {192000, 44100},
}

// TestKernel measures the prototype's response: the deviation from its gain
// up to the top of the passband and the level from the lower rate's Nyquist
// frequency on. The response is sampled at 8 points at least across each of
// the stopband's lobes, which are a 1/len(h) of the rate apart, so a peak is
// read within 0.7 dB.
func TestKernel(t *testing.T) {
	for _, rates := range ratios {
		from, to := rates[0], rates[1]
		up := to / gcd(from, to)
		h, taps := kernel(from, to, up)

		size := 1
		for size < 8*len(h) {
			size *= 2
		}
		spec := spectrum(h, size)

		rate := float64(up) * float64(from)
		nyquist := float64(min(from, to)) / 2
		ripple, stop := 0.0, math.Inf(-1)
		for k, v := range spec {
			f := float64(k) * rate / float64(size)
			db := 20 * math.Log10(cmplx.Abs(v)/float64(up))
			if f <= passband*nyquist {
				ripple = max(ripple, math.Abs(db))
			}
			if f >= nyquist {
				stop = max(stop, db)
			}
		}
		t.Logf("%6d → %6d: %d taps × %d phases, passband ±%.1e dB, stopband %.1f dB",
			from, to, taps, up, ripple, stop)
		if ripple > 0.01 || stop > -140 {
			t.Errorf("%d → %d: passband ±%g dB, stopband %g dB; want ±0.01 dB and -140 dB",
				from, to, ripple, stop)
		}
	}
}

// TestTones converts tones and compares the output with the tone sampled at
// the new rate. A tone in the passband comes out at its level, and what
// differs from it (images, aliases and the rounding of input and output to
// float32) stays 140 dB below; a tone in the stopband comes out 140 dB down.
func TestTones(t *testing.T) {
	const amp = 0.9
	for _, rates := range ratios {
		from, to := rates[0], rates[1]
		nyquist := min(from, to) / 2
		edge := int(passband * float64(nyquist))

		level, residual := 0.0, math.Inf(-1)
		for _, f := range []int{20, 1000, 10007, edge} {
			y, skip := toneThrough(from, to, f, amp)
			var dot, norm, diff float64
			for n := skip; n < len(y)-skip; n++ {
				want := amp * math.Sin(2*math.Pi*float64(f*n%to)/float64(to))
				got := float64(y[n])
				dot += got * want
				norm += want * want
				diff += (got - want) * (got - want)
			}
			level = max(level, math.Abs(20*math.Log10(dot/norm)))
			residual = max(residual, 10*math.Log10(diff/norm))
		}

		stop := math.Inf(-1)
		if from > to {
			for _, f := range []int{nyquist + 1, (nyquist + from/2) / 2, from/2 - 1} {
				y, skip := toneThrough(from, to, f, amp)
				var power float64
				for _, v := range y[skip : len(y)-skip] {
					power += float64(v) * float64(v)
				}
				power /= float64(len(y) - 2*skip)
				stop = max(stop, 10*math.Log10(power/(amp*amp/2)))
			}
		}

		t.Logf("%6d → %6d: passband level ±%.1e dB, residual %.1f dB, stopband %.1f dB",
			from, to, level, residual, stop)
		if level > 0.01 || residual > -140 || stop > -140 {
			t.Errorf("%d → %d: level ±%g dB, residual %g dB, stopband %g dB",
				from, to, level, residual, stop)
		}
	}
}

// TestSweep converts a linear sweep from 0 to the input's Nyquist frequency
// and measures the output in windows of 10 ms: while the sweep is in the
// passband the output follows it and differs from it 140 dB below its level;
// while it is in the stopband the output stays 140 dB down. The sweep moves
// 500 Hz across the filter's span at most, so the windows are taken 1 kHz
// clear of the band edges. The windows' power, unlike their peaks, is not at
// the mercy of the rounding to float32.
func TestSweep(t *testing.T) {
	const amp = 0.9
	for _, rates := range ratios {
		from, to := rates[0], rates[1]
		nyquist := float64(min(from, to)) / 2
		top := float64(from) / 2 // the sweep's frequency after 1 s
		phase := func(s float64) float64 { return math.Pi * top * s * s }

		x := make([]float32, 2*from) // the sweep on both channels
		for m := range from {
			x[2*m] = float32(amp * math.Sin(phase(float64(m)/float64(from))))
			x[2*m+1] = x[2*m]
		}
		r := mustNew(from, to)
		y := convert(r, x)
		skip := r.taps*to/from + 1

		pass, stop := math.Inf(-1), math.Inf(-1)
		window := to / 100
		for start := skip; start+window <= len(y)/2-skip; start += window {
			low := top * float64(start) / float64(to)
			high := top * float64(start+window) / float64(to)
			var power float64
			for n := start; n < start+window; n++ {
				s := float64(n) / float64(to)
				d := float64(y[2*n]) // the left channel
				if high < passband*nyquist-1000 {
					d -= amp * math.Sin(phase(s))
				}
				power += d * d
			}
			db := 10 * math.Log10(power/float64(window)/(amp*amp/2))
			switch {
			case high < passband*nyquist-1000:
				pass = max(pass, db)
			case low > nyquist+1000:
				stop = max(stop, db)
			}
		}
		t.Logf("%6d → %6d: passband residual %.1f dB, stopband %.1f dB", from, to, pass, stop)
		if pass > -140 || stop > -140 {
			t.Errorf("%d → %d: passband residual %g dB, stopband %g dB", from, to, pass, stop)
		}
	}
}

// TestPieces feeds a stereo stream in pieces of odd sizes, into outputs of
// odd sizes, and compares the output with the stream's fed at once, bit for
// bit. It is the same stream again after the flush, and each channel is the
// stream of that channel alone.
func TestPieces(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	x := make([]float32, 2*10007)
	for i := range x {
		x[i] = float32(rng.Float64()*2 - 1)
	}
	// left is x's left channel on both channels.
	left := make([]float32, len(x))
	for i := 0; i < len(x); i += 2 {
		left[i], left[i+1] = x[i], x[i]
	}
	srcSizes := []int{1, 997, 2, 4093, 3, 1, 6007}
	dstSizes := []int{5, 1, 3001, 17, 2, 1031}

	for _, rates := range ratios {
		from, to := rates[0], rates[1]
		whole := convert(mustNew(from, to), x)

		r := mustNew(from, to)
		var got []float32
		buf := make([]float32, 2*6007)
		next := 0
		dst := func() []float32 {
			next++
			return buf[:2*dstSizes[next%len(dstSizes)]]
		}
		for i, src := 0, x; len(src) > 0; i++ {
			piece := src[:min(len(src), 2*srcSizes[i%len(srcSizes)])]
			src = src[len(piece):]
			for len(piece) > 0 {
				d := dst()
				w, n := r.Process(d, piece)
				got = append(got, d[:2*w]...)
				piece = piece[2*n:]
			}
		}
		for {
			d := dst()
			w := r.Flush(d)
			if w == 0 {
				break
			}
			got = append(got, d[:2*w]...)
		}
		if !identical(got, whole) {
			t.Errorf("%d → %d: the stream in pieces differs from the stream at once", from, to)
		}
		if !identical(convert(r, x), whole) {
			t.Errorf("%d → %d: the stream after a flush differs from the first", from, to)
		}
		alone := convert(mustNew(from, to), left)
		for i := 0; i < len(alone); i += 2 {
			if math.Float32bits(alone[i]) != math.Float32bits(whole[i]) {
				t.Errorf("%d → %d: left channel differs from the left channel alone at frame %d", from, to, i/2)
				break
			}
		}
	}
}

// TestLength counts the output for N input frames: ⌈N·to/from⌉.
func TestLength(t *testing.T) {
	for _, rates := range ratios {
		from, to := rates[0], rates[1]
		r := mustNew(from, to)
		for _, n := range []int{0, 1, 2, 3, 146, 147, 160, 1023, 1024, 1025, 4409, 4411} {
			got := len(convert(r, make([]float32, 2*n))) / 2
			if want := (n*to + from - 1) / from; got != want {
				t.Errorf("%d → %d: %d frames make %d frames, want %d", from, to, n, got, want)
			}
		}
	}
}

// TestRatios checks that every pair of standard rates is within the bound on
// the filter, that the largest of them builds, and that an odd rate is
// refused.
func TestRatios(t *testing.T) {
	rates := []int{8000, 11025, 12000, 16000, 22050, 24000, 32000,
		44100, 48000, 88200, 96000, 176400, 192000, 352800, 384000}
	for _, from := range rates {
		for _, to := range rates {
			g := gcd(from, to)
			if term := max(to/g, from/g); term > maxTerm {
				t.Errorf("%d → %d: term %d, above %d", from, to, term, maxTerm)
			}
		}
	}
	if _, err := New(11025, 384000); err != nil {
		t.Errorf("11025 → 384000: %v", err)
	}
	_, err := New(48001, 48000)
	if want := "audio at 48001 Hz cannot be resampled to 48000 Hz"; err == nil || err.Error() != want {
		t.Errorf("48001 → 48000: %v, want %q", err, want)
	}
}

// TestShortDst checks that Process and Flush refuse a dst shorter than a
// frame, which would otherwise return 0 with frames still to come.
func TestShortDst(t *testing.T) {
	r := mustNew(44100, 48000)
	for name, call := range map[string]func(){
		"Process": func() { r.Process(make([]float32, 1), make([]float32, 2)) },
		"Flush":   func() { r.Flush(make([]float32, 1)) },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s into one sample of a stereo frame did not panic", name)
				}
			}()
			call()
		}()
	}
}

func BenchmarkProcess(b *testing.B) {
	for _, rates := range [][2]int{{44100, 192000}, {192000, 44100}} {
		from, to := rates[0], rates[1]
		b.Run(fmt.Sprintf("%d-%d", from, to), func(b *testing.B) {
			rng := rand.New(rand.NewPCG(1, 2))
			x := make([]float32, 2*from)
			for i := range x {
				x[i] = float32(rng.Float64()*2 - 1)
			}
			r := mustNew(from, to)
			dst := make([]float32, 2*4096)
			frames := 0
			for b.Loop() {
				for src := x; len(src) > 0; {
					w, n := r.Process(dst, src)
					src = src[2*n:]
					frames += w
				}
			}
			ns := float64(b.Elapsed().Nanoseconds()) / float64(frames)
			b.ReportMetric(ns, "ns/frame")
			b.ReportMetric(1e9/(ns*float64(to)), "x-realtime")
		})
	}
}

// toneThrough converts a sine of f Hz and amplitude amp, a tenth of a second
// long, on both channels, and returns the output's left channel and how many
// frames at each end lie within reach of the silence around the input.
func toneThrough(from, to, f int, amp float64) (y []float32, skip int) {
	x := make([]float32, 2*(from/10))
	for m := range from / 10 {
		x[2*m] = float32(amp * math.Sin(2*math.Pi*float64(f*m%from)/float64(from)))
		x[2*m+1] = x[2*m]
	}
	r := mustNew(from, to)
	out := convert(r, x)
	y = make([]float32, len(out)/2)
	for n := range y {
		y[n] = out[2*n]
	}
	return y, r.taps*to/from + 1
}

func mustNew(from, to int) *Resampler {
	r, err := New(from, to)
	if err != nil {
		panic(err)
	}
	return r
}

// convert passes x, interleaved stereo, through r and flushes it.
func convert(r *Resampler, x []float32) []float32 {
	perFrame := (r.up + r.down - 1) / r.down
	y := make([]float32, (len(x)/2*perFrame+r.taps)*2)
	w, n := r.Process(y, x)
	if n != len(x)/2 {
		panic("convert: output too short")
	}
	w += r.Flush(y[w*2:])
	return y[:w*2]
}

func identical(a, b []float32) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if math.Float32bits(a[i]) != math.Float32bits(b[i]) {
			return false
		}
	}
	return true
}

// spectrum returns the response of the real filter h at size points around
// the circle, from 0 to half the rate: size/2+1 values. It transforms the
// even and odd samples together as one complex sequence of half the size.
func spectrum(h []float64, size int) []complex128 {
	half := size / 2
	z := make([]complex128, half)
	for i := 0; i < len(h); i += 2 {
		z[i/2] = complex(h[i], 0)
		if i+1 < len(h) {
			z[i/2] += complex(0, h[i+1])
		}
	}
	fft(z)
	spec := make([]complex128, half+1)
	for k := range spec {
		a, b := z[k%half], cmplx.Conj(z[(half-k)%half])
		even, odd := (a+b)/2, (a-b)/2i
		spec[k] = even + cmplx.Rect(1, -2*math.Pi*float64(k)/float64(size))*odd
	}
	return spec
}

// fft transforms a in place; its length is a power of 2.
func fft(a []complex128) {
	n := len(a)
	for i, j := 1, 0; i < n; i++ {
		bit := n >> 1
		for ; j&bit != 0; bit >>= 1 {
			j ^= bit
		}
		j ^= bit
		if i < j {
			a[i], a[j] = a[j], a[i]
		}
	}
	for size := 2; size <= n; size <<= 1 {
		half := size / 2
		for k := range half {
			w := cmplx.Rect(1, -2*math.Pi*float64(k)/float64(size))
			for i := k; i < n; i += size {
				u, v := a[i], a[i+half]*w
				a[i], a[i+half] = u+v, u-v
			}
		}
	}
}
