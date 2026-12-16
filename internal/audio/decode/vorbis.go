package decode

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"math"

	"github.com/jfreymuth/oggvorbis/vorbis"
)

// Vorbis packets are decoded by the vorbis package of jfreymuth/oggvorbis
// (MIT); the Ogg stream around them is read here. oggvorbis's own reader
// finds a page to seek to by reading every page header from the start.
//
// Positions are granule positions: a page's granule is the frame where the
// last packet completed on it ends. The first page's says whether the
// encoder trimmed the start; the last page's ends the music. A packet's
// sound overlaps the one before, so decoding starts a packet early, and the
// first packet decoded gives nothing.

func isOgg(head []byte) bool { return string(head[:4]) == "OggS" }

const (
	// maxOggPage is the size of the largest Ogg page.
	maxOggPage = 27 + 255 + 255*255
	// maxVorbisPacket bounds a packet read into memory.
	maxVorbisPacket = 1 << 20
	// maxCodebooks bounds the bytes the vorbis package allocates for the
	// setup header's codebooks; libvorbis's use under 1 MiB.
	maxCodebooks = 16 << 20
)

var errBadOgg = errors.New("ogg: bad stream")

type vorbisDecoder struct {
	s         oggStream
	v         vorbis.Decoder
	format    Format
	size      int64
	dataStart int64 // the offset of the first page of audio
	base      int64 // the granule of the first frame decoded from dataStart
	opened    bool  // base is known
	// firstGranule is the granule of the first page that completes a
	// packet: no page ends before it.
	firstGranule int64
	origin       int64 // the granule of frame 0
	last         int64 // the granule where the music ends

	gran  int64     // the granule of pend's first frame, once known
	known bool      // whether gran is known
	pend  []float32 // frames decoded and not yet read
	buf   []float32
	err   error // what Read returns until Seek
}

func openVorbis(r io.ReadSeeker) (Decoder, error) {
	start, err := r.Seek(0, io.SeekCurrent)
	if err != nil {
		return nil, err
	}
	size, err := r.Seek(0, io.SeekEnd)
	if err != nil {
		return nil, err
	}
	d := &vorbisDecoder{size: size}

	// The first page holds the identification header alone and names the
	// stream; pages of other streams multiplexed with it are passed over.
	first, err := readOggPage(r, start)
	if err != nil {
		return nil, err
	}
	id := first.body
	switch {
	case bytes.HasPrefix(id, []byte("OpusHead")):
		return nil, unsupported("Opus is not supported")
	case bytes.HasPrefix(id, []byte("\x7fFLAC")):
		return nil, unsupported("FLAC in Ogg is not supported")
	case first.flags&2 == 0 || len(id) < 30 || !bytes.HasPrefix(id, []byte("\x01vorbis")):
		return nil, unsupported("this kind of Ogg audio is not supported")
	}
	channels := int(id[11])
	rate := int(binary.LittleEndian.Uint32(id[12:]))
	b0, b1 := id[28]&15, id[28]>>4
	switch {
	case channels > 2:
		return nil, unsupportedChannels(channels)
	case channels == 0 || rate == 0 || b0 < 6 || b1 > 13 || b0 > b1:
		return nil, errBadOgg
	}
	d.format = Format{Rate: rate, Channels: channels}
	if err := d.v.ReadHeader(id[:30]); err != nil {
		return nil, err
	}

	// The comment header, which may hold pictures of megabytes, is passed
	// over; the setup header ends its page, and the audio begins on the
	// next.
	d.s = oggStream{r: r, serial: first.serial}
	d.s.at(first.end)
	comment, _, err := d.s.packet(false)
	if err != nil {
		return nil, unexpected(err)
	}
	if !bytes.HasPrefix(comment, []byte("\x03vorbis")) {
		return nil, errBadOgg
	}
	setup, _, err := d.s.packet(true)
	if err != nil {
		return nil, unexpected(err)
	}
	if !bytes.HasPrefix(setup, []byte("\x05vorbis")) || d.s.seg < len(d.s.page.segs) {
		return nil, errBadOgg
	}
	if err := checkCodebooks(setup[7:]); err != nil {
		return nil, err
	}
	if err := vorbisCall(func() error { return d.v.ReadHeader(setup) }); err != nil {
		return nil, err
	}
	d.dataStart = d.s.page.end
	d.buf = make([]float32, d.v.BufferSize())

	// The last page's granule ends the music.
	last, err := lastOggPage(r, d.dataStart, size)
	if err != nil {
		return nil, err
	}
	if last.serial != first.serial {
		return nil, unsupported("chained Ogg files are not supported")
	}
	d.last = last.granule

	// The granule of the first frame: the first page that completes a
	// packet ends at its granule. If that page is also the last, its
	// granule ends the music too: a granule short of the frames decoded
	// trims the end, not the start.
	if err := d.anchor(d.dataStart); err != nil {
		return nil, err
	}
	if d.s.anchorPage.flags&4 != 0 {
		d.gran = max(d.gran, 0)
	}
	d.base, d.opened = d.gran, true
	d.firstGranule = d.s.anchorPage.granule
	d.origin = max(d.base, 0)
	if d.last < d.origin {
		return nil, errBadOgg
	}
	d.skipTo(d.origin)
	return d, nil
}

func (d *vorbisDecoder) Format() Format { return d.format }

func (d *vorbisDecoder) Len() int64 { return d.last - d.origin }

func (d *vorbisDecoder) Read(p []float32) (int, error) {
	ch := d.format.Channels
	for len(d.pend) == 0 && d.err == nil && d.gran < d.last {
		d.err = d.decode()
	}
	if d.gran >= d.last {
		return 0, io.EOF
	}
	n := int(min(int64(len(p)/ch), int64(len(d.pend)/ch), d.last-d.gran))
	if n == 0 && errors.Is(d.err, io.EOF) {
		return 0, io.ErrUnexpectedEOF // the packets end before the last page's granule
	}
	if n == 0 {
		return 0, d.err
	}
	copy(p, d.pend[:n*ch])
	d.pend = d.pend[n*ch:]
	d.gran += int64(n)
	return n, nil
}

// decode decodes the next packet onto pend. Until the granule of pend is
// known, pend keeps growing; the end of a page that completes a packet
// tells it.
func (d *vorbisDecoder) decode() error {
	packet, granule, err := d.s.packet(true)
	if err != nil {
		return err
	}
	var out []float32
	err = vorbisCall(func() (err error) {
		out, err = d.v.DecodeInto(packet, d.buf)
		return err
	})
	if err != nil {
		return err
	}
	d.pend = append(d.pend, out...)
	if !d.known && granule >= 0 {
		d.gran = granule - int64(len(d.pend)/d.format.Channels)
		d.known = true
	}
	if !d.known && len(d.pend) > maxVorbisPacket {
		return errBadOgg // no page says where the sound lies
	}
	return nil
}

// anchor starts decoding at the page at off and decodes until the granule of
// what it decoded is known. From dataStart it is known once open has found
// it.
func (d *vorbisDecoder) anchor(off int64) error {
	d.s.at(off)
	d.v.Clear()
	d.pend, d.err = d.pend[:0], nil
	d.gran, d.known = d.base, off == d.dataStart && d.opened
	for !d.known {
		if err := d.decode(); err != nil {
			return err
		}
	}
	return nil
}

func (d *vorbisDecoder) SeekFrame(frame int64) error {
	if frame < 0 {
		return errors.New("vorbis: seek before the start")
	}
	t := d.origin + frame
	if t >= d.last {
		d.pend, d.gran, d.known, d.err = d.pend[:0], d.last, true, nil
		return nil
	}
	// Decode from the last page that ends at or before t. If its first
	// packet that begins on it ends on a later page, decoding starts too
	// late: then from the page before.
	limit := t
	for {
		off, err := d.pageBefore(limit)
		if err == nil {
			err = d.anchor(off)
		}
		if err != nil {
			d.err = err
			return err
		}
		if d.gran <= t {
			break
		}
		limit = d.s.startPage.granule - 1
	}
	d.skipTo(t)
	return nil
}

// skipTo decodes and drops frames up to the granule t. An error is left for
// Read to return.
func (d *vorbisDecoder) skipTo(t int64) {
	ch := int64(d.format.Channels)
	for d.gran < t && d.err == nil {
		if len(d.pend) == 0 {
			d.err = d.decode()
			continue
		}
		k := min(t-d.gran, int64(len(d.pend))/ch)
		d.pend = d.pend[k*ch:]
		d.gran += k
	}
}

// pageBefore returns the offset of the last page of the stream whose
// granule is at most t, or dataStart if there is none.
//
// Like FLAC's seek, the search narrows a bracket of pages, lo at or before
// t and hi after it. Each probe reads at an offset that their granules put
// a little before t, and takes the first page there. It ends when the
// bracket is within scanBytes, or t lies, by the same estimate, within half
// of that after lo; then it reads the pages from lo in turn. When a probe
// did not halve the distance to t on its side, the next one takes the
// middle, so the bracket at least halves every two probes.
func (d *vorbisDecoder) pageBefore(t int64) (int64, error) {
	if t < d.firstGranule {
		return d.dataStart, nil
	}
	type mark struct{ off, granule int64 }
	lo, hi := mark{d.dataStart, d.base}, mark{d.size, d.last}
	bisect := false
	for hi.off-lo.off > scanBytes {
		frac := (float64(t) - float64(lo.granule)) / (float64(hi.granule) - float64(lo.granule))
		guess := lo.off + int64(frac*float64(hi.off-lo.off))
		if frac >= 0 && guess-lo.off < scanBytes/2 {
			break
		}
		at := guess - scanBytes/4
		if bisect || !(frac > 0 && frac < 1) {
			at = lo.off + (hi.off-lo.off)/2
		}
		at = min(max(at, lo.off+1), hi.off-1)
		p, err := d.s.syncPage(at, hi.off)
		switch {
		case err != nil:
			return 0, err
		case p == nil:
			hi.off, bisect = at, true // no page of the stream starts in [at, hi.off)
		case p.granule <= t:
			bisect = t-p.granule > (t-lo.granule)/2
			lo = mark{p.off, p.granule}
		default:
			bisect = p.granule-t > (hi.granule-t)/2
			hi = mark{p.off, p.granule}
		}
	}
	found := max(lo.off, d.dataStart)
	for off := lo.off; off < hi.off; {
		p, err := readOggPage(d.s.r, off)
		if err != nil {
			return 0, err
		}
		if p.serial == d.s.serial && p.granule >= 0 {
			if p.granule > t {
				break
			}
			found = p.off
		}
		off = p.end
	}
	return found, nil
}

// vorbisCall calls f, turning a panic of the vorbis package on a damaged
// packet or header into an error.
func vorbisCall(f func() error) (err error) {
	defer func() {
		if recover() != nil {
			err = errors.New("vorbis: bad packet")
		}
	}()
	return f()
}

// checkCodebooks reads the codebooks at the start of a setup header, after
// its type and "vorbis", and refuses those the vorbis package would decode
// wrongly or that would make it allocate without bound: a Huffman code that
// is not complete or has no entry, either of which it walks forever, sizes
// that header fields claim and the header does not hold. A code of no
// entries is legal, and libvorbis writes none at any quality.
func checkCodebooks(p []byte) error {
	b := oggBits{p: p}
	n := int(b.read(8)) + 1
	total := 0
	for range n {
		if b.read(24) != 0x564342 {
			return errBadOgg
		}
		dims := int(b.read(16))
		entries := int(b.read(24))
		if dims == 0 || entries == 0 {
			return errBadOgg
		}
		// The code's lengths; kraft sums 2^(32-length) over the entries
		// used, 2^32 for a complete code.
		var kraft uint64
		used := 0
		if b.read(1) == 0 {
			sparse := b.read(1) == 1
			if entries > b.left() {
				return errBadOgg
			}
			for range entries {
				if !sparse || b.read(1) == 1 {
					kraft += 1 << (32 - (b.read(5) + 1))
					used++
				}
			}
		} else {
			length := b.read(5) + 1
			for e := 0; e < entries; length++ {
				k := int(b.read(bitLen(entries - e)))
				if k > entries-e || length > 32 {
					return errBadOgg
				}
				kraft += uint64(k) << (32 - length)
				used += k
				e += k
				if b.bad() {
					return errBadOgg
				}
			}
		}
		if used == 0 || used > 1 && kraft != 1<<32 || kraft > 1<<32 {
			return errBadOgg
		}
		total += 9 * entries // the tree the vorbis package builds
		switch lookup := b.read(4); lookup {
		case 0:
		case 1, 2:
			b.read(32)
			b.read(32)
			bits := int(b.read(4)) + 1
			b.read(1)
			values := entries * dims
			if lookup == 1 {
				values = lookup1(entries, dims)
			}
			if values > b.left()/bits {
				return errBadOgg
			}
			b.pos += values * bits
			total += 4*values + 4*entries*dims
		default:
			return errBadOgg
		}
		if b.bad() || total > maxCodebooks {
			return errBadOgg
		}
	}

	return nil
}

// lookup1 is the greatest r whose dims-th power is at most entries.
func lookup1(entries, dims int) int {
	r := int(math.Floor(math.Pow(float64(entries), 1/float64(dims))))
	for math.Pow(float64(r+1), float64(dims)) <= float64(entries) {
		r++
	}
	for r > 0 && math.Pow(float64(r), float64(dims)) > float64(entries) {
		r--
	}
	return r
}

// bitLen is the number of bits of v.
func bitLen(v int) int {
	n := 0
	for ; v > 0; v >>= 1 {
		n++
	}
	return n
}

// oggBits reads the bits of a Vorbis header, least significant first. Past
// the end it reads zeros and reports bad.
type oggBits struct {
	p   []byte
	pos int // in bits
}

func (b *oggBits) bad() bool { return b.pos > 8*len(b.p) }
func (b *oggBits) left() int { return max(8*len(b.p)-b.pos, 0) }

func (b *oggBits) read(n int) uint32 {
	var v uint32
	for i := range n {
		if k := b.pos + i; k < 8*len(b.p) {
			v |= uint32(b.p[k>>3]>>(k&7)&1) << i
		}
	}
	b.pos += n
	return v
}

// oggPage is a page of an Ogg stream.
type oggPage struct {
	off, end int64 // the offsets of its first byte and of the byte after it
	flags    byte  // 1: continues a packet, 2: first page, 4: last page
	granule  int64
	serial   uint32
	segs     []byte // the lacing values
	body     []byte
}

// readOggPage reads the page at off. Its checksum must hold.
func readOggPage(r io.ReadSeeker, off int64) (*oggPage, error) {
	if _, err := r.Seek(off, io.SeekStart); err != nil {
		return nil, err
	}
	var h [27 + 255]byte
	if _, err := io.ReadFull(r, h[:27]); err != nil {
		return nil, unexpected(err)
	}
	if string(h[:4]) != "OggS" || h[4] != 0 {
		return nil, errBadOgg
	}
	head := h[:27+int(h[26])]
	if _, err := io.ReadFull(r, head[27:]); err != nil {
		return nil, unexpected(err)
	}
	n := len(head)
	for _, s := range head[27:] {
		n += int(s)
	}
	page := make([]byte, n)
	copy(page, head)
	if _, err := io.ReadFull(r, page[len(head):]); err != nil {
		return nil, unexpected(err)
	}
	p := parseOggPage(page)
	if p == nil {
		return nil, errBadOgg
	}
	p.off, p.end = off, off+int64(n)
	return p, nil
}

// parseOggPage parses the page at the start of b, or returns nil if there
// is no whole page there whose checksum holds.
func parseOggPage(b []byte) *oggPage {
	if len(b) < 27 || string(b[:4]) != "OggS" || b[4] != 0 || len(b) < 27+int(b[26]) {
		return nil
	}
	segs := b[27 : 27+int(b[26])]
	n := len(segs) + 27
	for _, s := range segs {
		n += int(s)
	}
	if len(b) < n {
		return nil
	}
	sum := binary.LittleEndian.Uint32(b[22:])
	var c uint32
	for i, x := range b[:n] {
		if i >= 22 && i < 26 {
			x = 0
		}
		c = c<<8 ^ oggCRC[byte(c>>24)^x]
	}
	if c != sum {
		return nil
	}
	return &oggPage{
		flags:   b[5],
		granule: int64(binary.LittleEndian.Uint64(b[6:])),
		serial:  binary.LittleEndian.Uint32(b[14:]),
		segs:    segs,
		body:    b[27+len(segs) : n],
		end:     int64(n),
	}
}

var oggCRC = func() (t [256]uint32) {
	for i := range t {
		c := uint32(i) << 24
		for range 8 {
			c = c<<1 ^ -(c>>31)&0x04C11DB7
		}
		t[i] = c
	}
	return t
}()

// lastOggPage returns the last page of the file, which starts after from.
func lastOggPage(r io.ReadSeeker, from, size int64) (*oggPage, error) {
	at := max(size-maxOggPage, from)
	if _, err := r.Seek(at, io.SeekStart); err != nil {
		return nil, err
	}
	b := make([]byte, size-at)
	if _, err := io.ReadFull(r, b); err != nil {
		return nil, unexpected(err)
	}
	for i := len(b) - 27; i >= 0; i-- {
		if b[i] != 'O' {
			continue
		}
		if p := parseOggPage(b[i:]); p != nil && p.granule >= 0 {
			p.off, p.end = at+int64(i), at+int64(i)+p.end
			return p, nil
		}
	}
	return nil, errBadOgg
}

// oggStream reads the packets of one logical stream, page by page.
type oggStream struct {
	r      io.ReadSeeker
	serial uint32
	page   *oggPage // the page being read; nil before the first
	seg    int      // the next lacing value of page
	data   int      // the offset in page's body of that segment
	next   int64    // the offset of the page after page
	pkt    []byte   // the packet being put together
	// startPage is the page reading started at; anchorPage is the first
	// page since then that completed a packet.
	startPage, anchorPage *oggPage
	fresh                 bool // a packet begins on the page; it is read whole
}

// at starts reading at the page at off, with the first packet that begins
// on it.
func (s *oggStream) at(off int64) {
	s.page, s.next, s.pkt = nil, off, s.pkt[:0]
	s.startPage, s.anchorPage = nil, nil
}

// packet returns the next packet, and the granule its page gives if the
// packet is the last completed on that page, else -1. The bytes of a packet
// not kept are not put together; its first bytes are returned. It returns
// io.EOF after the last packet of the stream.
func (s *oggStream) packet(keep bool) ([]byte, int64, error) {
	s.pkt = s.pkt[:0]
	for {
		if s.page == nil || s.seg == len(s.page.segs) {
			if s.page != nil && s.page.flags&4 != 0 {
				return nil, -1, io.EOF
			}
			if err := s.nextPage(); err != nil {
				return nil, -1, err
			}
			continue
		}
		lace := int(s.page.segs[s.seg])
		seg := s.page.body[s.data : s.data+lace]
		s.seg++
		s.data += lace
		if s.fresh && (keep || len(s.pkt) < 16) {
			if len(s.pkt)+lace > maxVorbisPacket {
				return nil, -1, errBadOgg
			}
			s.pkt = append(s.pkt, seg...)
		}
		if lace == 255 {
			continue
		}
		// The packet ends here.
		if !s.fresh {
			// The end of a packet that began before reading did.
			s.fresh = true
			s.pkt = s.pkt[:0]
			continue
		}
		if s.anchorPage == nil {
			s.anchorPage = s.page
		}
		granule := int64(-1)
		if !s.morePackets() {
			granule = s.page.granule
		}
		return s.pkt, granule, nil
	}
}

// morePackets reports whether another packet ends on the page after the
// lacing value just read.
func (s *oggStream) morePackets() bool {
	for _, l := range s.page.segs[s.seg:] {
		if l < 255 {
			return true
		}
	}
	return false
}

// nextPage reads the next page of the stream.
func (s *oggStream) nextPage() error {
	for {
		p, err := readOggPage(s.r, s.next)
		if err != nil {
			return err
		}
		s.next = p.end
		if p.serial != s.serial {
			continue
		}
		if s.startPage == nil {
			s.startPage = p
			// A packet continued from before is skipped.
			s.fresh = p.flags&1 == 0
		} else if p.flags&1 == 0 && len(s.pkt) > 0 {
			return errBadOgg // a packet broken off
		}
		s.page, s.seg, s.data = p, 0, 0
		return nil
	}
}

// syncPage returns a page of the stream with a granule that starts at or
// after off and before limit, or nil if there is none. A page starts within
// maxOggPage bytes of any offset in a stream: it reads a little first, and
// two pages' worth if that finds nothing.
func (s *oggStream) syncPage(off, limit int64) (*oggPage, error) {
	for _, size := range []int64{16 << 10, 2 * maxOggPage} {
		if _, err := s.r.Seek(off, io.SeekStart); err != nil {
			return nil, err
		}
		b := make([]byte, min(size, limit-off+maxOggPage))
		n, err := io.ReadFull(s.r, b)
		if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
			return nil, err
		}
		b = b[:n]
		for i := 0; ; {
			j := bytes.Index(b[i:], []byte("OggS"))
			if j < 0 || off+int64(i+j) >= limit {
				break
			}
			i += j
			p := parseOggPage(b[i:])
			if p == nil {
				i++
				continue
			}
			p.off, p.end = off+int64(i), off+int64(i)+p.end
			if p.serial == s.serial && p.granule >= 0 {
				return p, nil
			}
			i = int(p.end - off)
		}
		if int64(n) < size {
			break // it read past limit by a page
		}
	}
	return nil, nil
}
