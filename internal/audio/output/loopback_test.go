//go:build loopback

package output

import (
	"math"
	"slices"
	"testing"
	"time"
)

// The loopback tests play through each system's device into a sink they
// capture, and compare what was captured with what was played. This file
// holds what they share: the test signal, the writer and the comparisons.
// Each system's capture_*_test.go captures, and its loopback_*_test.go
// opens the device and holds the tests.

// play writes src in pieces of odd sizes, checking Position meanwhile.
func play(t *testing.T, d Device, src []float32, written *int64) {
	t.Helper()
	sizes := []int{1, 377, 4096, 9001, 2}
	for i, k := 0, 0; i < len(src); k++ {
		n := min(sizes[k%len(sizes)]*Channels, len(src)-i)
		if err := d.Write(src[i : i+n]); err != nil {
			t.Fatal(err)
		}
		i += n
		*written += int64(n / Channels)
		if p := d.Position(); p > *written {
			t.Fatalf("Position() = %d after %d frames written", p, *written)
		}
	}
}

// finish drains d and waits until it has played every frame written.
func finish(t *testing.T, d Device, written int64) {
	t.Helper()
	d.Drain()
	deadline := time.Now().Add(5 * time.Second)
	last := int64(-1)
	for p := d.Position(); p < written; p = d.Position() {
		if p < last {
			t.Fatalf("Position() went back from %d to %d", last, p)
		}
		if time.Now().After(deadline) {
			t.Fatalf("Position() = %d, want %d", p, written)
		}
		last = p
		time.Sleep(time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	if p := d.Position(); p != written {
		t.Fatalf("Position() = %d after the run, want %d", p, written)
	}
}

// pattern returns frames of 24-bit noise as float32, distinct enough that
// each captured frame tells which frame of the pattern it is.
func pattern(frames int, seed uint32) []float32 {
	p := make([]float32, frames*Channels)
	x := seed | 1
	for i := range p {
		x ^= x << 13
		x ^= x >> 17
		x ^= x << 5
		p[i] = float32(int32(x>>8)-1<<23) / (1 << 23)
	}
	return p
}

// locate maps every captured frame to the frame of src it equals bit for
// bit, or -1 for a frame of silence, or -2 for one that src lacks, up to
// where src's last frame is heard. What is captured after that does not
// count: on macOS the queue, run dry, now and then leaves an IO cycle
// unwritten, and BlackHole then gives what its ring held from 16384 frames
// before (seen at 96 and 192 kHz, about once in 20 to 40 runs).
func locate(src, got []float32) []int {
	index := make(map[uint64]int, len(src)/Channels)
	key := func(s []float32, i int) uint64 {
		return uint64(math.Float32bits(s[2*i]))<<32 | uint64(math.Float32bits(s[2*i+1]))
	}
	for i := range len(src) / Channels {
		index[key(src, i)] = i
	}
	at := make([]int, len(got)/Channels)
	for i := range at {
		switch k, ok := index[key(got, i)]; {
		case ok:
			at[i] = k
		case got[2*i] == 0 && got[2*i+1] == 0:
			at[i] = -1
		default:
			at[i] = -2
		}
	}
	if end := slices.Index(at, len(src)/Channels-1); end >= 0 {
		at = at[:end+1]
	}
	return at
}

// span is a stretch of captured frames that plays src[from:from+n] in order.
type span struct{ at, from, n int }

// spans returns the stretches of src that the capture plays, and how many
// captured frames were neither silence nor src.
func spans(at []int) (ss []span, foreign int) {
	for i := range at {
		switch {
		case at[i] == -2:
			foreign++
		case at[i] >= 0:
			if n := len(ss); n > 0 && ss[n-1].at+ss[n-1].n == i && ss[n-1].from+ss[n-1].n == at[i] {
				ss[n-1].n++
			} else {
				ss = append(ss, span{i, at[i], 1})
			}
		}
	}
	return ss, foreign
}

// checkWhole fails unless the capture holds every frame of src exactly once
// and in order, bit for bit, with nothing else but silence up to its last
// frame, and returns the stretches it played in.
func checkWhole(t *testing.T, src, got []float32) []span {
	t.Helper()
	ss, foreign := spans(locate(src, got))
	next := 0
	for _, s := range ss {
		if s.from != next {
			t.Errorf("captured frames from %d play source frame %d, want %d", s.at, s.from, next)
		}
		next = s.from + s.n
	}
	if next != len(src)/Channels {
		t.Errorf("the capture ends at source frame %d of %d", next, len(src)/Channels)
	}
	if foreign > 0 {
		t.Errorf("%d captured frames are neither silence nor source", foreign)
	}
	return ss
}

// heardOnce maps the capture onto src, counting a frame heard at a reduced
// gain (in a fade) as heard. It returns how many frames of src were never
// heard, how many were heard more than once, and how many captured frames
// it could not place.
func heardOnce(src, got []float32) (lost, repeated, unplaced int) {
	at := locate(src, got)
	// A faded frame lies next to a placed one: extend each placed stretch
	// both ways over frames whose ratio to the source is a gain in (0, 1).
	gainOf := func(c, k int) bool {
		if k < 0 || k >= len(src)/Channels || src[2*k] == 0 || src[2*k+1] == 0 {
			return false
		}
		g, h := got[2*c]/src[2*k], got[2*c+1]/src[2*k+1]
		return g > 0 && g <= 1 && math.Abs(float64(g-h)) < 1e-4
	}
	for c := 1; c < len(at); c++ {
		if at[c] == -2 && at[c-1] >= 0 && gainOf(c, at[c-1]+1) {
			at[c] = at[c-1] + 1
		}
	}
	for c := len(at) - 2; c >= 0; c-- {
		if at[c] == -2 && at[c+1] >= 0 && gainOf(c, at[c+1]-1) {
			at[c] = at[c+1] - 1
		}
	}
	count := make([]int, len(src)/Channels)
	for _, k := range at {
		switch {
		case k >= 0:
			count[k]++
		case k == -2:
			unplaced++
		}
	}
	for _, n := range count {
		if n == 0 {
			lost++
		} else if n > 1 {
			repeated += n - 1
		}
	}
	return lost, repeated, unplaced
}

// checkFades checks that wherever the capture goes between the source at
// full level and silence, it does so over a fade of about 30 ms.
func checkFades(t *testing.T, src, got []float32, rate int) {
	t.Helper()
	ss, _ := spans(locate(src, got))
	for _, s := range ss {
		// After the stretch, frames at a gain falling to silence.
		end := s.at + s.n
		k := s.from + s.n
		if k == len(src)/Channels {
			continue
		}
		n := 0
		for end+n < len(got)/Channels && k+n < len(src)/Channels && got[2*(end+n)] != 0 {
			g := got[2*(end+n)] / src[2*(k+n)]
			if g <= 0 || g >= 1 {
				break
			}
			n++
		}
		if want := rate * 30 / 1000; n < want-2 {
			t.Errorf("the stretch ending at source frame %d fades over %d frames, want %d", k, n, want)
		}
	}
}
