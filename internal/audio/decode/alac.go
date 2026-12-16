package decode

import (
	"encoding/binary"
	"errors"
	"math/bits"
)

// Apple Lossless, as Apple's open-source reference decoder (Apache 2.0)
// defines it, decoded here: no decoder in the module graph keeps the
// channels apart. The MP4 container is mp4.go's.

var errBadALAC = errors.New("alac: bad packet")

// maxALACFrames bounds the frames of one packet, which size its buffers.
// Encoders write 4096.
const maxALACFrames = 1 << 16

// alacCodec decodes the packets of an ALAC track. Each packet stands alone.
type alacCodec struct {
	frameLength int
	bitDepth    int
	channels    int
	pb, mb, kb  uint32
	scale       float32

	predictor []int32
	mix       [2][]int32
	shift     []uint16
}

// newALAC reads the ALACSpecificConfig of a track, the 24 bytes of its
// magic cookie.
func newALAC(cookie []byte) (*alacCodec, error) {
	if len(cookie) < 24 {
		return nil, errors.New("alac: short magic cookie")
	}
	c := &alacCodec{
		frameLength: int(binary.BigEndian.Uint32(cookie)),
		bitDepth:    int(cookie[5]),
		pb:          uint32(cookie[6]),
		mb:          uint32(cookie[7]),
		kb:          uint32(cookie[8]),
		channels:    int(cookie[9]),
	}
	switch {
	case c.channels > 2:
		return nil, unsupportedChannels(c.channels)
	case c.bitDepth != 16 && c.bitDepth != 20 && c.bitDepth != 24:
		// 32-bit ALAC would not fit float32 exactly; no encoder in use
		// writes other depths.
		return nil, unsupported("%d-bit ALAC is not supported", c.bitDepth)
	case cookie[4] != 0 || c.channels == 0 || c.frameLength == 0 || c.frameLength > maxALACFrames || c.kb > 31:
		return nil, errors.New("alac: bad magic cookie")
	}
	c.scale = 1 / float32(int32(1)<<(c.bitDepth-1))
	c.predictor = make([]int32, c.frameLength)
	c.mix[0] = make([]int32, c.frameLength)
	c.mix[1] = make([]int32, c.frameLength)
	c.shift = make([]uint16, 2*c.frameLength)
	return c, nil
}

func (c *alacCodec) reset() {}

// The element tags of an ALAC packet.
const (
	alacSCE = 0 // one channel
	alacCPE = 1 // a pair of channels
	alacLFE = 3
	alacDSE = 4 // data, skipped
	alacFIL = 6 // fill, skipped
	alacEND = 7
)

// decode appends the frames of packet to pcm. A packet holds one element of
// one or two channels per channel of the track, then an end tag.
func (c *alacCodec) decode(pcm []float32, packet []byte) ([]float32, error) {
	b := alacBits{p: packet}
	ch := 0
	frames := -1
	start := len(pcm)
	for {
		tag := b.read(3)
		if b.bad() {
			return pcm[:start], errBadALAC
		}
		switch tag {
		case alacSCE, alacLFE, alacCPE:
			n := 1
			if tag == alacCPE {
				n = 2
			}
			if ch+n > c.channels {
				return pcm[:start], errBadALAC
			}
			k, err := c.element(&b, n)
			if err != nil || frames >= 0 && k != frames {
				return pcm[:start], errBadALAC
			}
			if frames < 0 {
				frames = k
				pcm = append(pcm, make([]float32, k*c.channels)...)
			}
			out := pcm[start:]
			for i := range n {
				for j, v := range c.mix[i][:k] {
					out[j*c.channels+ch+i] = float32(v) * c.scale
				}
			}
			ch += n
		case alacDSE:
			b.read(4) // the element's instance tag
			aligned := b.read(1) == 1
			count := b.read(8)
			if count == 255 {
				count += b.read(8)
			}
			if aligned {
				b.align()
			}
			b.skip(8 * int(count))
		case alacFIL:
			count := b.read(4)
			if count == 15 {
				count += b.read(8) - 1
			}
			b.skip(8 * int(count))
		case alacEND:
			if ch != c.channels || b.bad() {
				return pcm[:start], errBadALAC
			}
			return pcm, nil
		default:
			return pcm[:start], errBadALAC
		}
	}
}

// element decodes a channel element of n channels into c.mix and returns
// its number of frames.
func (c *alacCodec) element(b *alacBits, n int) (int, error) {
	b.read(4) // the element's instance tag
	if b.read(12) != 0 {
		return 0, errBadALAC
	}
	partial := b.read(1) == 1
	bytesShifted := int(b.read(2))
	escape := b.read(1) == 1
	if bytesShifted == 3 {
		return 0, errBadALAC
	}
	frames := c.frameLength
	if partial {
		frames = int(b.read(32))
		if frames == 0 || frames > c.frameLength {
			return 0, errBadALAC
		}
	}
	shift := 8 * bytesShifted
	// The pair is coded with one bit more: its second channel is a
	// difference.
	chanBits := c.bitDepth - shift + n - 1

	var mixBits, mixRes int32
	if !escape {
		mixBits = int32(b.read(8))
		mixRes = int32(int8(b.read(8)))
		var mode, denShift, pbFactor, order [2]uint32
		var coefs [2][32]int16
		for i := range n {
			h := b.read(8)
			mode[i], denShift[i] = h>>4, h&15
			h = b.read(8)
			pbFactor[i], order[i] = h>>5, h&31
			for j := range order[i] {
				coefs[i][j] = int16(b.read(16))
			}
		}
		// The low bytes the encoder set aside come before the residuals.
		shiftBits := *b
		b.skip(shift * frames * n)
		for i := range n {
			if !c.residuals(b, c.predictor[:frames], c.pb*pbFactor[i]/4, uint32(chanBits)) {
				return 0, errBadALAC
			}
			if mode[i] != 0 {
				unpredict(c.predictor[:frames], c.predictor[:frames], nil, 31, uint32(chanBits), 0)
			}
			unpredict(c.predictor[:frames], c.mix[i][:frames], coefs[i][:order[i]], int(order[i]), uint32(chanBits), denShift[i])
		}
		if shift > 0 {
			for j := range frames * n {
				c.shift[j] = uint16(shiftBits.read(shift))
			}
		}
	} else {
		// Uncompressed: the samples verbatim, interleaved.
		shift = 0
		chanBits = c.bitDepth
		for j := range frames {
			for i := range n {
				c.mix[i][j] = int32(b.read(chanBits)<<(32-chanBits)) >> (32 - chanBits)
			}
		}
	}
	if b.bad() {
		return 0, errBadALAC
	}

	if n == 2 && mixRes != 0 {
		u, v := c.mix[0][:frames], c.mix[1][:frames]
		for j := range u {
			l := u[j] + v[j] - (mixRes*v[j])>>(uint32(mixBits)&31)
			u[j], v[j] = l, l-v[j]
		}
	}
	if shift > 0 {
		for i := range n {
			m := c.mix[i][:frames]
			for j := range m {
				m[j] = m[j]<<shift | int32(c.shift[j*n+i])
			}
		}
	}
	return frames, nil
}

// residuals decodes the adaptive Golomb-coded prediction residuals of one
// channel into out. pb is the rate at which the mean adapts. It reports
// false when the bits run out or a run of zeros overruns the frame.
func (c *alacCodec) residuals(b *alacBits, out []int32, pb, maxBits uint32) bool {
	const (
		qbShift    = 9
		qb         = 1 << qbShift
		mmulShift  = 2
		mdenShift  = qbShift - mmulShift - 1
		moff       = 1 << (mdenShift - 2)
		bitOff     = 24
		meanClamp  = 0xFFFF
		maxPrefix  = 9
		runEscBits = 16
	)
	mb := c.mb
	wb := uint32(1)<<c.kb - 1
	var zmode uint32
	for i := 0; i < len(out); {
		if b.bad() {
			return false
		}
		k := min(uint32(31-bits.LeadingZeros32((mb>>qbShift)+3)), c.kb)
		n := b.golomb(uint32(1)<<k-1, k, maxBits, maxPrefix)
		d := n + zmode
		out[i] = int32((d+1)>>1) * (-int32(d&1) | 1)
		i++
		mb = pb*(n+zmode) + mb - (pb*mb)>>qbShift
		if n > meanClamp {
			mb = meanClamp
		}
		zmode = 0
		if mb<<mmulShift < qb && i < len(out) {
			// A run of zeros.
			zmode = 1
			k := uint32(bits.LeadingZeros32(mb)) - bitOff + (mb+moff)>>mdenShift
			run := int(b.golomb((uint32(1)<<k-1)&wb, k, runEscBits, maxPrefix))
			if run > len(out)-i {
				return false
			}
			clear(out[i : i+run])
			i += run
			if run >= 65535 {
				zmode = 0
			}
			mb = 0
		}
	}
	return !b.bad()
}

// unpredict undoes the adaptive linear prediction of one channel: in holds
// the residuals, out receives the samples, which may be in itself. An order
// of 31 is a first-order difference.
func unpredict(in, out []int32, coefs []int16, order int, chanBits, denShift uint32) {
	if len(in) == 0 {
		return
	}
	chanShift := 32 - chanBits
	out[0] = in[0]
	switch order {
	case 0:
		copy(out[1:], in[1:])
		return
	case 31:
		prev := out[0]
		for j := 1; j < len(in); j++ {
			prev = (in[j] + prev) << chanShift >> chanShift
			out[j] = prev
		}
		return
	}
	for j := 1; j <= order && j < len(in); j++ {
		out[j] = (in[j] + out[j-1]) << chanShift >> chanShift
	}
	denHalf := int32(1) << denShift >> 1
	for j := order + 1; j < len(in); j++ {
		top := out[j-order-1]
		h := out[j-order : j] // the last order samples, oldest first
		var sum int32
		for k := range order {
			sum += int32(coefs[k]) * (h[order-1-k] - top)
		}
		del := in[j]
		del0 := del
		del += top + (sum+denHalf)>>denShift
		out[j] = del << chanShift >> chanShift
		// The coefficients adapt toward the sign of the residual.
		switch {
		case del0 > 0:
			for k := order - 1; k >= 0 && del0 > 0; k-- {
				dd := top - h[order-1-k]
				sgn := sign(dd)
				coefs[k] -= int16(sgn)
				del0 -= int32(order-k) * ((sgn * dd) >> denShift)
			}
		case del0 < 0:
			for k := order - 1; k >= 0 && del0 < 0; k-- {
				dd := top - h[order-1-k]
				sgn := sign(dd)
				coefs[k] += int16(sgn)
				del0 -= int32(order-k) * ((-sgn * dd) >> denShift)
			}
		}
	}
}

func sign(v int32) int32 {
	switch {
	case v > 0:
		return 1
	case v < 0:
		return -1
	}
	return 0
}

// alacBits reads the bits of a packet, most significant first. Past the end
// it reads zeros and reports bad.
type alacBits struct {
	p   []byte
	pos int // in bits
}

func (b *alacBits) bad() bool { return b.pos > 8*len(b.p) }

// peek32 returns the 32 bits at the position.
func (b *alacBits) peek32() uint32 {
	var v uint64
	i := b.pos >> 3
	for k := range 5 {
		v <<= 8
		if i+k < len(b.p) {
			v |= uint64(b.p[i+k])
		}
	}
	return uint32(v >> (8 - b.pos&7))
}

// read returns the next n bits, n ≤ 32.
func (b *alacBits) read(n int) uint32 {
	if n == 0 {
		return 0
	}
	v := b.peek32() >> (32 - n)
	b.pos += n
	return v
}

func (b *alacBits) skip(n int) { b.pos += n }

func (b *alacBits) align() { b.pos = (b.pos + 7) &^ 7 }

// golomb reads a value of the adaptive Golomb code: a unary prefix of up to
// maxPrefix ones, then k bits; a full prefix escapes to escBits bits
// verbatim. m is 2^k-1.
func (b *alacBits) golomb(m, k, escBits uint32, maxPrefix int) uint32 {
	w := b.peek32()
	pre := bits.LeadingZeros32(^w)
	if pre >= maxPrefix {
		b.pos += maxPrefix
		return b.read(int(escBits))
	}
	b.pos += pre + 1
	if k <= 1 {
		// With k of 1, m is 1 and the value is the prefix.
		return uint32(pre) * m
	}
	v := w << (pre + 1) >> (32 - k)
	if v < 2 {
		b.pos += int(k) - 1
		return uint32(pre) * m
	}
	b.pos += int(k)
	return uint32(pre)*m + v - 1
}
