package decode

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"math/rand/v2"
	"testing"
)

// TestVorbisGapless checks Vorbis from libvorbis: the last page's granule
// ends the music.
func TestVorbisGapless(t *testing.T) {
	checkLossy(t, "stereo.ogg", 4817)
	checkLossy(t, "mono.ogg", 4817)
}

// oggPageBytes builds an Ogg page.
func oggPageBytes(flags byte, granule int64, serial, seq uint32, segs, body []byte) []byte {
	p := []byte("OggS\x00")
	p = append(p, flags)
	p = binary.LittleEndian.AppendUint64(p, uint64(granule))
	p = binary.LittleEndian.AppendUint32(p, serial)
	p = binary.LittleEndian.AppendUint32(p, seq)
	p = append(p, 0, 0, 0, 0, byte(len(segs)))
	p = append(append(p, segs...), body...)
	setOggCRC(p)
	return p
}

// setOggCRC sets the checksum of the page at the start of p.
func setOggCRC(p []byte) {
	binary.LittleEndian.PutUint32(p[22:], 0)
	n := 27 + int(p[26])
	for _, s := range p[27 : 27+int(p[26])] {
		n += int(s)
	}
	var c uint32
	for _, x := range p[:n] {
		c = c<<8 ^ oggCRC[byte(c>>24)^x]
	}
	binary.LittleEndian.PutUint32(p[22:], c)
}

// splitOggPage returns a copy of data with the page at off split after
// its first k lacing values, inside a packet. The first part has the
// granule given: -1 if it completes no packet.
func splitOggPage(t *testing.T, data []byte, off int64, k int, granule int64) []byte {
	t.Helper()
	p, err := readOggPage(bytes.NewReader(data), off)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, s := range p.segs[:k] {
		n += int(s)
	}
	if p.segs[k-1] != 255 {
		t.Fatal("the split is not inside a packet")
	}
	seq := binary.LittleEndian.Uint32(data[off+18:])
	a := oggPageBytes(p.flags&^4, granule, p.serial, seq, p.segs[:k], p.body[:n])
	b := oggPageBytes(p.flags&^2|1, p.granule, p.serial, seq, p.segs[k:], p.body[n:])
	return bytes.Join([][]byte{data[:off], a, b, data[p.end:]}, nil)
}

// TestVorbisContinuedPackets checks packets that run from one page on to
// the next, with pages between that complete none: the setup header
// across two pages, and the first packet of audio across the first page of
// audio and a page with no granule.
func TestVorbisContinuedPackets(t *testing.T) {
	data := readFixture(t, "stereo.ogg")
	want := mustDecodeAll(t, openBytes(t, data))
	// stereo.ogg's pages start at 0, 58 (the comment header in 1 lacing
	// value, the setup header in 13), 3389 (audio, the first packet in 2)
	// and 4469. Header pages have granule 0.
	split := splitOggPage(t, data, 3389, 1, -1)
	split = splitOggPage(t, split, 58, 4, 0)
	got := mustDecodeAll(t, openBytes(t, split))
	if !equalSamples(got, want) {
		t.Fatalf("split pages decode to %d samples, want the %d of the file", len(got), len(want))
	}
	checkSeeks(t, openBytes(t, split), want)
}

func TestVorbisRefuses(t *testing.T) {
	data := readFixture(t, "stereo.ogg")
	surround := bytes.Clone(data)
	surround[28+11] = 6 // the identification header's channels
	setOggCRC(surround)
	chained := bytes.Clone(data)
	for off := 0; off < len(data); {
		p, err := readOggPage(bytes.NewReader(data), int64(off))
		if err != nil {
			t.Fatal(err)
		}
		page := bytes.Clone(data[off:p.end])
		page[14]++ // the serial number
		setOggCRC(page)
		chained = append(chained, page...)
		off = int(p.end)
	}
	opus := oggPageBytes(2, 0, 1, 0, []byte{19}, []byte("OpusHead\x01\x02\x38\x01\x80\xBB\x00\x00\x00\x00\x00"))
	for _, c := range []struct {
		name string
		data []byte
		want string
	}{
		{"5.1", surround, "5.1 audio is not supported"},
		{"chained", chained, "chained Ogg files are not supported"},
		{"Opus", opus, "Opus is not supported"},
	} {
		_, err := Open(bytes.NewReader(c.data))
		if !errors.Is(err, ErrUnsupported) || err.Error() != c.want {
			t.Errorf("%s: error %v, want ErrUnsupported %q", c.name, err, c.want)
		}
	}
}

// longVorbis is the headers of stereo.ogg followed by one of its packets
// of audio repeated n times, in pages of up to 15 lacing values, so that
// packets run across pages, made for measuring seeks on megabytes. Each
// packet after the first decodes to the same frames, period.
func longVorbis(t *testing.T, n int) (data []byte, period []float32) {
	t.Helper()
	fixture := readFixture(t, "stereo.ogg")
	d := openBytes(t, fixture).(*vorbisDecoder)
	d.s.at(d.dataStart)
	packet, _, err := d.s.packet(true)
	if err != nil {
		t.Fatal(err)
	}
	packet = bytes.Clone(packet)
	d.v.Clear()
	for range 2 {
		if period, err = d.v.Decode(packet); err != nil {
			t.Fatal(err)
		}
	}
	frames := int64(len(period) / 2)

	data = bytes.Clone(fixture[:d.dataStart])
	var laces []byte
	for range n {
		for k := len(packet); k >= 0; k -= 255 {
			laces = append(laces, byte(min(k, 255)))
		}
	}
	seq := uint32(3)
	done, body := 0, 0
	for i := 0; i < len(laces); i += 15 {
		segs := laces[i:min(i+15, len(laces))]
		size := 0
		for _, s := range segs {
			size += int(s)
			if s < 255 {
				done++
			}
		}
		var flags byte
		if i > 0 && laces[i-1] == 255 {
			flags |= 1
		}
		if i+15 >= len(laces) {
			flags |= 4
		}
		granule := int64(-1)
		if done > 0 {
			granule = int64(done-1) * frames
		}
		whole := bytes.Repeat(packet, n)
		data = append(data, oggPageBytes(flags, granule, d.s.serial, seq, segs, whole[body:body+size])...)
		body += size
		seq++
	}
	return data, period
}

// TestVorbisSeekCost measures opening and seeking on 2.5 MB of Vorbis.
// Opening reads the headers, the last page and the first page of audio. A
// seek narrows a bracket of pages, halving it at least every two probes
// until it is within scanBytes: at most 2·⌈log2(2.5 MB / 256 KiB)⌉ + 2 = 10
// jumps on this file.
func TestVorbisSeekCost(t *testing.T) {
	data, period := longVorbis(t, 9000)
	r := newCountingReader(data)
	d, err := Open(r)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d KiB; open: %d jumps, %d KiB", len(data)>>10, r.jumps, r.bytes>>10)
	if r.jumps > 2 || r.bytes > 128<<10 {
		t.Errorf("open: %d jumps, %d bytes", r.jumps, r.bytes)
	}
	frames := int64(len(period) / 2)
	if d.Len() != 8999*frames {
		t.Fatalf("Len %d, want %d", d.Len(), 8999*frames)
	}
	rng := rand.New(rand.NewPCG(11, 12))
	p := make([]float32, 600)
	var jumps, worst int
	const seeks = 50
	for range seeks {
		at := rng.Int64N(d.Len())
		r.reset()
		if err := d.SeekFrame(at); err != nil {
			t.Fatal(err)
		}
		n, err := d.Read(p)
		if err != nil {
			t.Fatal(err)
		}
		for k := range 2 * n {
			if p[k] != period[(2*at+int64(k))%int64(len(period))] {
				t.Fatalf("seek to %d: frames differ", at)
			}
		}
		jumps += r.jumps
		worst = max(worst, r.jumps)
	}
	t.Logf("seek: %.2f jumps on average, %d at most", float64(jumps)/seeks, worst)
	if worst > 10 {
		t.Errorf("a seek made %d jumps, want at most 10", worst)
	}
	// What a seek gives runs to the end: the pages are where it counts
	// them.
	at := d.Len() - 3*frames/2
	if err := d.SeekFrame(at); err != nil {
		t.Fatal(err)
	}
	if rest := mustDecodeAll(t, d); int64(len(rest)/2) != d.Len()-at {
		t.Errorf("after a seek to %d, %d frames to the end, want %d", at, len(rest)/2, d.Len()-at)
	}
}

// withLastGranule returns a copy of an Ogg fixture with the granule of its
// last page set to granule.
func withLastGranule(t *testing.T, name string, granule int64) []byte {
	t.Helper()
	data := bytes.Clone(readFixture(t, name))
	last, err := lastOggPage(bytes.NewReader(data), 0, int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	binary.LittleEndian.PutUint64(data[last.off+6:], uint64(granule))
	setOggCRC(data[last.off:])
	return data
}

// TestVorbisOnePageOffset checks a stream whose audio lies on one page, the
// last, with a granule past the frames its packets decode to, as an FFmpeg
// stream copy cut leaves it: the stream starts at that offset, and every
// frame plays, as libvorbisfile, libsndfile and FFmpeg play it. mono.ogg's
// packets decode to 4864 frames, of which its granule of 4817 trims the
// last 47.
func TestVorbisOnePageOffset(t *testing.T) {
	want := mustDecodeAll(t, openBytes(t, readFixture(t, "mono.ogg")))
	data := withLastGranule(t, "mono.ogg", 4864+456)
	d := openBytes(t, data)
	got, err := decodeAll(d)
	if d.Len() != 4864 || err != nil || len(got) != 4864 || !equalSamples(got[:4817], want) {
		t.Fatalf("Len %d, %d frames, %v; want 4864 frames, the first 4817 those of mono.ogg", d.Len(), len(got), err)
	}
	checkSeeks(t, openBytes(t, data), got)
}

// TestVorbisMissingAudio checks that a stream whose packets end before the
// last page's granule gives the frames they hold and then
// io.ErrUnexpectedEOF.
func TestVorbisMissingAudio(t *testing.T) {
	want := mustDecodeAll(t, openBytes(t, readFixture(t, "stereo.ogg")))
	d := openBytes(t, withLastGranule(t, "stereo.ogg", 6000))
	got, err := decodeAll(d)
	if d.Len() != 6000 || !errors.Is(err, io.ErrUnexpectedEOF) || len(got) < len(want) || !equalSamples(got[:len(want)], want) {
		t.Fatalf("Len %d, %d samples, %v", d.Len(), len(got), err)
	}
}

// TestVorbisStreamError checks that an error of the stream while the
// headers are read reaches the caller as itself.
func TestVorbisStreamError(t *testing.T) {
	data := readFixture(t, "stereo.ogg")
	// The setup header lies on the page from 58 to 3389.
	if _, err := Open(stallingReader{bytes.NewReader(data), 1000}); !errors.Is(err, errStalled) {
		t.Fatalf("open: %v, want the stream's error", err)
	}
}
