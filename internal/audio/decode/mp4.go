package decode

import (
	"encoding/binary"
	"errors"
	"io"
	"strconv"
	"strings"
)

// MP4 (.m4a) is read here: the movie header, wherever it lies, gives every
// packet's place, so playback reads only packets and a seek goes straight
// to one. The codecs are aac.go's and alac.go's.

func isMP4(head []byte) bool { return string(head[4:8]) == "ftyp" }

const (
	// maxTable bounds a sample table box read into memory: 4 MiB packets'
	// sizes and offsets, more than a day of AAC.
	maxTable = 32 << 20
	// maxPackets bounds the packets of a track, which size its index.
	maxPackets = 1 << 22
	// maxPacket bounds the bytes of one packet.
	maxPacket = 1 << 20
	// maxBox bounds the other boxes read into memory: a sample
	// description, an edit list, a metadata item.
	maxBox = 64 << 10
)

var errBadMP4 = errors.New("mp4: bad file")

// mp4Codec decodes the packets of a track.
type mp4Codec interface {
	// decode appends the frames of packet to pcm.
	decode(pcm []float32, packet []byte) ([]float32, error)
	// reset forgets the packets decoded before, after a seek.
	reset()
}

type mp4Decoder struct {
	r      io.ReadSeeker
	codec  mp4Codec
	format Format
	offs   []int64
	sizes  []uint32
	// packetFrames is how many frames every packet but the last decodes
	// to; preroll is how many packets before a seek's target are decoded
	// for the sound they leave in the decoder.
	packetFrames int64
	preroll      int
	start        int64 // the decoded frame where the music starts
	length       int64

	next   int       // the packet decoded next
	pos    int64     // the frame Read gives next
	skip   int64     // decoded frames to drop before it
	pcm    []float32 // decoded frames not yet read
	buf    []float32 // what pcm lies in
	packet []byte
	err    error // what Read returns until Seek
}

// mp4Track is what the movie header says of the first sound track.
type mp4Track struct {
	sound      bool
	entry      string // the sample entry's type, such as "mp4a"
	config     []byte // the AudioSpecificConfig or ALAC magic cookie
	channels   int    // as the sample entry says
	objectType byte   // of an "mp4a" entry: what its esds says it holds
	timescale  int64
	duration   int64 // of all the packets, in timescale units
	sizes      []uint32
	chunks     []int64
	stsc       []byte
	edits      []mp4Edit
}

// mp4Edit is an edit of media in an edit list: duration in the movie's
// timescale, start in the track's.
type mp4Edit struct {
	duration, start int64
	rate            uint32
}

func openMP4(r io.ReadSeeker) (Decoder, error) {
	start, err := r.Seek(0, io.SeekCurrent)
	if err != nil {
		return nil, err
	}
	size, err := r.Seek(0, io.SeekEnd)
	if err != nil {
		return nil, err
	}

	// The top-level boxes, passing over the media data with a seek: the
	// movie header may follow it, at the end of the file.
	var moov *box
	err = boxes(r, start, size, func(b box) (bool, error) {
		if b.typ == "moov" {
			moov = &b
		}
		return moov == nil, nil
	})
	if err != nil {
		return nil, err
	}
	if moov == nil {
		return nil, errors.New("mp4: no movie header")
	}
	var t mp4Track
	var movieScale int64
	var smpb string
	if err := readMoov(r, *moov, &t, &movieScale, &smpb); err != nil {
		return nil, err
	}
	if !t.sound {
		return nil, errors.New("mp4: no sound track")
	}

	d := &mp4Decoder{r: r}
	switch t.entry {
	case "mp4a":
		switch {
		case t.channels > 2:
			return nil, unsupportedChannels(t.channels)
		case t.objectType == 0x69 || t.objectType == 0x6B:
			return nil, unsupported("MP3 in MP4 is not supported")
		case t.objectType != 0x40 && t.objectType != 0x67 || t.config == nil:
			return nil, unsupported("this kind of AAC is not supported")
		}
		c, err := newAAC(t.config)
		if err != nil {
			return nil, err
		}
		d.codec, d.packetFrames, d.preroll = c, aacFrames, 1
		d.format = Format{Rate: c.d.SampleRate(), Channels: c.channels}
	case "alac":
		c, err := newALAC(t.config)
		if err != nil {
			return nil, err
		}
		d.codec, d.packetFrames = c, int64(c.frameLength)
		d.format = Format{Rate: int(binary.BigEndian.Uint32(t.config[20:])), Channels: c.channels, Bits: c.bitDepth}
	case "drms", "enca":
		return nil, unsupported("DRM-protected audio is not supported")
	case "fLaC":
		return nil, unsupported("FLAC in MP4 is not supported")
	case "Opus":
		return nil, unsupported("Opus is not supported")
	case "ac-3", "ec-3":
		return nil, unsupported("Dolby Digital audio is not supported")
	default:
		return nil, unsupported("this kind of MP4 audio is not supported")
	}
	rate := int64(d.format.Rate)
	if rate <= 0 || rate > maxRate || t.timescale <= 0 || movieScale <= 0 {
		return nil, errBadMP4
	}
	if d.offs, d.sizes, err = t.packets(); err != nil {
		return nil, err
	}

	// Where the music lies in the decoded frames. AAC begins with the
	// encoder's priming and ends with its padding: the edit list says
	// what to play, else iTunes' iTunSMPB does. Without either, every
	// frame plays. An edit list of more than one cut, or of another speed,
	// is passed over as if there were none: trimming the ends cannot play
	// it, and the whole track serves a listener better than a refusal.
	frames := func(v, scale int64) int64 { return min(max(v, 0), 1<<42) * rate / scale }
	total := min(int64(len(d.offs))*d.packetFrames, frames(t.duration, t.timescale))
	d.length = total
	prime, pad, n, smpbOK := parseSMPB(smpb)
	switch e := t.edits; {
	case len(e) == 1 && e[0].rate == 1<<16:
		d.start = frames(e[0].start, t.timescale)
		d.length = total - d.start
		if e[0].duration > 0 {
			d.length = min(d.length, frames(e[0].duration, movieScale))
		}
	case smpbOK:
		d.start = prime
		d.length = total - prime - pad
		if n > 0 {
			d.length = min(total-prime, n)
		}
	}
	if d.start > total || d.length < 0 {
		return nil, errBadMP4
	}

	// The first packet tells HE-AAC signalled only by what it carries.
	if err := d.decodePacket(); err != nil {
		return nil, err
	}
	return d, d.SeekFrame(0)
}

// readMoov reads what it needs of the movie header: the movie's timescale,
// the first sound track and iTunes' gapless information.
func readMoov(r io.ReadSeeker, moov box, t *mp4Track, movieScale *int64, smpb *string) error {
	return boxes(r, moov.off, moov.end, func(b box) (bool, error) {
		switch b.typ {
		case "mvhd":
			p, err := b.read(r, 24)
			if err != nil {
				return false, err
			}
			*movieScale = timescale(p)
		case "mvex":
			return false, unsupported("fragmented MP4 is not supported")
		case "trak":
			if t.sound {
				break
			}
			var trak mp4Track
			if err := readTrak(r, b, &trak); err != nil {
				return false, err
			}
			if trak.sound {
				*t = trak
			}
		case "udta":
			return true, readUdta(r, b, smpb)
		}
		return true, nil
	})
}

// timescale reads the timescale of a movie or media header, after two
// times of 32 bits in version 0 and of 64 bits in version 1.
func timescale(p []byte) int64 {
	at := 12
	if len(p) > 0 && p[0] == 1 {
		at = 20
	}
	if len(p) < at+4 {
		return 0
	}
	return int64(binary.BigEndian.Uint32(p[at:]))
}

// mp4Parents names the box that each container the decoder reads lies in.
// One found elsewhere is passed over: nested in itself, it would take the
// walk, and the stack, as deep as the file is long. The handler that tells
// a sound track lies in mdia, and QuickTime writes another, of the data,
// in minf.
var mp4Parents = map[string]string{
	"edts": "trak", "mdia": "trak", "minf": "mdia", "stbl": "minf",
	"hdlr": "mdia", "meta": "udta", "ilst": "meta",
}

func readTrak(r io.ReadSeeker, trak box, t *mp4Track) error {
	return boxes(r, trak.off, trak.end, func(b box) (bool, error) {
		if parent, ok := mp4Parents[b.typ]; ok && parent != trak.typ {
			return true, nil
		}
		var err error
		switch b.typ {
		case "edts", "mdia", "minf", "stbl":
			err = readTrak(r, b, t)
		case "hdlr":
			var p []byte
			p, err = b.read(r, 12)
			t.sound = len(p) == 12 && string(p[8:12]) == "soun"
		case "mdhd":
			var p []byte
			p, err = b.read(r, 24)
			t.timescale = timescale(p)
		case "elst":
			err = t.readEdits(r, b)
		case "stsd":
			err = t.readEntry(r, b)
		case "stts":
			err = t.readDurations(r, b)
		case "stsz", "stz2":
			err = t.readSizes(r, b)
		case "stco", "co64":
			err = t.readChunks(r, b)
		case "stsc":
			t.stsc, err = b.all(r, maxTable)
		}
		return true, err
	})
}

func (t *mp4Track) readEdits(r io.ReadSeeker, b box) error {
	p, err := b.all(r, maxBox)
	if err != nil || len(p) < 8 {
		return err
	}
	n := int(binary.BigEndian.Uint32(p[4:]))
	width := 4
	if p[0] == 1 {
		width = 8
	}
	p = p[8:]
	for range min(n, len(p)/(2*width+4)) {
		var e mp4Edit
		if width == 8 {
			e.duration, e.start = int64(binary.BigEndian.Uint64(p)), int64(binary.BigEndian.Uint64(p[8:]))
		} else {
			e.duration, e.start = int64(binary.BigEndian.Uint32(p)), int64(int32(binary.BigEndian.Uint32(p[4:])))
		}
		e.rate = binary.BigEndian.Uint32(p[2*width:])
		// An empty edit, of start -1, delays the track in the movie's
		// time, which a player of the track alone has no use for.
		if e.start >= 0 {
			t.edits = append(t.edits, e)
		}
		p = p[2*width+4:]
	}
	return nil
}

// readEntry reads the first sample description: the codec, its
// configuration and the channels.
func (t *mp4Track) readEntry(r io.ReadSeeker, b box) error {
	p, err := b.all(r, maxBox)
	if err != nil {
		return err
	}
	// An audio sample entry: 8 bytes of box header, 8 of reserved fields
	// and the data reference, 20 of QuickTime's version, channels, sample
	// size and rate, then boxes. QuickTime's versions 1 and 2 add 16 and 36
	// bytes.
	if len(p) < 8+36 || binary.BigEndian.Uint32(p[4:]) == 0 {
		return errBadMP4
	}
	entry := p[8:]
	n := binary.BigEndian.Uint32(entry)
	if n < 36 || int64(n) > int64(len(entry)) {
		return errBadMP4
	}
	entry = entry[:n]
	t.entry = string(entry[4:8])
	t.channels = int(binary.BigEndian.Uint16(entry[24:]))
	children := 36
	switch binary.BigEndian.Uint16(entry[16:]) {
	case 1:
		children += 16
	case 2:
		children += 36
	}
	for c := entry[min(children, len(entry)):]; len(c) >= 8; {
		n := int(binary.BigEndian.Uint32(c))
		if n < 8 || n > len(c) {
			break
		}
		body := c[8:n]
		switch string(c[4:8]) {
		case "wave":
			// QuickTime's wrapping of the boxes that follow.
			c = body
			continue
		case "esds":
			t.objectType, t.config = parseESDS(body)
		case "alac":
			if len(body) >= 4+24 {
				t.config = body[4 : 4+24]
			}
		}
		c = c[n:]
	}
	return nil
}

// parseESDS returns the object type and the decoder-specific information
// of an ES descriptor: for MPEG-4 audio, the AudioSpecificConfig.
func parseESDS(p []byte) (objectType byte, config []byte) {
	if len(p) < 4 {
		return 0, nil
	}
	p = p[4:] // version and flags
	// descriptor returns the body of the descriptor at the start of p,
	// if it has the tag.
	descriptor := func(p []byte, tag byte) []byte {
		if len(p) < 2 || p[0] != tag {
			return nil
		}
		n, i := 0, 1
		for ; i < len(p) && i <= 4; i++ {
			n = n<<7 | int(p[i]&0x7F)
			if p[i]&0x80 == 0 {
				break
			}
		}
		i++
		if i > len(p) || n > len(p)-i {
			return nil
		}
		return p[i : i+n]
	}
	es := descriptor(p, 3)
	if len(es) < 3 {
		return 0, nil
	}
	flags := es[2]
	es = es[3:]
	if flags&0x80 != 0 { // a stream it depends on
		es = es[min(2, len(es)):]
	}
	if flags&0x40 != 0 && len(es) > 0 { // a URL
		es = es[min(1+int(es[0]), len(es)):]
	}
	if flags&0x20 != 0 { // an OCR stream
		es = es[min(2, len(es)):]
	}
	dc := descriptor(es, 4)
	if len(dc) < 13 {
		return 0, nil
	}
	dsi := descriptor(dc[13:], 5)
	return dc[0], dsi
}

func (t *mp4Track) readDurations(r io.ReadSeeker, b box) error {
	p, err := b.all(r, maxTable)
	if err != nil || len(p) < 8 {
		return err
	}
	n := int(binary.BigEndian.Uint32(p[4:]))
	for p = p[8:]; n > 0 && len(p) >= 8; n, p = n-1, p[8:] {
		t.duration = min(t.duration+int64(binary.BigEndian.Uint32(p))*int64(binary.BigEndian.Uint32(p[4:])), 1<<62)
	}
	return nil
}

func (t *mp4Track) readSizes(r io.ReadSeeker, b box) error {
	p, err := b.all(r, maxTable)
	if err != nil {
		return err
	}
	if len(p) < 12 {
		return errBadMP4
	}
	n := int(binary.BigEndian.Uint32(p[8:]))
	if n > maxPackets {
		return errors.New("mp4: too many packets")
	}
	if b.typ == "stsz" {
		if size := binary.BigEndian.Uint32(p[4:]); size != 0 {
			t.sizes = make([]uint32, n)
			for i := range t.sizes {
				t.sizes[i] = size
			}
			return nil
		}
		if n > (len(p)-12)/4 {
			return errBadMP4
		}
		t.sizes = make([]uint32, n)
		for i := range t.sizes {
			t.sizes[i] = binary.BigEndian.Uint32(p[12+4*i:])
		}
		return nil
	}
	// A compact table of 4, 8 or 16 bits a size.
	width := int(p[7])
	if width != 4 && width != 8 && width != 16 || n > (len(p)-12)*8/width {
		return errBadMP4
	}
	t.sizes = make([]uint32, n)
	for i := range t.sizes {
		switch width {
		case 4:
			t.sizes[i] = uint32(p[12+i/2]>>(4*(1-i%2))) & 15
		case 8:
			t.sizes[i] = uint32(p[12+i])
		case 16:
			t.sizes[i] = uint32(binary.BigEndian.Uint16(p[12+2*i:]))
		}
	}
	return nil
}

func (t *mp4Track) readChunks(r io.ReadSeeker, b box) error {
	p, err := b.all(r, maxTable)
	if err != nil {
		return err
	}
	if len(p) < 8 {
		return errBadMP4
	}
	n := int(binary.BigEndian.Uint32(p[4:]))
	width := 4
	if b.typ == "co64" {
		width = 8
	}
	if n > (len(p)-8)/width {
		return errBadMP4
	}
	t.chunks = make([]int64, n)
	for i := range t.chunks {
		if width == 8 {
			t.chunks[i] = int64(binary.BigEndian.Uint64(p[8+8*i:]))
		} else {
			t.chunks[i] = int64(binary.BigEndian.Uint32(p[8+4*i:]))
		}
	}
	return nil
}

// packets returns the offset and size of every packet, from the chunks'
// offsets and how many packets each chunk holds. Packets past the end of
// the file are those of a file cut short: they are read, and found
// missing, when their turn comes.
func (t *mp4Track) packets() ([]int64, []uint32, error) {
	if len(t.sizes) == 0 || len(t.chunks) == 0 || len(t.stsc) < 8 {
		return nil, nil, errors.New("mp4: no packets")
	}
	offs := make([]int64, len(t.sizes))
	runs := t.stsc[8:]
	n := min(int(binary.BigEndian.Uint32(t.stsc[4:])), len(runs)/12)
	i := 0
	for run := 0; run < n && i < len(offs); run++ {
		first := int64(binary.BigEndian.Uint32(runs[12*run:])) - 1
		perChunk := int64(binary.BigEndian.Uint32(runs[12*run+4:]))
		last := int64(len(t.chunks))
		if run+1 < n {
			last = min(last, int64(binary.BigEndian.Uint32(runs[12*run+12:]))-1)
		}
		if first < 0 || perChunk == 0 {
			return nil, nil, errBadMP4
		}
		for c := first; c < last && i < len(offs); c++ {
			off := t.chunks[c]
			for k := int64(0); k < perChunk && i < len(offs); k++ {
				if off < 0 || t.sizes[i] > maxPacket {
					return nil, nil, errBadMP4
				}
				offs[i] = off
				off += int64(t.sizes[i])
				i++
			}
		}
	}
	if i < len(offs) {
		return nil, nil, errBadMP4
	}
	return offs, t.sizes, nil
}

// readUdta finds iTunes' gapless information, the metadata item
// ----:com.apple.iTunes:iTunSMPB, in the movie's user data.
func readUdta(r io.ReadSeeker, udta box, smpb *string) error {
	return boxes(r, udta.off, udta.end, func(b box) (bool, error) {
		if parent, ok := mp4Parents[b.typ]; ok && parent != udta.typ {
			return true, nil
		}
		switch b.typ {
		case "meta":
			// A full box in MP4, a plain one in QuickTime: then the
			// first box inside, hdlr, comes at once.
			p, err := b.read(r, 8)
			if err != nil {
				return false, err
			}
			inner := b
			if len(p) == 8 && string(p[4:8]) != "hdlr" {
				inner.off += 4
			}
			return true, readUdta(r, inner, smpb)
		case "ilst":
			return true, readUdta(r, b, smpb)
		case "----":
			if b.end-b.off > maxBox {
				break
			}
			p, err := b.all(r, maxBox)
			if err != nil {
				return false, err
			}
			if v, ok := itunesItem(p, "iTunSMPB"); ok {
				*smpb = v
			}
		}
		return true, nil
	})
}

// itunesItem returns the text of a freeform iTunes metadata item, whose
// boxes are mean, name and data, if its name is name.
func itunesItem(p []byte, name string) (string, bool) {
	var mean, itemName, data string
	for len(p) >= 8 {
		n := int(binary.BigEndian.Uint32(p))
		if n < 8 || n > len(p) {
			break
		}
		if n >= 12 {
			body := string(p[12:n]) // after version and flags
			switch string(p[4:8]) {
			case "mean":
				mean = body
			case "name":
				itemName = body
			case "data":
				if n >= 16 {
					data = string(p[16:n]) // after the type and locale
				}
			}
		}
		p = p[n:]
	}
	return data, mean == "com.apple.iTunes" && itemName == name
}

// parseSMPB reads iTunSMPB: hexadecimal fields, of which the second is the
// encoder's priming, the third its padding and the fourth the frames of
// music.
func parseSMPB(s string) (prime, pad, n int64, ok bool) {
	f := strings.Fields(s)
	if len(f) < 4 {
		return 0, 0, 0, false
	}
	var v [3]int64
	for i := range v {
		x, err := strconv.ParseUint(f[i+1], 16, 40)
		if err != nil {
			return 0, 0, 0, false
		}
		v[i] = int64(x)
	}
	return v[0], v[1], v[2], true
}

// box is a box of an MP4 file: its type, and the offsets of its body and
// end.
type box struct {
	typ      string
	off, end int64
}

// read reads the first n bytes of the body of b, at most its size. The
// reader is at the start of the body.
func (b box) read(r io.Reader, n int) ([]byte, error) {
	p := make([]byte, min(int64(n), b.end-b.off))
	_, err := io.ReadFull(r, p)
	return p, unexpected(err)
}

// all reads the body of b, which must not be larger than limit.
func (b box) all(r io.Reader, limit int) ([]byte, error) {
	if b.end-b.off > int64(limit) {
		return nil, errors.New("mp4: box too large")
	}
	return b.read(r, limit)
}

// boxes calls f for each box between off and end, positioning r at its
// body, until f returns false. A box that runs past end is cut to it, as a
// file cut short leaves the media data.
func boxes(r io.ReadSeeker, off, end int64, f func(box) (bool, error)) error {
	for off+8 <= end {
		if _, err := r.Seek(off, io.SeekStart); err != nil {
			return err
		}
		var h [16]byte
		if _, err := io.ReadFull(r, h[:8]); err != nil {
			return unexpected(err)
		}
		size, head := int64(binary.BigEndian.Uint32(h[:])), int64(8)
		switch size {
		case 0: // to the end
			size = end - off
		case 1: // a 64-bit size follows
			if end-off < 16 {
				return errBadMP4
			}
			if _, err := io.ReadFull(r, h[8:]); err != nil {
				return unexpected(err)
			}
			size, head = int64(binary.BigEndian.Uint64(h[8:])), 16
		}
		if size < head {
			return errBadMP4
		}
		b := box{string(h[4:8]), off + head, off + min(size, end-off)}
		more, err := f(b)
		if err != nil || !more {
			return err
		}
		off = b.end
	}
	return nil
}

func (d *mp4Decoder) Format() Format { return d.format }

func (d *mp4Decoder) Len() int64 { return d.length }

func (d *mp4Decoder) Read(p []float32) (int, error) {
	ch := d.format.Channels
	for len(d.pcm) == 0 && d.err == nil && d.pos < d.length {
		d.err = d.decodePacket()
		drop := min(d.skip, int64(len(d.pcm)/ch))
		d.skip -= drop
		d.pcm = d.pcm[drop*int64(ch):]
	}
	if d.pos >= d.length {
		return 0, io.EOF
	}
	n := int(min(int64(len(p)/ch), int64(len(d.pcm)/ch), d.length-d.pos))
	if n == 0 {
		return 0, d.err
	}
	copy(p, d.pcm[:n*ch])
	d.pcm = d.pcm[n*ch:]
	d.pos += int64(n)
	return n, nil
}

// decodePacket decodes the next packet into d.pcm. It is called only
// before the length, which the packets must reach.
func (d *mp4Decoder) decodePacket() error {
	d.pcm = nil
	if d.next >= len(d.offs) {
		return io.ErrUnexpectedEOF
	}
	size := int(d.sizes[d.next])
	if cap(d.packet) < size {
		d.packet = make([]byte, size)
	}
	d.packet = d.packet[:size]
	if _, err := d.r.Seek(d.offs[d.next], io.SeekStart); err != nil {
		return err
	}
	if _, err := io.ReadFull(d.r, d.packet); err != nil {
		return unexpected(err)
	}
	d.next++
	pcm, err := d.codec.decode(d.buf[:0], d.packet)
	if err != nil {
		return err
	}
	d.buf = pcm
	// Packets are placed in time by counting them: each but the last must
	// hold packetFrames.
	if n := int64(len(pcm) / d.format.Channels); n > d.packetFrames || n < d.packetFrames && d.next < len(d.offs) {
		return errBadMP4
	}
	d.pcm = pcm
	return nil
}

func (d *mp4Decoder) SeekFrame(frame int64) error {
	if frame < 0 {
		return errors.New("mp4: seek before the start")
	}
	d.pos = min(frame, d.length)
	at := d.start + d.pos
	first := max(int(min(at/d.packetFrames, int64(len(d.offs))))-d.preroll, 0)
	d.codec.reset()
	d.next = first
	d.skip = at - int64(first)*d.packetFrames
	d.pcm = nil
	d.err = nil
	return nil
}
