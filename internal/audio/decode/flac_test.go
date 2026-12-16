package decode

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The fixtures in testdata are described in testdata/README.

// withoutLength returns a copy of a FLAC file whose STREAMINFO does not say
// how many samples it has, as an encoder writing to a pipe leaves it.
func withoutLength(data []byte) []byte {
	data = bytes.Clone(data)
	v := binary.BigEndian.Uint64(data[18:])
	binary.BigEndian.PutUint64(data[18:], v&^(1<<36-1))
	return data
}

// wrongSeekTable returns a copy of stereo16.flac whose second seek point
// lies 7 bytes past its frame.
func wrongSeekTable(data []byte) []byte {
	data = bytes.Clone(data)
	const point = 42 + 4 + 18 // after STREAMINFO, the SEEKTABLE's header and first point
	binary.BigEndian.PutUint64(data[point+8:], binary.BigEndian.Uint64(data[point+8:])+7)
	return data
}

func TestFLACDecodesExactly(t *testing.T) {
	for _, name := range []string{"stereo16.flac", "stereo24.flac", "variable.flac", "tiny.flac"} {
		data := readFixture(t, name)
		d := openBytes(t, data)
		samples := mustDecodeAll(t, d)
		if int64(len(samples)/d.Format().Channels) != d.Len() {
			t.Errorf("%s: %d frames, Len %d", name, len(samples)/d.Format().Channels, d.Len())
		}
		sum, exact := pcmMD5(samples, d.Format().Bits)
		if !exact || !bytes.Equal(sum[:], data[26:42]) {
			t.Errorf("%s: MD5 differs from STREAMINFO's (samples exact: %v)", name, exact)
		}
	}
}

// frameOffsets returns where each frame of a FLAC file starts, and the
// file's length after them.
func frameOffsets(t *testing.T, data []byte) []int64 {
	d := openBytes(t, data).(*flacDecoder)
	offsets := []int64{d.blockAt.off}
	for d.decodeFrame() == nil {
		offsets = append(offsets, d.blockAt.off)
	}
	return append(offsets, int64(len(data)))
}

// TestFLACMissingFrames checks that frames missing from the middle or the
// end of a file are an error, not an end, and that a seek into missing
// frames fails.
func TestFLACMissingFrames(t *testing.T) {
	data := readFixture(t, "stereo16.flac") // 4000 frames, blocks of 128
	at := frameOffsets(t, data)
	want := mustDecodeAll(t, openBytes(t, data))
	n := len(at) - 1 // frames

	gap := append(bytes.Clone(data[:at[10]]), data[at[11]:]...)
	got, err := decodeAll(openBytes(t, gap))
	if err == nil || errors.Is(err, io.EOF) || !equalSamples(got, want[:2*10*128]) {
		t.Errorf("frame 10 missing: %d samples, %v", len(got), err)
	}
	if err := openBytes(t, gap).SeekFrame(10*128 + 5); err == nil {
		t.Error("frame 10 missing: a seek into it succeeded")
	}

	for name, cut := range map[string][]byte{
		"last frame missing": data[:at[n-1]],
		"last frame cut":     data[:at[n]-10],
	} {
		got, err := decodeAll(openBytes(t, cut))
		if !errors.Is(err, io.ErrUnexpectedEOF) || !equalSamples(got, want[:2*(n-1)*128]) {
			t.Errorf("%s: %d samples, %v", name, len(got), err)
		}
	}
}

// stallingReader serves a file up to limit and fails to read past it, as a
// stream does whose server stopped sending.
type stallingReader struct {
	*bytes.Reader
	limit int64
}

var errStalled = errors.New("stalled")

func (r stallingReader) Read(p []byte) (int, error) {
	off, _ := r.Seek(0, io.SeekCurrent)
	if off >= r.limit {
		return 0, errStalled
	}
	return r.Reader.Read(p[:min(int64(len(p)), r.limit-off)])
}

// TestFLACReadsOnlyWhatItNeeds checks that a frame whose bytes have all
// arrived decodes without a read past it.
func TestFLACReadsOnlyWhatItNeeds(t *testing.T) {
	data := readFixture(t, "stereo24.flac")
	end := openBytes(t, data).(*flacDecoder).blockEnd // of the first frame
	d, err := Open(stallingReader{bytes.NewReader(data), end})
	if err != nil {
		t.Fatal(err)
	}
	got, err := decodeAll(d)
	if !errors.Is(err, errStalled) || len(got) != 2*128 {
		t.Fatalf("read %d samples, %v; want the first frame and the stream's error", len(got), err)
	}
}

// TestFLACRefusesHugeFrame checks that a frame past the decoder's limit is
// refused as unsupported.
func TestFLACRefusesHugeFrame(t *testing.T) {
	data := synthFLAC{frames: 1}.build()
	data = data[:len(data)-3-2] // the constant subframe and the CRC-16
	// A fixed subframe of order 0 whose first residual has a million zero
	// bytes of unary code.
	data = append(data, 0x10, 0x00, 0x00)
	data = append(data, make([]byte, maxFrame+1000)...)
	if _, err := Open(bytes.NewReader(data)); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("error %v, want ErrUnsupported", err)
	}
}

// TestFLACEndsAtLen checks that what follows the stated number of samples,
// such as an ID3v1 tag, is not read as audio.
func TestFLACEndsAtLen(t *testing.T) {
	data := readFixture(t, "stereo16.flac")
	tag := append([]byte("TAG"), make([]byte, 125)...)
	want := mustDecodeAll(t, openBytes(t, data))
	got, err := decodeAll(openBytes(t, append(bytes.Clone(data), tag...)))
	if err != nil || !equalSamples(got, want) {
		t.Fatalf("with an ID3v1 tag: %d samples, %v; want %d", len(got), err, len(want))
	}
}

// TestFLACSeek checks that a seek to any frame gives the frames that
// decoding from the start gives there, and that a seek at or past the end
// gives io.EOF.
func TestFLACSeek(t *testing.T) {
	for _, c := range []struct {
		name string
		data []byte
	}{
		{"seek table", readFixture(t, "stereo16.flac")},
		{"no seek table", readFixture(t, "stereo24.flac")},
		{"unknown length", withoutLength(readFixture(t, "stereo24.flac"))},
		{"variable block size", readFixture(t, "variable.flac")},
		{"variable block size, unknown length", withoutLength(readFixture(t, "variable.flac"))},
		{"one short frame", readFixture(t, "tiny.flac")},
		{"wrong seek table", wrongSeekTable(readFixture(t, "stereo16.flac"))},
	} {
		t.Run(c.name, func(t *testing.T) {
			want := mustDecodeAll(t, openBytes(t, c.data))
			checkSeeks(t, openBytes(t, c.data), want)
		})
	}
}

// checkSeeks seeks d to frames near the start, the end and in between, in an
// order that also seeks backwards and from the end, and compares what it
// reads there with want.
func checkSeeks(t *testing.T, d Decoder, want []float32) {
	t.Helper()
	ch := d.Format().Channels
	n := int64(len(want) / ch)
	targets := []int64{0, 1, n / 3, n - 1, n, n + 1000, n / 2, 127, 128, 129, n - 50, 0, n * 2 / 3}
	rng := rand.New(rand.NewPCG(1, 2))
	for range 20 {
		targets = append(targets, rng.Int64N(n))
	}
	p := make([]float32, 700*ch)
	for _, at := range targets {
		if err := d.SeekFrame(at); err != nil {
			t.Fatalf("seek to %d: %v", at, err)
		}
		got, err := d.Read(p)
		if at >= n {
			if got != 0 || !errors.Is(err, io.EOF) {
				t.Fatalf("seek to %d of %d: read %d frames, %v; want io.EOF", at, n, got, err)
			}
			continue
		}
		if err != nil || got == 0 {
			t.Fatalf("seek to %d: read %d frames, %v", at, got, err)
		}
		if !equalSamples(p[:got*ch], want[at*int64(ch):(at+int64(got))*int64(ch)]) {
			t.Fatalf("seek to %d: frames differ from a decode from the start", at)
		}
	}
}

func TestFLACOpenPassesOverPicture(t *testing.T) {
	data := readFixture(t, "stereo16.flac")
	// The PICTURE block of 1070 bytes ends where the frames start.
	start := int64(len(data))
	if d, ok := openBytes(t, data).(*flacDecoder); ok {
		start = d.dataStart
	}
	picture := [2]int64{start - 1070, start}

	r := newCountingReader(data)
	r.keep = true
	if _, err := Open(r); err != nil {
		t.Fatal(err)
	}
	for _, read := range r.reads {
		if read[0] < picture[1] && read[1] > picture[0] {
			t.Fatalf("open read %v, inside the picture at %v", read, picture)
		}
	}
}

// synthFLAC is a mono 16-bit FLAC stream at 8 kHz of the given number of
// frames of 256 samples, made for measuring seeks on more frames than a
// fixture holds. Frames alternate, 500 at a time, between constant frames of
// a few bytes and verbatim ones of 512, so that a guess of where a sample
// lies from the bytes is poor. Sample j of frame i is synthSample(i, j).
type synthFLAC struct {
	frames     int
	variable   bool // numbers samples instead of frames
	tableEvery int  // frames between seek points, or no SEEKTABLE
	noLength   bool
	picture    int // bytes of a PICTURE block before the frames
}

func synthSample(i, j int) int16 {
	if i/500%2 == 0 {
		return int16(i*7%30000 - 15000)
	}
	return int16((i*7+j*3)%30000 - 15000)
}

func (s synthFLAC) build() []byte {
	var frames []byte
	var points []byte
	for i := range s.frames {
		if s.tableEvery > 0 && i%s.tableEvery == 0 {
			points = binary.BigEndian.AppendUint64(points, uint64(i*256))
			points = binary.BigEndian.AppendUint64(points, uint64(len(frames)))
			points = binary.BigEndian.AppendUint16(points, 256)
		}
		f := []byte{0xFF, 0xF8, 0x84, 0x08} // 256 samples, 8 kHz, mono, 16-bit
		num := uint64(i)
		if s.variable {
			f[1], num = 0xF9, uint64(i*256)
		}
		f = append(f, utf8Code(num)...)
		f = append(f, crc8(f))
		if i/500%2 == 0 {
			f = append(f, 0x00) // constant
			f = binary.BigEndian.AppendUint16(f, uint16(synthSample(i, 0)))
		} else {
			f = append(f, 0x02) // verbatim
			for j := range 256 {
				f = binary.BigEndian.AppendUint16(f, uint16(synthSample(i, j)))
			}
		}
		f = binary.BigEndian.AppendUint16(f, crc16(f))
		frames = append(frames, f...)
	}

	info := make([]byte, 34)
	binary.BigEndian.PutUint16(info, 256)
	binary.BigEndian.PutUint16(info[2:], 256)
	total := uint64(s.frames * 256)
	if s.noLength {
		total = 0
	}
	binary.BigEndian.PutUint64(info[10:], 8000<<44|15<<36|total)
	out := []byte("fLaC")
	block := func(typ byte, body []byte) {
		out = append(out, typ, byte(len(body)>>16), byte(len(body)>>8), byte(len(body)))
		out = append(out, body...)
	}
	block(0, info)
	if len(points) > 0 {
		block(3, points)
	}
	block(6, make([]byte, s.picture))
	out[len(out)-s.picture-4] |= 0x80 // the last block
	return append(out, frames...)
}

// utf8Code codes a frame or sample number as FLAC does, like UTF-8.
func utf8Code(v uint64) []byte {
	if v < 0x80 {
		return []byte{byte(v)}
	}
	n := 2
	for v >= 1<<(5*n+1) {
		n++
	}
	b := make([]byte, n)
	for i := n - 1; i > 0; i-- {
		b[i] = 0x80 | byte(v&0x3F)
		v >>= 6
	}
	b[0] = byte(0xFF<<(8-n)) | byte(v)
	return b
}

// TestFLACSeekCost measures what opening and seeking cost on a stream of
// 1.6 MB of frames after a PICTURE of 1 MiB, counted as a network stream
// charges: the bytes downloaded and the jumps, each of which costs a
// request. Opening passes over the picture with one jump. With a SEEKTABLE a
// seek costs a jump, two when its probe overshoots. Without one, the bracket
// halves at least every two probes until it is within scanBytes, which bounds
// a seek on this file at 2·⌈log2(1.6 MB / 256 KiB)⌉ + 2 = 8 jumps; on music,
// whose bitrate changes more slowly than this file's, a seek takes one to
// three.
func TestFLACSeekCost(t *testing.T) {
	const frames = 6000
	for _, c := range []struct {
		name     string
		synth    synthFLAC
		maxJumps int
	}{
		{"seek table", synthFLAC{frames: frames, tableEvery: 500}, 2},
		{"no seek table", synthFLAC{frames: frames}, 8},
		{"no seek table, variable block size", synthFLAC{frames: frames, variable: true}, 8},
		{"no seek table, unknown length", synthFLAC{frames: frames, noLength: true}, 8},
	} {
		t.Run(c.name, func(t *testing.T) {
			c.synth.picture = 1 << 20
			r := newCountingReader(c.synth.build())
			d, err := Open(r)
			if err != nil {
				t.Fatal(err)
			}
			if r.jumps > 1 || r.bytes > 128<<10 {
				t.Errorf("open: %d jumps, %d bytes", r.jumps, r.bytes)
			}
			rng := rand.New(rand.NewPCG(3, 4))
			p := make([]float32, 300)
			var jumps, worst int
			var read int64
			const seeks = 100
			for range seeks {
				at := rng.Int64N(frames * 256)
				r.reset()
				if err := d.SeekFrame(at); err != nil {
					t.Fatal(err)
				}
				n, err := d.Read(p)
				if err != nil {
					t.Fatal(err)
				}
				for k := range n {
					i, j := int(at+int64(k))/256, int(at+int64(k))%256
					if p[k] != float32(synthSample(i, j))/32768 {
						t.Fatalf("seek to %d: frame %d is %v, want %v", at, at+int64(k), p[k]*32768, synthSample(i, j))
					}
				}
				jumps += r.jumps
				worst = max(worst, r.jumps)
				read += r.bytes
			}
			t.Logf("seek: %.2f jumps on average, %d at most, %d KiB read on average",
				float64(jumps)/seeks, worst, read/seeks>>10)
			if worst > c.maxJumps {
				t.Errorf("a seek made %d jumps, want at most %d", worst, c.maxJumps)
			}
		})
	}
}

// TestFLACSuite decodes the files of the IETF FLAC decoder testbench
// (github.com/ietf-wg-cellar/flac-test-files), cloned at FLAC_TEST_FILES.
// Each file of subset and uncommon decodes to the MD5 its STREAMINFO states
// or is refused with ErrUnsupported; a decoded file then seeks exactly. The
// faulty files must only end, without a panic.
func TestFLACSuite(t *testing.T) {
	dir := os.Getenv("FLAC_TEST_FILES")
	if dir == "" {
		t.Skip("FLAC_TEST_FILES is not set")
	}
	var report strings.Builder
	for _, group := range []string{"subset", "uncommon", "faulty"} {
		files, _ := filepath.Glob(filepath.Join(dir, group, "*.flac"))
		for _, path := range files {
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			name := group + "/" + filepath.Base(path)
			verdict, wrong := suiteVerdict(data)
			fmt.Fprintf(&report, "%s\t%s\n", name, verdict)
			if wrong && group != "faulty" {
				t.Errorf("%s: %s", name, verdict)
			}
		}
	}
	t.Log("\n" + report.String())
}

func suiteVerdict(data []byte) (verdict string, wrong bool) {
	r := newCountingReader(data)
	d, err := Open(r)
	if err != nil {
		return refusal("open", err)
	}
	opened := fmt.Sprintf("open %d B, %d jumps", r.bytes, r.jumps)
	samples, err := decodeAll(d)
	ch := d.Format().Channels
	if err != nil {
		return refusal(fmt.Sprintf("frame %d", len(samples)/ch), err)
	}
	if len(data) >= 42 && !bytes.Equal(data[26:42], make([]byte, 16)) {
		if sum, exact := pcmMD5(samples, d.Format().Bits); !exact || !bytes.Equal(sum[:], data[26:42]) {
			return fmt.Sprintf("WRONG: MD5 differs (%d frames, Len %d)", len(samples)/ch, d.Len()), true
		}
	}
	n := int64(len(samples) / ch)
	r = newCountingReader(data)
	if d, err = Open(r); err != nil {
		return fmt.Sprintf("WRONG: reopen: %v", err), true
	}
	rng := rand.New(rand.NewPCG(5, 6))
	p := make([]float32, 300*ch)
	var worst int
	var read int64
	for _, at := range []int64{0, n - 1, n / 2, rng.Int64N(n), rng.Int64N(n), rng.Int64N(n), rng.Int64N(n)} {
		r.reset()
		if err := d.SeekFrame(at); err != nil {
			return fmt.Sprintf("WRONG: seek to %d: %v", at, err), true
		}
		k, err := d.Read(p)
		if err != nil || !equalSamples(p[:k*ch], samples[at*int64(ch):(at+int64(k))*int64(ch)]) {
			return fmt.Sprintf("WRONG: seek to %d reads other frames (%v)", at, err), true
		}
		worst = max(worst, r.jumps)
		read = max(read, r.bytes)
	}
	return fmt.Sprintf("correct; %s; seek at most %d jumps, %d KiB", opened, worst, read>>10), false
}

func refusal(when string, err error) (string, bool) {
	if errors.Is(err, ErrUnsupported) {
		return fmt.Sprintf("refused at %s: %v", when, err), false
	}
	return fmt.Sprintf("error at %s: %v", when, err), true
}
