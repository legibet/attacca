// Package resample converts interleaved stereo float32 audio from one sample
// rate to another.
//
// The converter is a rational polyphase FIR filter. With the ratio to/from
// reduced to up/down, the input is in principle raised up times by inserting
// zeros, low-pass filtered at the rate up·from, and every down-th sample kept.
// Only the kept samples are computed: each is one phase of the filter, every
// up-th coefficient, applied to the input frames it covers.
//
// The prototype is a Kaiser-windowed sinc computed in float64. Its band edges
// follow the lower of the two rates: it passes up to 0.907 of that rate's
// Nyquist frequency (20 kHz at 44.1 kHz) and stops from the Nyquist frequency
// on. It is designed for 150 dB, which makes beta 15.6 and, by Kaiser's
// formula, about 216 coefficients per phase when converting up and 216·from/to
// when converting down, so the work per second follows the higher rate. The
// tests hold the passband within ±0.01 dB and the stopband at least 140 dB
// down; the filters measure about ±3e-7 dB and 149 dB. Coefficients and the
// input history are float64, so a sample is rounded once, to float32 on the
// way out.
//
// The filter is linear phase with an odd length, so its delay is a whole
// number of samples at up·from, and the converter takes it out: output frame n
// is the input at time n·from/to, the first output frame falls on the first
// input frame, and N input frames make ⌈N·to/from⌉ output frames once the tail
// is flushed. The input before the first frame and after the last is silence.
package resample

import (
	"fmt"
	"math"
)

const (
	// passband is the top of the passband as a fraction of the lower rate's
	// Nyquist frequency.
	passband = 0.907
	// attenuation is the stopband attenuation the prototype is designed for,
	// in dB.
	attenuation = 150.0
	// block is how many input frames the history takes in at a time beyond
	// one window.
	block = 1024
	// maxTerm bounds the larger term of the reduced ratio, which sizes the
	// filter: about 216·max(up, down) coefficients. Among the standard rates,
	// 8 to 384 kHz in the 44.1 and 48 kHz families and 32 kHz, the largest term
	// is 5120, between 11025 Hz and 384 kHz, whose filter is 8.4 MiB and takes
	// 50 ms to build. An odd rate such as 48001 Hz for 48 kHz would need a
	// filter of 80 MiB, and twice that while it is built.
	maxTerm = 6000
)

// A Resampler converts a stream of frames from one rate to another. It keeps
// its history between calls, so consecutive tracks of one rate pass through it
// as one stream, and the output does not depend on how the input is divided
// between calls.
type Resampler struct {
	up, down int // the ratio to/from in lowest terms
	taps     int // coefficients per phase, a multiple of 8
	// phases[p] holds the coefficients of the outputs that fall at phase p, in
	// the order of the input frames they multiply.
	phases [][]float64
	// lead is the silence before the first frame that the first output's
	// window covers, and phase0 that output's phase.
	lead, phase0 int

	// hist holds the input of the left and the right channel from the first
	// frame a window still needs; n frames of it are filled.
	hist  [2][]float64
	n     int
	pos   int // the next output's window starts at hist[c][pos]
	phase int // and its coefficients are phases[phase]
	in    int64
	out   int64
}

// New returns a Resampler from the rate from to the rate to, in frames per
// second. The rates differ: a track at the device's rate is played without a
// Resampler.
//
// New builds the filter for the ratio, which between 44.1 and 192 kHz takes
// about 7 ms and a megabyte. The filter grows with the terms of the reduced
// ratio, and New refuses a ratio whose filter would outgrow those of the
// standard rates, 8 to 384 kHz.
func New(from, to int) (*Resampler, error) {
	if from <= 0 || to <= 0 || from == to {
		panic(fmt.Sprintf("resample: New(%d, %d)", from, to))
	}
	g := gcd(from, to)
	up, down := to/g, from/g
	if max(up, down) > maxTerm {
		return nil, fmt.Errorf("audio at %d Hz cannot be resampled to %d Hz", from, to)
	}
	h, taps := kernel(from, to, up)
	centre := (len(h) - 1) / 2
	r := &Resampler{
		up:     up,
		down:   down,
		taps:   taps,
		phases: make([][]float64, up),
		lead:   taps - 1 - centre/up,
		phase0: centre % up,
	}
	// The output at prototype index j takes input frame ⌊j/up⌋-k times
	// h[j%up+k·up]; the rows run k backwards so that they read the input in
	// order.
	for p := range r.phases {
		row := make([]float64, taps)
		for w := range row {
			if i := p + up*(taps-1-w); i < len(h) {
				row[w] = h[i]
			}
		}
		r.phases[p] = row
	}
	for c := range r.hist {
		r.hist[c] = make([]float64, taps+block)
	}
	r.Reset()
	return r, nil
}

// Process converts the stereo frames of src into dst, both interleaved, and
// returns how many frames it wrote and how many it took. It takes from src
// until dst is full or src is spent, so dst holds a frame at least. The last
// frames it took are held until the input that follows them, or Flush,
// arrives.
func (r *Resampler) Process(dst, src []float32) (written, read int) {
	if len(dst) < 2 {
		panic("resample: Process into less than a frame")
	}
	for {
		for written < len(dst)/2 && r.pos+r.taps <= r.n {
			r.render(dst[written*2:])
			written++
		}
		if written == len(dst)/2 || read == len(src)/2 {
			return written, read
		}
		r.compact()
		k := min(len(src)/2-read, len(r.hist[0])-r.n)
		left, right := r.hist[0][r.n:], r.hist[1][r.n:]
		for i, s := 0, src[read*2:]; i < k; i++ {
			left[i], right[i] = float64(s[2*i]), float64(s[2*i+1])
		}
		r.n += k
		read += k
		r.in += int64(k)
	}
}

// Flush writes into dst the frames still held, the end of the stream that the
// filter's delay keeps back, and returns how many it wrote. dst holds a frame
// at least; when it is too short for them all, Flush is called again until it
// returns 0. Once the last is written, the Resampler is as New made it.
func (r *Resampler) Flush(dst []float32) int {
	if len(dst) < 2 {
		panic("resample: Flush into less than a frame")
	}
	total := (r.in*int64(r.up) + int64(r.down) - 1) / int64(r.down)
	written := 0
	for r.out < total && written < len(dst)/2 {
		if r.pos+r.taps > r.n {
			r.compact()
			for _, x := range r.hist {
				clear(x[r.n:r.taps])
			}
			r.n = r.taps
		}
		r.render(dst[written*2:])
		written++
	}
	if r.out == total {
		r.Reset()
	}
	return written
}

// Reset forgets the stream: the next frame given to Process is the first.
func (r *Resampler) Reset() {
	for _, x := range r.hist {
		clear(x[:r.lead])
	}
	r.n = r.lead
	r.pos = 0
	r.phase = r.phase0
	r.in, r.out = 0, 0
}

// render writes the next output frame to dst and moves on to the frame after.
func (r *Resampler) render(dst []float32) {
	a, b := dot2(r.phases[r.phase], r.hist[0][r.pos:], r.hist[1][r.pos:])
	dst[0], dst[1] = float32(a), float32(b)
	r.out++
	r.phase += r.down
	r.pos += r.phase / r.up
	r.phase %= r.up
}

// compact moves the input the next window needs to the front of the history.
// A window is longer than the step between two of them, so pos never passes n.
func (r *Resampler) compact() {
	for _, x := range r.hist {
		copy(x, x[r.pos:r.n])
	}
	r.n -= r.pos
	r.pos = 0
}

// dot2 returns the dot products of h, whose length is a multiple of 8, with
// the starts of x and of y. Four sums for each keep the additions independent
// of each other. Two channels at once read h once for both and keep eight sums
// in flight without running out of registers: on Apple M1 that is
// a quarter faster than eight sums for each channel in turn on a performance
// core, and a third faster on an efficiency core, where playback mostly runs.
func dot2(h, x, y []float64) (float64, float64) {
	x, y = x[:len(h)], y[:len(h)]
	var s0, s1, s2, s3, t0, t1, t2, t3 float64
	for i := 0; i+8 <= len(h); i += 8 {
		h, x, y := h[i:i+8:i+8], x[i:i+8:i+8], y[i:i+8:i+8]
		s0 += h[0] * x[0]
		t0 += h[0] * y[0]
		s1 += h[1] * x[1]
		t1 += h[1] * y[1]
		s2 += h[2] * x[2]
		t2 += h[2] * y[2]
		s3 += h[3] * x[3]
		t3 += h[3] * y[3]
		s0 += h[4] * x[4]
		t0 += h[4] * y[4]
		s1 += h[5] * x[5]
		t1 += h[5] * y[5]
		s2 += h[6] * x[6]
		t2 += h[6] * y[6]
		s3 += h[7] * x[7]
		t3 += h[7] * y[7]
	}
	return (s0 + s1) + (s2 + s3), (t0 + t1) + (t2 + t3)
}

// kernel returns the prototype filter, at the rate up·from with a gain of up,
// and the number of coefficients per phase. The prototype's length is the
// length Kaiser's formula asks for, rounded up to fill whole phases of a
// multiple of 8 coefficients and then down to an odd number.
func kernel(from, to, up int) (h []float64, taps int) {
	rate := float64(up) * float64(from)
	nyquist := float64(min(from, to)) / 2
	cutoff := (1 + passband) / 2 * nyquist / rate          // cycles per sample
	width := 2 * math.Pi * (1 - passband) * nyquist / rate // radians per sample
	beta := 0.1102 * (attenuation - 8.7)
	n := math.Ceil((attenuation-7.95)/(2.285*width)) + 1
	taps = (int(math.Ceil(n/float64(up))) + 7) &^ 7
	h = make([]float64, taps*up-1)
	centre := float64(len(h)-1) / 2
	var sum float64
	for i := range h {
		t := float64(i) - centre
		v := 2 * cutoff
		if t != 0 {
			v = math.Sin(2*math.Pi*cutoff*t) / (math.Pi * t)
		}
		u := t / centre
		h[i] = v * bessel0(beta*math.Sqrt(max(0, 1-u*u)))
		sum += h[i]
	}
	for i := range h {
		h[i] *= float64(up) / sum
	}
	return h, taps
}

// bessel0 returns the modified Bessel function of the first kind of order 0.
func bessel0(x float64) float64 {
	sum, term := 1.0, 1.0
	for k := 1.0; term > sum*1e-17; k++ {
		term *= x * x / (4 * k * k)
		sum += term
	}
	return sum
}

func gcd(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}
