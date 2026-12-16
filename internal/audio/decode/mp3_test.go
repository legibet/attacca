package decode

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"math/rand/v2"
	"testing"
)

// TestMP3Gapless checks MP3s whose LAME tag states the encoder's delay and
// padding: VBR (a Xing frame) and CBR (an Info frame), MPEG-1 and MPEG-2,
// and frames with CRCs, after which the tag lies where it lies without one.
// crc.mp3, of MPEG-2 frames that use the bit reservoir, checks that a seek
// decodes the two frames whose sound reaches its target's.
func TestMP3Gapless(t *testing.T) {
	checkLossy(t, "vbr.mp3", 9637)
	checkLossy(t, "mono.mp3", 4817)
	checkLossy(t, "crc.mp3", 4817)
}

// TestMP3WithoutLAMETag checks what plays when the file states no delay:
// every frame of music, so the source comes after the encoder's delay of
// 576 frames and the decoder's of 529. Without a Xing frame the length is
// unknown; with one, its number of frames gives it.
func TestMP3WithoutLAMETag(t *testing.T) {
	noLAME := bytes.Replace(readFixture(t, "vbr.mp3"), []byte("LAME"), []byte("XXXX"), 1)
	for _, c := range []struct {
		name   string
		data   []byte
		frames int64 // of MP3
		length int64
	}{
		{"no Xing frame", readFixture(t, "notag.mp3"), 13, -1},
		{"Xing frame without LAME tag", noLAME, 10, 10 * 1152},
	} {
		d := openBytes(t, c.data)
		got := mustDecodeAll(t, d)
		f := d.Format()
		if d.Len() != c.length || int64(len(got)/f.Channels) != c.frames*1152 {
			t.Errorf("%s: Len %d, %d frames; want Len %d, %d frames", c.name, d.Len(), len(got)/f.Channels, c.length, c.frames*1152)
		}
		// The correlation is lower than checkLossy asks: the frames before
		// and after the source count too, and notag.mp3 is 32 kbps stereo.
		if lag, corr := alignment(got, f, 0); lag != -576-529 || corr < 0.5 {
			t.Errorf("%s: the source starts at frame %d (correlation %.3f), want %d", c.name, -lag, corr, 576+529)
		}
		checkSeeks(t, openBytes(t, c.data), got)
	}
}

func TestMP3Refuses(t *testing.T) {
	header := func(b1, b2 byte) []byte {
		data := bytes.Clone(readFixture(t, "mono.mp3"))
		data[1], data[2] = b1, b2
		return data
	}
	// mono.mp3's first header is FF F3 68 C4: MPEG-2 Layer III, 48 kbps,
	// 16 kHz.
	for _, c := range []struct {
		name string
		data []byte
		want string
	}{
		{"MPEG-2.5", header(0xE3, 0x68), "MPEG-2.5 audio is not supported"},
		{"Layer II", header(0xF5, 0x68), "MPEG Layer 2 audio is not supported"},
		{"free format", header(0xF3, 0x08), "free-format MP3 is not supported"},
		{"ADTS", []byte("\xFF\xF1\x50\x80\x02\x1F\xFC\x00\x00\x00\x00\x00"), "ADTS AAC is not supported"},
	} {
		_, err := Open(bytes.NewReader(c.data))
		if !errors.Is(err, ErrUnsupported) || err.Error() != c.want {
			t.Errorf("%s: error %v, want ErrUnsupported %q", c.name, err, c.want)
		}
	}
}

// longMP3 is mono.mp3 with its frames of music repeated to n, and its tag
// saying so, made for measuring seeks on megabytes. Its frames are all 216
// bytes and stand alone (lame --nores). A Xing tag in place of the Info tag
// makes it, as far as the decoder knows, of variable bitrate.
func longMP3(t *testing.T, n int, vbr bool) []byte {
	t.Helper()
	data := readFixture(t, "mono.mp3")
	const size = 216
	tag := data[:size]
	frames := data[size:]
	out := bytes.Clone(tag)
	at := bytes.Index(out, []byte("Info"))
	if vbr {
		copy(out[at:], "Xing")
	}
	binary.BigEndian.PutUint32(out[at+8:], uint32(n))
	for i := range n {
		k := i % (len(frames) / size)
		out = append(out, frames[k*size:(k+1)*size]...)
	}
	return out
}

// TestMP3SeekCost measures seeks on 2 MB of MP3. At a constant bitrate a
// seek computes where its frame lies: one jump, and a few frames before it
// read. At a variable bitrate nothing says where a frame lies: a seek past
// the frames read so far reads the stream through to it, in one jump at
// most, and a seek back among them costs nothing more.
func TestMP3SeekCost(t *testing.T) {
	const n = 10000
	for _, c := range []struct {
		name     string
		vbr      bool
		maxBytes int64
	}{
		{"constant bitrate", false, streamReadThrough + 16<<10},
		{"variable bitrate", true, n * 216},
	} {
		t.Run(c.name, func(t *testing.T) {
			data := longMP3(t, n, c.vbr)
			r := newCountingReader(data)
			d, err := Open(r)
			if err != nil {
				t.Fatal(err)
			}
			if r.jumps > 0 || r.bytes > 4<<10 {
				t.Errorf("open: %d jumps, %d bytes", r.jumps, r.bytes)
			}
			rng := rand.New(rand.NewPCG(9, 10))
			p := make([]float32, 300)
			var worst int
			var read int64
			for range 50 {
				r.reset()
				if err := d.SeekFrame(rng.Int64N(d.Len())); err != nil {
					t.Fatal(err)
				}
				if _, err := d.Read(p); err != nil {
					t.Fatal(err)
				}
				worst = max(worst, r.jumps)
				read = max(read, r.bytes)
			}
			t.Logf("seek: at most %d jumps, %d KiB", worst, read>>10)
			if worst > 1 || read > c.maxBytes {
				t.Errorf("a seek made %d jumps and read %d bytes", worst, read)
			}
			// What a seek gives runs to the end: the frames are where it
			// counts them.
			at := d.Len() - 1000
			if err := d.SeekFrame(at); err != nil {
				t.Fatal(err)
			}
			if rest := mustDecodeAll(t, d); int64(len(rest)) != d.Len()-at {
				t.Errorf("after a seek to %d, %d frames to the end, want %d", at, len(rest), d.Len()-at)
			}
		})
	}
}

// TestMP3SeekPastEstimate checks a cold seek in an MP3 without a tag whose
// first frame is larger than the rest, as a VBR encoder's often is: the
// first frame's bitrate puts the target past the end of the file, where it
// is not. The file is mono.mp3's frames of music, which stand alone, after
// its first one made a frame of 160 kbps by ancillary data.
func TestMP3SeekPastEstimate(t *testing.T) {
	data := readFixture(t, "mono.mp3")
	const size = 216
	vbr := bytes.Clone(data[size : 2*size])
	vbr[2] = vbr[2]&0x0F | 14<<4 // the bitrate index of 160 kbps
	vbr = append(vbr, make([]byte, 720-size)...)
	vbr = append(vbr, data[2*size:]...)

	want := mustDecodeAll(t, openBytes(t, vbr))
	n := int64(len(want))
	for _, at := range []int64{n / 2, n - 700} {
		d := openBytes(t, vbr)
		if err := d.SeekFrame(at); err != nil {
			t.Fatal(err)
		}
		if got, err := decodeAll(d); err != nil || !equalSamples(got, want[at:]) {
			t.Errorf("seek to %d of %d: %d frames, %v", at, n, len(got), err)
		}
	}
}

// TestMP3MissingFrames checks that a file with fewer frames than its tag
// states gives the frames it holds and then io.ErrUnexpectedEOF.
func TestMP3MissingFrames(t *testing.T) {
	data := readFixture(t, "vbr.mp3")
	d := openBytes(t, data).(*mp3Decoder)
	want := mustDecodeAll(t, d)
	last := d.index[len(d.index)-1] // the offset of the last frame
	for name, cut := range map[string][]byte{
		"last frame missing": data[:last],
		"last frame cut":     data[:last+20],
	} {
		got, err := decodeAll(openBytes(t, cut))
		if !errors.Is(err, io.ErrUnexpectedEOF) || len(got) == 0 || !equalSamples(got, want[:len(got)]) {
			t.Errorf("%s: %d of %d samples, %v", name, len(got), len(want), err)
		}
	}
}

// TestMP3StreamError checks that an error of the stream reaches the caller
// as itself: the stream fails at the header of the fourth frame of music,
// which playback reads, and so do a seek in a VBR file, which reads the
// frames' headers through to its target, and one in a CBR file, which reads
// where its frame lies.
func TestMP3StreamError(t *testing.T) {
	for _, c := range []struct {
		name string
		seek int64
	}{
		{"vbr.mp3", 8000},
		{"notag.mp3", 14000},
	} {
		data := readFixture(t, c.name)
		d := openBytes(t, data).(*mp3Decoder)
		mustDecodeAll(t, d)
		stalled := func() Decoder {
			d, err := Open(stallingReader{bytes.NewReader(data), d.index[3]})
			if err != nil {
				t.Fatal(err)
			}
			return d
		}
		if _, err := decodeAll(stalled()); !errors.Is(err, errStalled) {
			t.Errorf("%s: decoding ends with %v, want the stream's error", c.name, err)
		}
		if err := stalled().SeekFrame(c.seek); !errors.Is(err, errStalled) {
			t.Errorf("%s: a seek ends with %v, want the stream's error", c.name, err)
		}
	}
}
