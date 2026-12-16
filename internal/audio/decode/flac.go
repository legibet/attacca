package decode

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"math/bits"
	"slices"
	"sort"
)

// FLAC, as RFC 9639 describes it, is decoded here rather than by
// mewkiz/flac: its frame parser logs a line for every frame at 176.4 and
// 24 kHz, its seeking parses the whole file, and it skips metadata by reading
// it through.

func isFLAC(head []byte) bool { return string(head[:4]) == "fLaC" }

const (
	// maxSeekTable is the largest SEEKTABLE that is read, 3640 points. A
	// larger one is skipped: reading it costs more than the seeks it saves.
	maxSeekTable = 64 << 10
	// readSize is how much the decoder reads at a time.
	readSize = 64 << 10
	// maxFrame is the decoder's limit on the bytes of one frame. The format
	// sets none; encoders write frames far smaller, about 400 KiB at most for
	// 65535 stereo 24-bit samples stored verbatim.
	maxFrame = 1 << 20
	// nearBlocks is how many blocks short of its target a seek may land and
	// decode its way forward instead of looking closer.
	nearBlocks = 8
	// scanBytes is how many bytes short of its target a seek may land and
	// decode its way forward: a network stream reads a gap this short
	// through rather than asking the server again.
	scanBytes = 256 << 10
)

var (
	errBadFrame     = errors.New("flac: bad frame")
	errFrameSize    = unsupportedError("FLAC with frames over 1 MiB is not supported")
	errMissing      = errors.New("flac: frames are missing")
	errBadSeekTable = errors.New("flac: bad seek table")
	// A frame whose rate, channels or bit depth differ from the stream's
	// could be played only by reopening the output partway through.
	errFormatChange = unsupportedError("FLAC whose format changes partway is not supported")
)

type flacDecoder struct {
	br        bitReader
	format    Format
	length    int64 // frames, or -1
	dataStart int64 // the offset of the first frame
	size      int64
	table     []frameAt // the SEEKTABLE's points, by sample
	// sync is the second byte of every frame's sync code, which says whether
	// the stream has a fixed block size; the first frame sets it. fixed is
	// the size of every block but the last in a stream that numbers its
	// frames, 0 in one that numbers its samples.
	sync  byte
	fixed int64
	near  int64 // nearBlocks blocks, in frames
	scale float32

	// The block decoded last; blockLen is 0 when there is none.
	samples  [2][]int32
	blockAt  frameAt
	blockEnd int64 // the offset after the block's frame
	blockLen int
	next     int   // the index in the block of the next frame Read gives
	err      error // what Read returns when the block is used up, until Seek
}

// frameAt locates a FLAC frame: the offset of its first byte and its first
// sample. A sample of -1 is unknown.
type frameAt struct{ off, sample int64 }

func openFLAC(r io.ReadSeeker) (Decoder, error) {
	start, err := r.Seek(0, io.SeekCurrent)
	if err != nil {
		return nil, err
	}
	size, err := r.Seek(0, io.SeekEnd)
	if err != nil {
		return nil, err
	}
	d := &flacDecoder{size: size, length: -1}

	// The metadata blocks: STREAMINFO first, the SEEKTABLE anywhere. Every
	// other block, such as a picture of several megabytes, is passed over
	// with a seek.
	var info []byte
	var table []byte
	off := start + 4 // after "fLaC"
	for last := false; !last; {
		if _, err := r.Seek(off, io.SeekStart); err != nil {
			return nil, err
		}
		var h [4]byte
		if _, err := io.ReadFull(r, h[:]); err != nil {
			return nil, unexpected(err)
		}
		last = h[0]&0x80 != 0
		typ := h[0] & 0x7F
		n := int64(h[1])<<16 | int64(h[2])<<8 | int64(h[3])
		off += 4
		switch {
		case info == nil && (typ != 0 || n < 34):
			return nil, errors.New("flac: no STREAMINFO")
		case info == nil:
			info = make([]byte, 34)
			if _, err := io.ReadFull(r, info); err != nil {
				return nil, unexpected(err)
			}
		case typ == 3 && table == nil && n <= maxSeekTable:
			table = make([]byte, n)
			if _, err := io.ReadFull(r, table); err != nil {
				return nil, unexpected(err)
			}
		}
		off += n
	}
	d.dataStart = off

	minBlock := int64(binary.BigEndian.Uint16(info))
	maxBlock := int64(binary.BigEndian.Uint16(info[2:]))
	v := binary.BigEndian.Uint64(info[10:])
	d.format = Format{Rate: int(v >> 44), Channels: int(v>>41&7) + 1, Bits: int(v>>36&31) + 1}
	if total := int64(v & (1<<36 - 1)); total > 0 {
		d.length = total
	}
	switch {
	case d.format.Rate == 0:
		return nil, errors.New("flac: no sample rate")
	case d.format.Channels > 2:
		return nil, unsupportedChannels(d.format.Channels)
	case d.format.Bits > 24:
		return nil, unsupported("%d-bit FLAC is not supported", d.format.Bits)
	}
	d.near = nearBlocks * max(maxBlock, 16)
	d.scale = 1 / float32(int32(1)<<(d.format.Bits-1))
	d.table = seekPoints(table, d.dataStart, size, d.length)

	d.br = bitReader{r: r, buf: make([]byte, readSize)}
	if err := d.br.seek(d.dataStart); err != nil {
		return nil, err
	}
	if err := d.decodeFrame(); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errors.New("flac: no audio")
		}
		return nil, err
	}
	if d.blockAt.sample != 0 {
		return nil, errMissing
	}
	// A stream of fixed block size numbers its frames, unless, as libFLAC
	// reads it, STREAMINFO's smallest and largest block sizes differ: Flake
	// 0.11 wrote streams of varied block sizes that way, numbering samples.
	if d.sync == 0xF8 && minBlock == maxBlock {
		d.fixed = int64(d.blockLen)
	}
	return d, nil
}

// seekPoints returns the usable points of a SEEKTABLE: those that lie inside
// the file and the stream, in the order of both their samples and offsets.
// Placeholder points have the largest sample number and drop out with them.
func seekPoints(table []byte, dataStart, size, length int64) []frameAt {
	var points []frameAt
	for p := table; len(p) >= 18; p = p[18:] {
		sample := binary.BigEndian.Uint64(p)
		off := binary.BigEndian.Uint64(p[8:])
		if sample < 1<<36 && (length < 0 || int64(sample) < length) && off < uint64(size-dataStart) {
			points = append(points, frameAt{dataStart + int64(off), int64(sample)})
		}
	}
	slices.SortFunc(points, func(a, b frameAt) int { return cmp.Compare(a.sample, b.sample) })
	var usable []frameAt
	for _, p := range points {
		if len(usable) == 0 || p.sample > usable[len(usable)-1].sample && p.off > usable[len(usable)-1].off {
			usable = append(usable, p)
		}
	}
	return usable
}

func (d *flacDecoder) Format() Format { return d.format }

func (d *flacDecoder) Len() int64 { return d.length }

func (d *flacDecoder) Read(p []float32) (int, error) {
	ch := d.format.Channels
	want := len(p) / ch
	n := 0
	for n < want && d.err == nil {
		pos := d.blockAt.sample + int64(d.next)
		if d.length >= 0 && pos >= d.length {
			// The stream ends after Len frames, whatever follows, such as
			// an ID3v1 tag.
			d.err = io.EOF
			break
		}
		if d.next == d.blockLen {
			d.err = d.nextBlock()
			continue
		}
		k := min(d.blockLen-d.next, want-n)
		if d.length >= 0 {
			k = int(min(int64(k), d.length-pos))
		}
		out := p[n*ch : (n+k)*ch]
		if ch == 1 {
			for i, s := range d.samples[0][d.next : d.next+k] {
				out[i] = float32(s) * d.scale
			}
		} else {
			l, r := d.samples[0][d.next:d.next+k], d.samples[1][d.next:d.next+k]
			for i := range l {
				out[2*i] = float32(l[i]) * d.scale
				out[2*i+1] = float32(r[i]) * d.scale
			}
		}
		d.next += k
		n += k
	}
	if n > 0 {
		return n, nil
	}
	return 0, d.err
}

func (d *flacDecoder) SeekFrame(frame int64) error {
	if frame < 0 {
		return errors.New("flac: seek before the start")
	}
	d.err = nil
	if d.length >= 0 && frame >= d.length {
		d.blockLen, d.next, d.err = 0, 0, io.EOF
		return nil
	}
	err := d.seek(frame)
	if errors.Is(err, errBadSeekTable) {
		d.table = nil
		err = d.seek(frame)
	}
	if err != nil {
		d.blockLen, d.next, d.err = 0, 0, err
	}
	return err
}

// seek finds a frame that starts shortly before t and decodes forward from
// it to the block that holds t.
//
// The search narrows a bracket of two frame starts, lo at or before t and hi
// after it, taken from the SEEKTABLE and the block in hand. It ends when lo
// is within d.near frames of t or the bracket within scanBytes. Each probe
// reads at an offset in the bracket where its bytes and samples put a little
// before t, and decodes the first frame there. When a probe did not halve
// the distance to t on its side, the next one takes the middle, so the
// bracket at least halves every two probes.
func (d *flacDecoder) seek(t int64) error {
	lo, hi := frameAt{d.dataStart, 0}, frameAt{d.size, d.length}
	verify := false // lo comes from the SEEKTABLE and is checked when decoded
	i := sort.Search(len(d.table), func(i int) bool { return d.table[i].sample > t })
	if i > 0 {
		lo, verify = d.table[i-1], true
	}
	if i < len(d.table) {
		hi = d.table[i]
	}
	if d.blockLen > 0 {
		if d.blockAt.sample <= t && d.blockAt.off >= lo.off {
			lo, verify = d.blockAt, false
		} else if d.blockAt.sample > t && d.blockAt.off < hi.off {
			hi = d.blockAt
		}
	}

	bisect := false
	for t-lo.sample >= d.near && hi.off-lo.off > scanBytes {
		hiSample := float64(hi.sample)
		if hi.sample < 0 && lo.sample > 0 {
			// The stream's length is unknown: extrapolate from lo.
			hiSample = float64(lo.sample) * float64(hi.off-d.dataStart) / float64(lo.off-d.dataStart)
		}
		aim := max(t-d.near/2, lo.sample)
		frac := (float64(aim) - float64(lo.sample)) / (hiSample - float64(lo.sample))
		if bisect || !(frac > 0 && frac < 1) {
			frac = 0.5
		}
		p := min(max(lo.off+int64(frac*float64(hi.off-lo.off)), lo.off+1), hi.off-1)
		if err := d.br.seek(p); err != nil {
			return err
		}
		found, err := d.syncFrame(hi.off)
		f := d.blockAt
		switch {
		case err != nil:
			return err
		case !found:
			hi.off, bisect = p, true // no frame starts in [p, hi.off)
		case f.sample <= t:
			lo, verify, bisect = f, false, t-f.sample > (t-lo.sample)/2
		default:
			hi, bisect = f, hi.sample >= 0 && f.sample-t > (hi.sample-t)/2
		}
	}

	// Decode lo, unless it is the block in hand, and on to t.
	inHand := d.blockLen > 0 && d.blockAt.off == lo.off
	at := lo.off
	if inHand {
		at = d.blockEnd
	}
	if err := d.br.seek(at); err != nil {
		return err
	}
	if !inHand {
		err := d.decodeFrame()
		if verify && d.br.streamErr() == nil && (err != nil || d.blockAt.sample != lo.sample) {
			return errBadSeekTable
		}
		if err != nil {
			return err
		}
	}
	for d.blockAt.sample+int64(d.blockLen) <= t {
		err := d.nextBlock()
		if errors.Is(err, io.EOF) {
			d.err = io.EOF // t lies past the end of a stream of unknown length
			return nil
		}
		if err != nil {
			return err
		}
	}
	if t < d.blockAt.sample {
		return errMissing
	}
	d.next = int(t - d.blockAt.sample)
	return nil
}

// nextBlock decodes the frame after the block in hand. A frame that does not
// start where the block ends, or an end of the stream short of the length
// STREAMINFO states, means frames are missing.
func (d *flacDecoder) nextBlock() error {
	want := d.blockAt.sample + int64(d.blockLen)
	err := d.decodeFrame()
	switch {
	case errors.Is(err, io.EOF) && d.length >= 0 && want < d.length:
		return io.ErrUnexpectedEOF
	case err == nil && d.blockAt.sample != want:
		d.blockLen = 0
		return errMissing
	}
	return err
}

// syncFrame decodes the first frame that starts at or after the reader's
// offset and before limit, and reports whether there is one. A frame is
// found by its sync code and counts once it decodes, so its header's CRC-8
// and the frame's CRC-16 both hold.
func (d *flacDecoder) syncFrame(limit int64) (bool, error) {
	b := &d.br
	for {
		b.begin()
		if b.offset() >= limit {
			return false, nil
		}
		for b.end-b.pos < 2 {
			if !b.fill() {
				return false, b.err
			}
		}
		i := bytes.IndexByte(b.buf[b.pos:b.end-1], 0xFF)
		if i < 0 {
			b.pos = b.end - 1 // the last byte may start a sync code
			continue
		}
		b.pos += i
		if b.offset() >= limit {
			return false, nil
		}
		if b.buf[b.pos+1] != d.sync {
			b.pos++
			continue
		}
		err := d.decodeFrame()
		if err == nil {
			return true, nil
		}
		if err := b.streamErr(); err != nil {
			return false, err
		}
		// Not a frame: search on from the byte after its sync code.
		b.pos, b.cache, b.n = b.mark+1, 0, 0
	}
}

// decodeFrame decodes the frame at the reader's offset into the block. It
// returns io.EOF at the end of the stream.
func (d *flacDecoder) decodeFrame() error {
	b := &d.br
	d.blockLen, d.next = 0, 0
	b.begin()
	if b.n == 0 && b.pos == b.end && !b.fill() {
		if b.err != nil {
			return b.err
		}
		return io.EOF
	}
	at := b.offset()

	// The header. Rate, sample size and channels must be the stream's.
	sync := b.read(16)
	if sync&^1 != 0xFFF8 || d.sync != 0 && byte(sync) != d.sync {
		return errBadFrame
	}
	sizeCode, rateCode := b.read(4), b.read(4)
	assign, bitsCode := b.read(4), b.read(3)
	if b.read(1) != 0 || assign > 10 || bitsCode == 3 || rateCode == 15 || sizeCode == 0 {
		return errBadFrame
	}
	num, ok := b.utf8()
	if !ok {
		return errBadFrame
	}
	var n int
	switch {
	case sizeCode == 1:
		n = 192
	case sizeCode <= 5:
		n = 576 << (sizeCode - 2)
	case sizeCode == 6:
		n = int(b.read(8)) + 1
	case sizeCode == 7:
		n = int(b.read(16)) + 1
	default:
		n = 256 << (sizeCode - 8)
	}
	rate := d.format.Rate
	switch rateCode {
	case 12:
		rate = int(b.read(8)) * 1000
	case 13:
		rate = int(b.read(16))
	case 14:
		rate = int(b.read(16)) * 10
	default:
		if rateCode > 0 {
			rate = frameRates[rateCode]
		}
	}
	crc := crc8(b.marked())
	if b.read(8) != uint32(crc) || n > 65535 {
		if b.err != nil {
			return b.err
		}
		return errBadFrame
	}
	channels := 2
	if assign < 8 {
		channels = int(assign) + 1
	}
	depth := d.format.Bits
	if bitsCode > 0 {
		depth = frameBits[bitsCode]
	}
	if rate != d.format.Rate || channels != d.format.Channels || depth != d.format.Bits {
		return errFormatChange
	}

	for c := range channels {
		if cap(d.samples[c]) < n {
			d.samples[c] = make([]int32, n)
		}
		d.samples[c] = d.samples[c][:n]
		depth := uint(d.format.Bits)
		if assign == 8 && c == 1 || assign == 9 && c == 0 || assign == 10 && c == 1 {
			depth++ // the side channel
		}
		if err := d.decodeSubframe(d.samples[c], depth); err != nil {
			return err
		}
	}
	b.read(b.n % 8)
	sum := crc16(b.marked())
	if b.read(16) != uint32(sum) || b.err != nil {
		if b.err != nil {
			return b.err
		}
		return errBadFrame
	}

	if channels == 2 {
		l, r := d.samples[0][:n], d.samples[1][:n]
		switch assign {
		case 8: // left, side
			for i := range r {
				r[i] = l[i] - r[i]
			}
		case 9: // side, right
			for i := range l {
				l[i] += r[i]
			}
		case 10: // mid, side
			for i := range l {
				m, s := l[i]<<1|r[i]&1, r[i]
				l[i], r[i] = (m+s)>>1, (m-s)>>1
			}
		}
	}

	if d.sync == 0 {
		d.sync = byte(sync)
	}
	sample := num
	if d.fixed > 0 {
		sample = num * d.fixed
	}
	d.blockAt, d.blockEnd, d.blockLen = frameAt{at, sample}, b.offset(), n
	return nil
}

var frameRates = [...]int{0, 88200, 176400, 192000, 8000, 16000, 22050, 24000, 32000, 44100, 48000, 96000}

var frameBits = [...]int{0, 8, 12, 0, 16, 20, 24, 32}

// decodeSubframe decodes one channel of the frame into out, whose length is
// the block size. depth is the channel's bits per sample.
func (d *flacDecoder) decodeSubframe(out []int32, depth uint) error {
	b := &d.br
	h := b.read(8)
	if h&0x80 != 0 {
		return errBadFrame
	}
	typ := h >> 1 & 0x3F
	var wasted uint
	if h&1 != 0 {
		wasted = uint(b.unary()) + 1
		if wasted > depth {
			return errBadFrame
		}
		depth -= wasted
	}
	switch {
	case typ == 0: // constant
		v := b.signed(depth)
		for i := range out {
			out[i] = v
		}
	case typ == 1: // verbatim
		for i := range out {
			out[i] = b.signed(depth)
		}
	case typ >= 8 && typ <= 12: // a fixed predictor
		order := int(typ - 8)
		if order > len(out) {
			return errBadFrame
		}
		for i := range order {
			out[i] = b.signed(depth)
		}
		if err := d.residual(out, order); err != nil {
			return err
		}
		fixedPredict(out, order)
	case typ >= 32: // a linear predictor of order 1 to 32
		order := int(typ - 31)
		if order > len(out) {
			return errBadFrame
		}
		for i := range order {
			out[i] = b.signed(depth)
		}
		precision := uint(b.read(4)) + 1
		shift := b.signed(5)
		if precision == 16 || shift < 0 {
			return errBadFrame
		}
		var coefs [32]int32
		for i := range order {
			coefs[i] = b.signed(precision)
		}
		if err := d.residual(out, order); err != nil {
			return err
		}
		lpcPredict(out, coefs[:order], uint(shift))
	default:
		return errBadFrame
	}
	if wasted > 0 {
		for i := range out {
			out[i] <<= wasted
		}
	}
	return b.err
}

// residual decodes the Rice-coded residual of a predicted subframe into
// out[order:].
func (d *flacDecoder) residual(out []int32, order int) error {
	b := &d.br
	method := b.read(2)
	if method > 1 {
		return errBadFrame
	}
	paramBits := 4 + uint(method)
	escape := uint32(1)<<paramBits - 1
	partOrder := uint(b.read(4))
	part := len(out) >> partOrder
	if part<<partOrder != len(out) || part < order {
		return errBadFrame
	}
	i := order
	for end := part; end <= len(out); end += part {
		k := b.read(paramBits)
		if k == escape {
			// An escaped partition holds its samples verbatim, w bits each.
			w := uint(b.read(5))
			for ; i < end; i++ {
				out[i] = b.signed(w)
			}
			continue
		}
		for ; i < end; i++ {
			v := uint64(b.unary())<<k | uint64(b.read(uint(k)))
			if v > math.MaxUint32 {
				return errBadFrame
			}
			u := uint32(v)
			out[i] = int32(u>>1) ^ -int32(u&1)
		}
	}
	return b.err
}

// fixedPredict restores the samples of a fixed predictor in place: s holds
// the warm-up samples and then the residual.
func fixedPredict(s []int32, order int) {
	switch order {
	case 1:
		for i := 1; i < len(s); i++ {
			s[i] += s[i-1]
		}
	case 2:
		for i := 2; i < len(s); i++ {
			s[i] += 2*s[i-1] - s[i-2]
		}
	case 3:
		for i := 3; i < len(s); i++ {
			s[i] += 3*(s[i-1]-s[i-2]) + s[i-3]
		}
	case 4:
		for i := 4; i < len(s); i++ {
			s[i] += 4*(s[i-1]+s[i-3]) - 6*s[i-2] - s[i-4]
		}
	}
}

// lpcPredict restores the samples of a linear predictor in place. The sum is
// 64-bit: with 24-bit audio it exceeds 32 bits.
func lpcPredict(s []int32, coefs []int32, shift uint) {
	order := len(coefs)
	for i := order; i < len(s); i++ {
		var sum int64
		h := s[i-order : i]
		for j, c := range coefs {
			sum += int64(c) * int64(h[order-1-j])
		}
		s[i] += int32(sum >> shift)
	}
}

// bitReader reads the bits of frames through a buffer. The bytes of the
// frame being read stay in the buffer from mark on, for its CRCs and so that
// the search for a frame can go on from the byte after a false sync code.
type bitReader struct {
	r     io.ReadSeeker
	buf   []byte
	off   int64 // the offset in the stream of buf[0]
	mark  int
	pos   int // the next byte to enter the cache
	end   int
	cache uint64 // the next n bits, from the top; the bits below are zero
	n     uint
	// err says why the frame being read ran out of bits:
	// io.ErrUnexpectedEOF, errFrameSize or the stream's error.
	err error
}

// seek moves to offset off. Within the buffer it reads nothing.
func (b *bitReader) seek(off int64) error {
	b.cache, b.n, b.err = 0, 0, nil
	if off >= b.off && off <= b.off+int64(b.end) {
		b.pos = int(off - b.off)
		b.mark = b.pos
		return nil
	}
	if _, err := b.r.Seek(off, io.SeekStart); err != nil {
		return err
	}
	b.off, b.mark, b.pos, b.end = off, 0, 0, 0
	return nil
}

// begin marks the start of a frame at the next byte. The reader is at a byte
// boundary.
func (b *bitReader) begin() {
	b.mark = b.bytePos()
	b.err = nil
}

// bytePos is the index in buf of the next byte, at a byte boundary.
func (b *bitReader) bytePos() int { return b.pos - int(b.n/8) }

// offset is the offset in the stream of the next byte, at a byte boundary.
func (b *bitReader) offset() int64 { return b.off + int64(b.bytePos()) }

// marked returns the bytes from the mark to the next byte.
func (b *bitReader) marked() []byte { return b.buf[b.mark:b.bytePos()] }

// streamErr returns the stream's error if that is why the frame being read
// ran out of bits.
func (b *bitReader) streamErr() error {
	if errors.Is(b.err, io.ErrUnexpectedEOF) || errors.Is(b.err, errFrameSize) {
		return nil
	}
	return b.err
}

// fill reads more of the stream into the buffer, keeping the bytes from the
// mark on. It reports whether it read any.
func (b *bitReader) fill() bool {
	if b.err != nil {
		return false
	}
	if b.mark > 0 {
		b.end = copy(b.buf, b.buf[b.mark:b.end])
		b.pos -= b.mark
		b.off += int64(b.mark)
		b.mark = 0
	}
	if b.end == len(b.buf) {
		if len(b.buf) >= maxFrame {
			b.err = errFrameSize
			return false
		}
		b.buf = append(b.buf, make([]byte, len(b.buf))...)
	}
	n, err := io.ReadAtLeast(b.r, b.buf[b.end:min(b.end+readSize, len(b.buf))], 1)
	b.end += n
	if n == 0 && err != io.EOF {
		b.err = err
	}
	return n > 0
}

// refill moves buffered bytes into the cache while it has room for them.
func (b *bitReader) refill() {
	for b.n <= 56 && b.pos < b.end {
		b.cache |= uint64(b.buf[b.pos]) << (56 - b.n)
		b.pos++
		b.n += 8
	}
}

// need makes the cache hold at least n bits. It reads the stream only when
// the buffer holds too few, so that a frame whose bytes are all in does not
// wait for the stream. It reports whether there are n bits; if not, err says
// why.
func (b *bitReader) need(n uint) bool {
	b.refill()
	for b.n < n {
		if !b.fill() {
			if b.err == nil {
				b.err = io.ErrUnexpectedEOF
			}
			return false
		}
		b.refill()
	}
	return true
}

// read returns the next n bits, n ≤ 32. Past the end of the stream it
// returns 0 and sets err.
func (b *bitReader) read(n uint) uint32 {
	if b.n < n && !b.need(n) {
		b.cache, b.n = 0, 0
		return 0
	}
	v := uint32(b.cache >> (64 - n))
	b.cache <<= n
	b.n -= n
	return v
}

// signed returns the next n bits as a two's complement number.
func (b *bitReader) signed(n uint) int32 {
	return int32(b.read(n)<<(32-n)) >> (32 - n)
}

// unary returns the number of zero bits before the next one bit.
func (b *bitReader) unary() uint32 {
	var q uint32
	for b.cache == 0 {
		q += uint32(b.n)
		b.n = 0
		if !b.need(1) {
			return 0
		}
	}
	z := uint(bits.LeadingZeros64(b.cache))
	b.cache <<= z + 1
	b.n -= z + 1
	return q + uint32(z)
}

// utf8 reads a frame or sample number, coded like UTF-8 in up to 7 bytes.
func (b *bitReader) utf8() (int64, bool) {
	x := b.read(8)
	ones := bits.LeadingZeros8(^uint8(x))
	if ones == 1 || ones == 8 {
		return 0, false
	}
	v := int64(x) & (0x7F >> ones)
	for range max(ones-1, 0) {
		c := b.read(8)
		if c&0xC0 != 0x80 {
			return 0, false
		}
		v = v<<6 | int64(c&0x3F)
	}
	return v, true
}

var crc8Table = func() (t [256]uint8) {
	for i := range t {
		c := uint8(i)
		for range 8 {
			c = c<<1 ^ -(c>>7)&0x07
		}
		t[i] = c
	}
	return t
}()

var crc16Table = func() (t [256]uint16) {
	for i := range t {
		c := uint16(i) << 8
		for range 8 {
			c = c<<1 ^ -(c>>15)&0x8005
		}
		t[i] = c
	}
	return t
}()

func crc8(p []byte) (c uint8) {
	for _, x := range p {
		c = crc8Table[c^x]
	}
	return c
}

func crc16(p []byte) (c uint16) {
	for _, x := range p {
		c = c<<8 ^ crc16Table[byte(c>>8)^x]
	}
	return c
}

// unexpected turns the io.EOF of a header cut short into io.ErrUnexpectedEOF.
func unexpected(err error) error {
	if errors.Is(err, io.EOF) {
		return io.ErrUnexpectedEOF
	}
	return err
}
