package decode

import (
	"encoding/binary"
	"errors"
	"io"

	gomp3 "github.com/tphakala/go-mp3"
)

// MP3 frames are decoded by go-mp3 (MIT), a port of minimp3; the stream
// around them is read here, so that a seek reads no more of a file that
// comes over the network than it must. This file finds the frames, hands
// them to go-mp3 one at a time, skips the Xing frame, which holds no music,
// and trims what the LAME tag says the encoder added.
//
// A frame holds two granules of 576 frames of sound in MPEG-1, one in
// MPEG-2. A granule's sound depends on the two granules before it (the
// overlap of the transform, then the history of the synthesis filter), and
// a frame's data may begin up to 511 bytes into the frames before it (the
// bit reservoir), so a seek decodes from a few frames before its target and
// drops what they give.

// isMP3 matches the sync word of an MPEG audio frame. Layers other than III
// and ADTS, which shares the sync word, are recognised to be refused.
func isMP3(head []byte) bool { return head[0] == 0xFF && head[1]&0xE0 == 0xE0 }

// mp3DecoderDelay is the delay of the standard synthesis filterbank: the
// first frame of music comes this many frames after the encoder's delay.
const mp3DecoderDelay = 529

var errBadMP3 = errors.New("mp3: bad frame")

// mp3Header is the 32-bit header of an MPEG-1 or MPEG-2 Layer III frame.
type mp3Header uint32

func (h mp3Header) mpeg1() bool  { return h>>19&3 == 3 }
func (h mp3Header) crc() bool    { return h>>16&1 == 0 }
func (h mp3Header) mono() bool   { return h>>6&3 == 3 }
func (h mp3Header) bitrate() int { return mp3Bitrates[h>>19&1][h>>12&15] * 1000 }
func (h mp3Header) rate() int    { return mp3Rates[h>>19&3][h>>10&3] }

// samples is the frames of sound of one MP3 frame.
func (h mp3Header) samples() int64 {
	if h.mpeg1() {
		return 1152
	}
	return 576
}

// size is the frame's size in bytes.
func (h mp3Header) size() int {
	return int(h.samples()/8)*h.bitrate()/h.rate() + int(h>>9&1)
}

// sideInfo is the size of the side information after the header and CRC.
func (h mp3Header) sideInfo() int {
	switch {
	case h.mpeg1() && h.mono():
		return 17
	case h.mpeg1():
		return 32
	case h.mono():
		return 9
	}
	return 17
}

// maxReservoir is how many bytes of the frames before a frame its main data
// may begin.
func (h mp3Header) maxReservoir() int64 {
	if h.mpeg1() {
		return 511
	}
	return 255
}

// matches reports whether h is a frame of the stream whose first frame is
// first: of the same version, layer, rate and channels, at a known
// bitrate.
func (h mp3Header) matches(first mp3Header) bool {
	const same = 0xFFFE0C00 // sync, version, layer and rate
	return h&same == first&same && h.mono() == first.mono() && h>>12&15 != 0 && h>>12&15 != 15
}

var mp3Bitrates = [2][16]int{
	{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160, 0},     // MPEG-2
	{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 0}, // MPEG-1
}

var mp3Rates = [4][4]int{
	{11025, 12000, 8000, 0}, // MPEG-2.5
	{},
	{22050, 24000, 16000, 0}, // MPEG-2
	{44100, 48000, 32000, 0}, // MPEG-1
}

type mp3Decoder struct {
	r      io.ReadSeeker
	format Format
	first  mp3Header // of the first frame of music: every frame matches it
	size   int64
	// frames is the number of frames of music, as the Xing or VBRI tag
	// says, or -1. cbr says that every frame has the first one's bitrate,
	// so that a frame's place is known from its number.
	frames int64
	cbr    bool
	start  int64 // the decoded frame where the music starts
	length int64 // or -1
	// index holds the offsets of the frames from the first on, as far as
	// they have been read.
	index []int64

	dec   *gomp3.Decoder
	next  int64  // the number of the MP3 frame to decode next
	off   int64  // its offset
	frame []byte // its bytes
	pos   int64  // the frame Read gives next
	drop  int64  // decoded frames to drop before it
	pcm   []float32
	buf   []float32
	err   error // what Read returns until Seek
}

func openMP3(r io.ReadSeeker) (Decoder, error) {
	start, err := r.Seek(0, io.SeekCurrent)
	if err != nil {
		return nil, err
	}
	size, err := r.Seek(0, io.SeekEnd)
	if err != nil {
		return nil, err
	}
	p := make([]byte, 4)
	if _, err := r.Seek(start, io.SeekStart); err != nil {
		return nil, err
	}
	if _, err := io.ReadFull(r, p); err != nil {
		return nil, unexpected(err)
	}
	h := mp3Header(binary.BigEndian.Uint32(p))
	switch {
	case h>>17&3 == 0:
		return nil, unsupported("ADTS AAC is not supported")
	case h>>17&3 != 1:
		return nil, unsupported("MPEG Layer %d audio is not supported", 4-h>>17&3)
	case h>>19&3 == 0:
		return nil, unsupported("MPEG-2.5 audio is not supported")
	case h>>12&15 == 0:
		return nil, unsupported("free-format MP3 is not supported")
	case h>>19&3 == 1 || h>>12&15 == 15 || h.rate() == 0:
		return nil, errBadMP3
	}
	d := &mp3Decoder{r: r, first: h, size: size, frames: -1, cbr: true, length: -1}
	d.format = Format{Rate: h.rate(), Channels: 2}
	if h.mono() {
		d.format.Channels = 1
	}

	// The first frame may be a Xing (VBR) or Info (CBR) frame, from LAME
	// and most encoders, or a VBRI frame, from Fraunhofer's: no music, but
	// the number of frames and, in LAME's tag, the encoder's delay and
	// padding.
	frame := make([]byte, h.size())
	if _, err := r.Seek(start, io.SeekStart); err != nil {
		return nil, err
	}
	if _, err := io.ReadFull(r, frame); err != nil {
		return nil, unexpected(err)
	}
	// The tag follows the side information. Encoders put it there, and
	// readers look for it there, whether or not the frame has a CRC.
	xing := 4 + h.sideInfo()
	audio := start
	switch {
	case len(frame) >= xing+8 && (string(frame[xing:xing+4]) == "Xing" || string(frame[xing:xing+4]) == "Info"):
		audio += int64(len(frame))
		d.cbr = string(frame[xing:xing+4]) == "Info"
		flags := binary.BigEndian.Uint32(frame[xing+4:])
		at := xing + 8
		if flags&1 != 0 && len(frame) >= at+4 {
			d.frames = int64(binary.BigEndian.Uint32(frame[at:]))
		}
		for _, f := range []struct {
			flag uint32
			size int
		}{{1, 4}, {2, 4}, {4, 100}, {8, 4}} {
			if flags&f.flag != 0 {
				at += f.size
			}
		}
		if d.frames >= 0 && len(frame) >= at+24 {
			switch string(frame[at : at+4]) {
			case "LAME", "Lavf", "Lavc":
				v := int64(frame[at+21])<<16 | int64(frame[at+22])<<8 | int64(frame[at+23])
				delay, padding := v>>12, v&0xFFF
				d.start = delay + mp3DecoderDelay
				d.length = max(min(d.frames*h.samples()-delay-padding, d.frames*h.samples()-d.start), 0)
			}
		}
		if d.length < 0 && d.frames >= 0 {
			d.length = d.frames * h.samples()
		}
	case len(frame) >= 36+18 && string(frame[36:40]) == "VBRI":
		audio += int64(len(frame))
		d.cbr = false
		d.frames = int64(binary.BigEndian.Uint32(frame[36+14:]))
		d.length = d.frames * h.samples()
	}

	// The first frame of music sets what every frame must be.
	if _, err := r.Seek(audio, io.SeekStart); err != nil {
		return nil, err
	}
	if _, err := io.ReadFull(r, p); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, errors.New("mp3: no audio")
		}
		return nil, err
	}
	if h := mp3Header(binary.BigEndian.Uint32(p)); h.matches(d.first) {
		d.first = h
	} else {
		return nil, errBadMP3
	}
	d.index = []int64{audio}
	d.dec = gomp3.NewDecoder()
	d.buf = make([]float32, int(h.samples())*d.format.Channels)
	return d, d.SeekFrame(0)
}

func (d *mp3Decoder) Format() Format { return d.format }

func (d *mp3Decoder) Len() int64 { return d.length }

func (d *mp3Decoder) Read(p []float32) (int, error) {
	ch := d.format.Channels
	for len(d.pcm) == 0 && d.err == nil && (d.length < 0 || d.pos < d.length) {
		d.err = d.decodeFrame()
	}
	if d.length >= 0 && d.pos >= d.length {
		return 0, io.EOF
	}
	n := min(len(p)/ch, len(d.pcm)/ch)
	if d.length >= 0 {
		n = int(min(int64(n), d.length-d.pos))
	}
	if n == 0 {
		return 0, d.err
	}
	copy(p, d.pcm[:n*ch])
	d.pcm = d.pcm[n*ch:]
	d.pos += int64(n)
	return n, nil
}

// decodeFrame decodes the next frame into d.pcm, less what is to be
// dropped. It returns io.EOF after the last.
func (d *mp3Decoder) decodeFrame() error {
	if err := d.load(); err != nil {
		return err
	}
	n, _, err := d.dec.DecodeFrame(d.frame, d.buf)
	if err != nil {
		return err
	}
	// A frame whose data begins in frames that were not decoded gives
	// nothing: the first ones after a seek, or after damage. It counts as
	// silence, so that every frame is as long as the next.
	clear(d.buf[n*d.format.Channels:])
	drop := min(d.drop, d.first.samples())
	d.drop -= drop
	d.pcm = d.buf[drop*int64(d.format.Channels):]
	return nil
}

func (d *mp3Decoder) SeekFrame(frame int64) error {
	if frame < 0 {
		return errors.New("mp3: seek before the start")
	}
	d.dec.Reset()
	d.pcm, d.err = nil, nil
	d.pos = frame
	if d.length >= 0 && frame >= d.length {
		d.pos, d.err = d.length, io.EOF
		return nil
	}
	// The frame that holds the target, and the first one decoded.
	spf := d.first.samples()
	at := d.start + frame
	cbr := d.cbr
	s := d.preroll(at / spf)
	off, err := d.frameAt(s)
	if err == nil && cbr && !d.cbr {
		// The bitrate was not constant: the frames are in the index now.
		s = d.preroll(at / spf)
		off, err = d.frameAt(s)
	}
	if errors.Is(err, io.EOF) {
		// The target lies past the last frame.
		d.err = io.EOF
		return nil
	}
	if err != nil {
		d.err = err
		return err
	}
	d.next, d.off = s, off
	d.drop = at - s*spf
	return nil
}

// preroll returns the first frame to decode for frame k. The frames that
// hold the two granules before k's must decode whole: one of MPEG-1, two of
// MPEG-2. So the frames from the one returned to the first of them hold at
// least a reservoir's worth of main data.
func (d *mp3Decoder) preroll(k int64) int64 {
	s := max(k-1152/d.first.samples(), 0)
	if !d.cbr {
		if _, err := d.frameAt(s); err != nil {
			return s
		}
	}
	h := d.first
	overhead := int64(4 + h.sideInfo())
	if h.crc() {
		overhead += 2
	}
	smallest := int64(h.size()) - int64(h>>9&1) - overhead
	for res := h.maxReservoir(); res > 0 && s > 0; {
		s--
		if s+1 < int64(len(d.index)) {
			res -= d.index[s+1] - d.index[s] - overhead
		} else {
			res -= max(smallest, 1)
		}
	}
	return s
}

// frameAt returns the offset of frame k. A constant bitrate puts it where
// k frames of that size do; the frame found there must be one. Otherwise
// the frames are read from the last one known: the stream is read through
// to the target, the cost of an MP3 of variable bitrate, whose frames are
// numbered nowhere. It returns io.EOF when there is no frame k.
func (d *mp3Decoder) frameAt(k int64) (int64, error) {
	if k < int64(len(d.index)) {
		return d.index[k], nil
	}
	if d.frames >= 0 && k >= d.frames {
		return 0, io.EOF
	}
	if d.cbr {
		// A frame is size or size+1 bytes, so that frames average exactly
		// samples/8 × bitrate / rate bytes: the frame lies within a byte
		// or two of that average's multiple.
		h := d.first
		exact := k * (h.samples() / 8) * int64(h.bitrate())
		guess := d.index[0] + exact/int64(h.rate())
		for _, off := range []int64{guess, guess + 1, guess - 1, guess + 2, guess - 2} {
			hd, ok, err := d.header(off)
			if err != nil {
				return 0, err
			}
			if !ok || hd.bitrate() != h.bitrate() {
				continue
			}
			_, ok, err = d.header(off + int64(hd.size()))
			if err != nil {
				return 0, err
			}
			if ok || off+int64(hd.size()) >= d.size {
				return off, nil
			}
		}
		// Not a constant bitrate after all, or k lies past the end. A
		// variable bitrate whose first frame is larger than the rest puts
		// the guess past the end too.
		d.cbr = false
	}
	for int64(len(d.index)) <= k {
		last := d.index[len(d.index)-1]
		h, ok, err := d.header(last)
		if err != nil {
			return 0, err
		}
		if !ok {
			return 0, io.EOF
		}
		next := last + int64(h.size())
		if _, ok, err = d.header(next); err != nil {
			return 0, err
		}
		if !ok {
			return 0, io.EOF
		}
		d.index = append(d.index, next)
	}
	return d.index[k], nil
}

// header reads the header of the frame at off and reports whether it is
// one of the stream's that lies whole in the file. The error is the
// stream's.
func (d *mp3Decoder) header(off int64) (mp3Header, bool, error) {
	var p [4]byte
	if off < 0 || off+4 > d.size {
		return 0, false, nil
	}
	if _, err := d.r.Seek(off, io.SeekStart); err != nil {
		return 0, false, err
	}
	if _, err := io.ReadFull(d.r, p[:]); err != nil {
		return 0, false, unexpected(err)
	}
	h := mp3Header(binary.BigEndian.Uint32(p[:]))
	return h, h.matches(d.first) && off+int64(h.size()) <= d.size, nil
}

// load reads the next frame into d.frame, and nothing else, so that go-mp3
// never searches the stream for a frame itself, nor reads a tag after the
// music as one. It returns io.EOF at the end of the music: past the number
// of frames the tag states, or where the frames end when it states none.
func (d *mp3Decoder) load() error {
	if d.frames >= 0 && d.next >= d.frames {
		return io.EOF
	}
	h, ok, err := d.header(d.off)
	switch {
	case err != nil:
		return err
	case ok:
	case d.frames < 0:
		return io.EOF
	case d.off+4 > d.size || h.matches(d.first):
		return io.ErrUnexpectedEOF // the tag promised more frames than the file holds
	default:
		return errBadMP3
	}
	size := h.size()
	if cap(d.frame) < size {
		d.frame = make([]byte, size)
	}
	d.frame = d.frame[:size]
	binary.BigEndian.PutUint32(d.frame, uint32(h))
	if _, err := io.ReadFull(d.r, d.frame[4:]); err != nil {
		return unexpected(err)
	}
	if d.next == int64(len(d.index)) {
		d.index = append(d.index, d.off)
	}
	d.next++
	d.off += int64(size)
	return nil
}
