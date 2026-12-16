package decode

import (
	"bytes"
	"crypto/md5"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"testing"
)

// countingReader is a file served the way a network stream charges for it.
// The stream holds a window of the file: a read inside it, or a short way
// past its end, is served from it or read through to; a read elsewhere is a
// jump, which costs a request. bytes counts what the stream downloads.
type countingReader struct {
	r          *bytes.Reader
	bytes      int64
	jumps      int
	start, end int64      // the window
	reads      [][2]int64 // the ranges read, when recorded
	keep       bool
}

const (
	streamReadThrough = 256 << 10
	streamBehind      = 8 << 20
)

func newCountingReader(data []byte) *countingReader {
	return &countingReader{r: bytes.NewReader(data)}
}

func (c *countingReader) Read(p []byte) (int, error) {
	off, _ := c.r.Seek(0, io.SeekCurrent)
	n, err := c.r.Read(p)
	if n > 0 {
		if off < c.start || off > c.end+streamReadThrough {
			c.jumps++
			c.start, c.end = off, off
		}
		c.bytes += max(off+int64(n)-c.end, 0)
		c.end = max(c.end, off+int64(n))
		c.start = max(c.start, c.end-streamBehind)
		if c.keep {
			c.reads = append(c.reads, [2]int64{off, off + int64(n)})
		}
	}
	return n, err
}

func (c *countingReader) Seek(off int64, whence int) (int64, error) {
	return c.r.Seek(off, whence)
}

// reset clears the counts and keeps the window.
func (c *countingReader) reset() { c.bytes, c.jumps, c.reads = 0, 0, nil }

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func openBytes(t *testing.T, data []byte) Decoder {
	t.Helper()
	d, err := Open(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func decodeAll(d Decoder) ([]float32, error) {
	var out []float32
	ch := d.Format().Channels
	p := make([]float32, 1000*ch)
	for {
		n, err := d.Read(p)
		out = append(out, p[:n*ch]...)
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return out, err
		}
	}
}

func mustDecodeAll(t *testing.T, d Decoder) []float32 {
	t.Helper()
	out, err := decodeAll(d)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// pcmMD5 is the MD5 of samples as FLAC's STREAMINFO states it: signed
// little-endian integers of whole bytes, interleaved. It reports false when a
// sample is not exactly a whole number of steps of the bit depth.
func pcmMD5(samples []float32, depth int) ([16]byte, bool) {
	width := (depth + 7) / 8
	scale := math.Ldexp(1, depth-1)
	buf := make([]byte, 0, len(samples)*width)
	exact := true
	for _, s := range samples {
		f := float64(s) * scale
		v := int32(math.Round(f))
		exact = exact && float64(v) == f
		for i := range width {
			buf = append(buf, byte(v>>(8*i)))
		}
	}
	return md5.Sum(buf), exact
}

func TestOpenRecognisesFormats(t *testing.T) {
	for name, want := range map[string]Format{
		"stereo16.flac": {8000, 2, 16},
		"stereo24.flac": {8000, 2, 24},
		"variable.flac": {8000, 1, 16},
		"s16.wav":       {8000, 2, 16},
		"s24.aiff":      {8000, 2, 24},
		"sowt.aifc":     {8000, 2, 16},
		"alac16.m4a":    {8000, 2, 16},
		"aac.m4a":       {16000, 2, 0},
		"vbr.mp3":       {32000, 2, 0},
		"mono.mp3":      {16000, 1, 0},
		"stereo.ogg":    {16000, 2, 0},
	} {
		if got := openBytes(t, readFixture(t, name)).Format(); got != want {
			t.Errorf("%s: format %+v, want %+v", name, got, want)
		}
	}
}

func TestOpenSkipsID3(t *testing.T) {
	plain := readFixture(t, "stereo16.flac")
	// An ID3v2.4 tag of 30 bytes of padding, size synchsafe.
	tagged := append([]byte("ID3\x04\x00\x00\x00\x00\x00\x1e"), make([]byte, 30)...)
	tagged = append(tagged, plain...)

	want := mustDecodeAll(t, openBytes(t, plain))
	d := openBytes(t, tagged)
	if got := mustDecodeAll(t, d); !equalSamples(got, want) {
		t.Fatal("decoded after an ID3 tag differs")
	}
	if err := d.SeekFrame(3000); err != nil {
		t.Fatal(err)
	}
	p := make([]float32, 200)
	if n, err := d.Read(p); err != nil || !equalSamples(p[:2*n], want[2*3000:2*3000+2*n]) {
		t.Fatalf("seek after an ID3 tag: %d frames, %v", n, err)
	}
}

func TestOpenRefusesWithReason(t *testing.T) {
	flac := func(edit func(v uint64) uint64) []byte {
		data := bytes.Clone(readFixture(t, "stereo16.flac"))
		v := binary.BigEndian.Uint64(data[18:])
		binary.BigEndian.PutUint64(data[18:], edit(v))
		return data
	}
	wav := bytes.Clone(readFixture(t, "s16.wav"))
	binary.LittleEndian.PutUint16(wav[22:], 6)  // channels
	binary.LittleEndian.PutUint16(wav[32:], 12) // block align
	aiff := bytes.Clone(readFixture(t, "s16.aiff"))
	binary.BigEndian.PutUint16(aiff[20:], 6) // COMM channels

	for _, c := range []struct {
		name string
		data []byte
		want string
	}{
		{"FLAC 5.1", flac(func(v uint64) uint64 { return v&^(7<<41) | 5<<41 }), "5.1 audio is not supported"},
		{"FLAC 32-bit", flac(func(v uint64) uint64 { return v | 31<<36 }), "32-bit FLAC is not supported"},
		{"WAV 5.1", wav, "5.1 audio is not supported"},
		{"AIFF 5.1", aiff, "5.1 audio is not supported"},
		{"not audio", []byte("<subsonic-response status=\"failed\">"), "this audio format is not supported"},
	} {
		_, err := Open(bytes.NewReader(c.data))
		if !errors.Is(err, ErrUnsupported) || err.Error() != c.want {
			t.Errorf("%s: error %v, want ErrUnsupported %q", c.name, err, c.want)
		}
	}
}

func equalSamples(a, b []float32) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// FuzzDecode checks that no input makes a decoder panic or loop: it opens,
// decodes, seeks and decodes again.
func FuzzDecode(f *testing.F) {
	for _, name := range []string{
		"stereo16.flac", "variable.flac", "tiny.flac", "s24.wav", "rf64.wav", "s24.aiff", "sowt.aifc",
		"alac16.m4a", "alacraw.m4a", "aac.m4a", "vbr.mp3", "mono.mp3", "notag.mp3", "crc.mp3", "stereo.ogg", "mono.ogg",
	} {
		data, err := os.ReadFile(filepath.Join("testdata", name))
		if err != nil {
			f.Fatal(err)
		}
		f.Add(data, int64(1000))
	}
	f.Fuzz(func(t *testing.T, data []byte, at int64) {
		d, err := Open(bytes.NewReader(data))
		if err != nil {
			return
		}
		_, _ = decodeAll(d)
		if d.SeekFrame(max(at, 0)%(1<<20)) == nil {
			_, _ = decodeAll(d)
		}
	})
}

// sourceSample is sample i of channel c of the signal the ALAC and lossy
// fixtures were made from, at rate: a sweep from 150 Hz to 0.4 of the rate
// over half a second, with white noise, from the first frame to the last.
// Its autocorrelation has one sharp peak, so a decode out of step by a
// single frame shows. testdata/README says how the files were made.
func sourceSample(i, c, rate int) float64 {
	t := float64(i) / float64(rate)
	f0, f1 := 150.0, 0.4*float64(rate)
	phase := 2 * math.Pi * (f0*t + (f1-f0)*t*t)
	if c == 1 {
		phase += 1.3
	}
	x := uint32(i*2+c) * 2654435761
	x ^= x >> 15
	x *= 2246822519
	x ^= x >> 13
	noise := float64(x)/float64(1<<31) - 1
	return 0.35*math.Sin(phase) + 0.15*noise
}

// checkLossy decodes a lossy fixture made from frames frames of the source
// and checks that it gives those frames, in step with the source to the
// frame, and seeks to exactly what a decode from the start gives.
func checkLossy(t *testing.T, name string, frames int) {
	t.Helper()
	data := readFixture(t, name)
	d := openBytes(t, data)
	got := mustDecodeAll(t, d)
	f := d.Format()
	if f.Bits != 0 || d.Len() != int64(frames) || len(got) != frames*f.Channels {
		t.Fatalf("%s: %+v, Len %d, %d frames; want %d frames", name, f, d.Len(), len(got)/f.Channels, frames)
	}
	for c := range f.Channels {
		if lag, corr := alignment(got, f, c); lag != 0 || corr < 0.85 {
			t.Errorf("%s: channel %d is %d frames off the source (correlation %.3f)", name, c, lag, corr)
		}
	}
	checkSeeks(t, openBytes(t, data), got)
}

// alignment returns the lag of channel c of samples against the source at
// which they correlate best, within 2200 frames either way (more than the
// largest encoder delay, AAC's 2112), and their normalised correlation
// there.
func alignment(samples []float32, f Format, c int) (lag int, corr float64) {
	n := len(samples) / f.Channels
	src := make([]float64, n)
	var es, ed float64
	for i := range src {
		src[i] = sourceSample(i, c, f.Rate)
		es += src[i] * src[i]
		ed += float64(samples[i*f.Channels+c]) * float64(samples[i*f.Channels+c])
	}
	best := math.Inf(-1)
	for l := -2200; l <= 2200; l++ {
		var sum float64
		for i := max(0, -l); i < min(n, n-l); i++ {
			sum += float64(samples[i*f.Channels+c]) * src[i+l]
		}
		if sum > best {
			best, lag = sum, l
		}
	}
	return lag, best / math.Sqrt(es*ed)
}
