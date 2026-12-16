package decode

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"math/rand/v2"
	"slices"
	"testing"
)

// TestALACDecodesExactly compares each ALAC fixture with the source it was
// made from, at its bit depth.
func TestALACDecodesExactly(t *testing.T) {
	for _, c := range []struct {
		name   string
		want   Format
		frames int
		gain   float64
	}{
		{"alac16.m4a", Format{8000, 2, 16}, 1000, 1},
		{"alacraw.m4a", Format{8000, 2, 16}, 1000, 1},
		{"alac24.m4a", Format{8000, 2, 24}, 4633, 0x1p-4},
		{"alacmono.m4a", Format{8000, 1, 24}, 1000, 1},
	} {
		data := readFixture(t, c.name)
		d := openBytes(t, data)
		got := mustDecodeAll(t, d)
		if d.Format() != c.want || d.Len() != int64(c.frames) || len(got) != c.frames*c.want.Channels {
			t.Errorf("%s: %+v, Len %d, %d samples", c.name, d.Format(), d.Len(), len(got))
			continue
		}
		scale := math.Ldexp(1, c.want.Bits-1)
		for i, s := range got {
			v := math.Round(c.gain*sourceSample(i/c.want.Channels, i%c.want.Channels, 8000)*scale) / scale
			if s != float32(v) {
				t.Errorf("%s: sample %d is %v, want %v", c.name, i, s, v)
				break
			}
		}
		checkSeeks(t, openBytes(t, data), got)
	}
}

// TestAACGapless checks AAC from FFmpeg, whose edit list states the priming
// and the length, and from Apple's encoder, whose iTunSMPB does.
func TestAACGapless(t *testing.T) {
	checkLossy(t, "aac.m4a", 4817)
	checkLossy(t, "aacmono.m4a", 4817)
}

// mp4Patch returns a copy of an MP4 fixture with the bytes at the n-th
// occurrence of find, offset by at, replaced by repl.
func mp4Patch(t *testing.T, name, find string, n, at int, repl []byte) []byte {
	t.Helper()
	data := bytes.Clone(readFixture(t, name))
	i := -1
	for range n + 1 {
		j := bytes.Index(data[i+1:], []byte(find))
		if j < 0 {
			t.Fatalf("%s: no %q", name, find)
		}
		i += 1 + j
	}
	copy(data[i+at:], repl)
	return data
}

func TestMP4Refuses(t *testing.T) {
	// The 'alac' box inside the sample entry holds the magic cookie after
	// its version and flags: the bit depth is the cookie's sixth byte, the
	// channels its tenth.
	cookie := 4 + 4
	// The ASC in aac.m4a is 0x1410: AAC-LC at 16 kHz, stereo. Object type 5
	// is HE-AAC; heaac.m4a, from Apple's encoder, signals it by a sync
	// extension after the AAC-LC config, and without that only in its
	// packets.
	he := readFixture(t, "heaac.m4a")
	ext := bytes.Index(he, []byte{0x14, 0x10, 0x56, 0xE5})
	inBand := bytes.Clone(he)
	copy(inBand[ext+2:], []byte{0, 0, 0})
	for _, c := range []struct {
		name string
		data []byte
		want string
	}{
		{"DRM", mp4Patch(t, "aac.m4a", "mp4a", 0, 0, []byte("drms")), "DRM-protected audio is not supported"},
		{"5.1 AAC", mp4Patch(t, "aac.m4a", "mp4a", 0, 20, []byte{0, 6}), "5.1 audio is not supported"},
		{"HE-AAC", mp4Patch(t, "aac.m4a", "\x14\x10", 0, 0, []byte{0x2C}), "HE-AAC is not supported"},
		{"HE-AAC, sync extension", he, "HE-AAC is not supported"},
		{"HE-AAC, in its packets", inBand, "HE-AAC is not supported"},
		{"fragmented", mp4Patch(t, "aac.m4a", "udta", 0, 0, []byte("mvex")), "fragmented MP4 is not supported"},
		{"32-bit ALAC", mp4Patch(t, "alac16.m4a", "alac", 1, cookie+5, []byte{32}), "32-bit ALAC is not supported"},
		{"5.1 ALAC", mp4Patch(t, "alac16.m4a", "alac", 1, cookie+9, []byte{6}), "5.1 audio is not supported"},
		{"FLAC in MP4", mp4Patch(t, "alac16.m4a", "alac", 0, 0, []byte("fLaC")), "FLAC in MP4 is not supported"},
	} {
		_, err := Open(bytes.NewReader(c.data))
		if !errors.Is(err, ErrUnsupported) || err.Error() != c.want {
			t.Errorf("%s: error %v, want ErrUnsupported %q", c.name, err, c.want)
		}
	}
}

// m4a is an MP4 file of one sound track, built for measuring opening and
// seeking on more packets than a fixture holds.
type m4a struct {
	entry     []byte // the sample entry, from a fixture
	timescale uint32
	frames    uint32 // per packet
	packets   [][]byte
	moovFirst bool
	cover     int       // bytes of a cover in the metadata
	edits     []mp4Edit // start -1 for an empty edit
	constSize bool      // stsz states one size for every packet, the first's
}

func box4(typ string, parts ...[]byte) []byte {
	body := bytes.Join(parts, nil)
	return append(binary.BigEndian.AppendUint32([]byte(nil), uint32(8+len(body))), append([]byte(typ), body...)...)
}

func u32s(v ...uint32) []byte {
	var b []byte
	for _, x := range v {
		b = binary.BigEndian.AppendUint32(b, x)
	}
	return b
}

func (m m4a) build() []byte {
	ftyp := box4("ftyp", []byte("M4A "), u32s(0), []byte("M4A isom"))
	mdat := box4("mdat", m.packets...)
	n := uint32(len(m.packets))
	moov := func(dataAt uint32) []byte {
		var sizes []uint32
		for _, p := range m.packets {
			sizes = append(sizes, uint32(len(p)))
		}
		stsz := box4("stsz", u32s(0, 0, n), u32s(sizes...))
		if m.constSize {
			stsz = box4("stsz", u32s(0, sizes[0], n))
		}
		stbl := box4("stbl",
			box4("stsd", u32s(0, 1), m.entry),
			box4("stts", u32s(0, 1, n, m.frames)),
			box4("stsc", u32s(0, 1, 1, n, 1)),
			stsz,
			box4("stco", u32s(0, 1, dataAt)))
		mdia := box4("mdia",
			box4("mdhd", u32s(0, 0, 0, m.timescale, n*m.frames, 0)),
			box4("hdlr", u32s(0, 0), []byte("soun"), make([]byte, 13)),
			box4("minf", stbl))
		ilst := box4("ilst", box4("covr", box4("data", u32s(13, 0), make([]byte, m.cover))))
		return box4("moov",
			box4("mvhd", u32s(0, 0, 0, m.timescale, n*m.frames), make([]byte, 80)),
			box4("trak", m.edts(), mdia),
			box4("udta", box4("meta", u32s(0), box4("hdlr", make([]byte, 25)), ilst)))
	}
	if m.moovFirst {
		head := len(ftyp) + len(moov(0))
		return bytes.Join([][]byte{ftyp, moov(uint32(head + 8)), mdat}, nil)
	}
	return bytes.Join([][]byte{ftyp, mdat, moov(uint32(len(ftyp) + 8))}, nil)
}

// edts returns the edit list box of m, if it has one.
func (m m4a) edts() []byte {
	if len(m.edits) == 0 {
		return nil
	}
	list := u32s(0, uint32(len(m.edits)))
	for _, e := range m.edits {
		list = append(list, u32s(uint32(e.duration), uint32(e.start), e.rate)...)
	}
	return box4("edts", box4("elst", list))
}

// longM4A repeats the first packet of an MP4 fixture n times.
func longM4A(t *testing.T, name string, n int, moovFirst bool) (m4a, []float32) {
	t.Helper()
	data := readFixture(t, name)
	d := openBytes(t, data).(*mp4Decoder)
	i := bytes.Index(data, []byte("stsd")) - 4
	stsd := data[i : i+int(binary.BigEndian.Uint32(data[i:]))]
	packet := data[d.offs[0] : d.offs[0]+int64(d.sizes[0])]
	m := m4a{
		entry:     stsd[16:],
		timescale: uint32(d.format.Rate),
		frames:    uint32(d.packetFrames),
		moovFirst: moovFirst,
		cover:     1 << 20,
	}
	for range n {
		m.packets = append(m.packets, packet)
	}
	// Every packet but the first decodes to the same frames: those of the
	// packet after itself.
	pcm, err := d.codec.decode(nil, packet)
	if err == nil {
		pcm, err = d.codec.decode(nil, packet)
	}
	if err != nil {
		t.Fatal(err)
	}
	return m, pcm
}

// TestMP4SeekCost measures what opening and seeking cost on files of a few
// megabytes with a cover of 1 MiB, counted as a network stream charges.
// Opening reads the movie header wherever it lies, passing over the cover,
// and the first packet; a seek reads the packets it decodes, after at most
// one jump.
func TestMP4SeekCost(t *testing.T) {
	for _, c := range []struct {
		name      string
		fixture   string
		packets   int
		moovFirst bool
		openJumps int
	}{
		// The movie header at the end: a jump to it, one past the cover,
		// one back to the first packet.
		{"ALAC, movie header last", "alac24.m4a", 250, false, 3},
		{"ALAC, movie header first", "alac24.m4a", 250, true, 1},
		{"AAC, movie header last", "aac.m4a", 8000, false, 3},
	} {
		t.Run(c.name, func(t *testing.T) {
			m, period := longM4A(t, c.fixture, c.packets, c.moovFirst)
			data := m.build()
			r := newCountingReader(data)
			d, err := Open(r)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("%d KiB; open: %d jumps, %d KiB", len(data)>>10, r.jumps, r.bytes>>10)
			if r.jumps > c.openJumps || r.bytes > 128<<10 {
				t.Errorf("open: %d jumps, %d bytes", r.jumps, r.bytes)
			}
			ch := d.Format().Channels
			frames := int64(m.frames)
			if d.Len() != int64(len(m.packets))*frames {
				t.Fatalf("Len %d", d.Len())
			}
			rng := rand.New(rand.NewPCG(7, 8))
			p := make([]float32, 300*ch)
			var worst int
			var read int64
			for range 50 {
				at := rng.Int64N(d.Len()-frames) + frames
				r.reset()
				if err := d.SeekFrame(at); err != nil {
					t.Fatal(err)
				}
				n, err := d.Read(p)
				if err != nil {
					t.Fatal(err)
				}
				worst = max(worst, r.jumps)
				read = max(read, r.bytes)
				for k := range n * ch {
					if p[k] != period[(at*int64(ch)+int64(k))%int64(len(period))] {
						t.Fatalf("seek to %d: frames differ", at)
					}
				}
			}
			t.Logf("seek: at most %d jumps, %d KiB", worst, read>>10)
			// A jump short of streamReadThrough reads the gap through.
			if worst > 1 || read > streamReadThrough+3*int64(len(m.packets[0]))+64<<10 {
				t.Errorf("a seek made %d jumps and read %d bytes", worst, read)
			}
			// What a seek gives runs to the end: the packets are where it
			// counts them.
			at := d.Len() - 3*frames/2
			if err := d.SeekFrame(at); err != nil {
				t.Fatal(err)
			}
			if rest := mustDecodeAll(t, d); int64(len(rest)/ch) != d.Len()-at {
				t.Errorf("after a seek to %d, %d frames to the end, want %d", at, len(rest)/ch, d.Len()-at)
			}
		})
	}
}

// TestMP4EditList checks edit lists of aac.m4a's packets. FFmpeg writes one
// edit of the media, after an empty edit when the track starts late: the
// empty edit is passed over, and the media edit's start and duration trim
// the priming and the padding. An edit list that trimming cannot play is
// passed over too, and every frame plays: the whole track serves a listener
// better than a refusal.
func TestMP4EditList(t *testing.T) {
	data := readFixture(t, "aac.m4a")
	d := openBytes(t, data).(*mp4Decoder)
	want := mustDecodeAll(t, d)
	i := bytes.Index(data, []byte("stsd")) - 4
	m := m4a{entry: data[i+16 : i+int(binary.BigEndian.Uint32(data[i:]))], timescale: 16000, frames: 1024}
	for k, off := range d.offs {
		m.packets = append(m.packets, data[off:off+int64(d.sizes[k])])
	}
	all := int64(len(m.packets)) * 1024
	media := mp4Edit{duration: 4817, start: 1024, rate: 1 << 16}
	for _, c := range []struct {
		name  string
		edits []mp4Edit
		start int64 // where aac.m4a's frames begin in those decoded
		len   int64
	}{
		{"one edit", []mp4Edit{media}, 0, 4817},
		{"after an empty edit", []mp4Edit{{duration: 4000, start: -1, rate: 1 << 16}, media}, 0, 4817},
		{"two cuts", []mp4Edit{{2000, 1024, 1 << 16}, {2817, 4024, 1 << 16}}, 1024, all},
		{"half speed", []mp4Edit{{4817, 1024, 1 << 15}}, 1024, all},
	} {
		m.edits = c.edits
		d := openBytes(t, m.build())
		got := mustDecodeAll(t, d)
		if d.Len() != c.len || int64(len(got)) != 2*c.len || !equalSamples(got[2*c.start:2*(c.start+4817)], want) {
			t.Errorf("%s: Len %d, %d samples; want %d frames holding those of aac.m4a from frame %d",
				c.name, d.Len(), len(got), c.len, c.start)
		}
	}
}

// TestMP4MissingPackets checks that a file with fewer packets, or packets
// of fewer frames, than its movie header states gives the frames it holds
// and then io.ErrUnexpectedEOF.
func TestMP4MissingPackets(t *testing.T) {
	data := readFixture(t, "alac24.m4a") // the movie header first, two packets
	d := openBytes(t, data).(*mp4Decoder)
	want := mustDecodeAll(t, d)
	got, err := decodeAll(openBytes(t, data[:d.offs[1]+100]))
	if !errors.Is(err, io.ErrUnexpectedEOF) || len(got) != 2*4096 || !equalSamples(got, want[:len(got)]) {
		t.Errorf("second packet cut: %d samples, %v", len(got), err)
	}

	// alac16.m4a's one packet of 1000 frames, stated as 4096.
	m, _ := longM4A(t, "alac16.m4a", 1, true)
	d2 := openBytes(t, m.build())
	got, err = decodeAll(d2)
	if d2.Len() != 4096 || !errors.Is(err, io.ErrUnexpectedEOF) || len(got) != 2*1000 {
		t.Errorf("short packet: Len %d, %d samples, %v", d2.Len(), len(got), err)
	}

	// Three packets under one size in stsz, the file cut in the third.
	m, pcm := longM4A(t, "alac24.m4a", 3, true)
	m.constSize = true
	data = m.build()
	got, err = decodeAll(openBytes(t, data[:len(data)-len(m.packets[2])/2]))
	if !errors.Is(err, io.ErrUnexpectedEOF) || len(got) != 2*len(pcm) || !equalSamples(got, slices.Concat(pcm, pcm)) {
		t.Errorf("third packet cut, one size in stsz: %d samples, %v", len(got), err)
	}
}

// TestMP4Damaged checks that damaged movie headers are an error: a sample
// entry shorter than its fields, and containers nested in themselves 2^21
// deep, which a walk into each would follow to the end of the stack.
func TestMP4Damaged(t *testing.T) {
	const depth = 1 << 21
	nested := make([]byte, 8*depth)
	for i := range depth {
		binary.BigEndian.PutUint32(nested[8*i:], uint32(8*(depth-i)))
		copy(nested[8*i+4:], "mdia")
	}
	for name, data := range map[string][]byte{
		"short sample entry": mp4Patch(t, "aac.m4a", "mp4a", 0, -4, u32s(20)),
		"nested containers":  append(box4("ftyp", []byte("M4A "), u32s(0)), box4("moov", box4("trak", nested))...),
	} {
		if _, err := Open(bytes.NewReader(data)); err == nil || errors.Is(err, ErrUnsupported) {
			t.Errorf("%s: error %v", name, err)
		}
	}
}
