package decode

import (
	"encoding/binary"
	"errors"
	"io"
	"math"
	"slices"
)

// pcmDecoder reads uncompressed samples, as WAV and AIFF files hold them.
type pcmDecoder struct {
	r      io.ReadSeeker
	format Format
	start  int64 // the offset of the first frame
	length int64
	width  int // bytes per sample
	big    bool
	// unsigned is 8-bit WAV, whose samples are offset by 128; float is
	// 32-bit IEEE floating point, which may exceed [-1, 1] but must be
	// finite.
	unsigned bool
	float    bool

	pos int64 // the next frame
	buf []byte
	err error // what Read returns until Seek
}

func isWAV(head []byte) bool {
	return (string(head[:4]) == "RIFF" || string(head[:4]) == "RF64") && string(head[8:12]) == "WAVE"
}

func isAIFF(head []byte) bool {
	return string(head[:4]) == "FORM" && (string(head[8:12]) == "AIFF" || string(head[8:12]) == "AIFC")
}

// chunk is a chunk of a RIFF or IFF file: its ID, and the offset and size of
// its body.
type chunk struct {
	id   string
	off  int64
	size int64
}

// chunks calls f for each chunk of the file in r, from offset off on, until
// f returns false or the file ends. The chunks have 32-bit sizes, in the
// byte order order, and are padded to an even size.
func chunks(r io.ReadSeeker, off int64, order binary.ByteOrder, f func(chunk) (bool, error)) error {
	for {
		if _, err := r.Seek(off, io.SeekStart); err != nil {
			return err
		}
		var h [8]byte
		if _, err := io.ReadFull(r, h[:]); err != nil {
			if err == io.EOF || err == io.ErrUnexpectedEOF {
				return nil
			}
			return err
		}
		c := chunk{string(h[:4]), off + 8, int64(order.Uint32(h[4:]))}
		more, err := f(c)
		if err != nil || !more {
			return err
		}
		off = c.off + c.size + c.size&1
	}
}

// readChunk reads the first n bytes of the body of c, at most its size. The
// reader is at the start of the body.
func readChunk(r io.Reader, c chunk, n int) ([]byte, error) {
	b := make([]byte, min(int64(n), c.size))
	_, err := io.ReadFull(r, b)
	return b, unexpected(err)
}

func openWAV(r io.ReadSeeker) (Decoder, error) {
	start, err := r.Seek(0, io.SeekCurrent)
	if err != nil {
		return nil, err
	}
	var fmtChunk []byte
	data := chunk{off: -1}
	ds64Size := int64(-1) // the size of the data chunk of an RF64 file
	err = chunks(r, start+12, binary.LittleEndian, func(c chunk) (bool, error) {
		var err error
		switch c.id {
		case "fmt ":
			fmtChunk, err = readChunk(r, c, 40)
		case "ds64":
			var b []byte
			if b, err = readChunk(r, c, 16); len(b) == 16 {
				ds64Size = int64(binary.LittleEndian.Uint64(b[8:]))
			}
		case "data":
			data = c
			switch {
			case c.size == math.MaxUint32 && ds64Size >= 0:
				data.size = ds64Size
			case c.size == math.MaxUint32 || c.size == 0:
				data.size = -1 // written while streaming: to the end of the file
			}
			// The format chunk comes before the data in practice. After
			// it, it is found only if the data's size is right.
		}
		return fmtChunk == nil || data.off < 0, err
	})
	if err != nil {
		return nil, err
	}
	if len(fmtChunk) < 16 || data.off < 0 {
		return nil, errors.New("wav: no format or data")
	}

	f := fmtChunk
	tag := binary.LittleEndian.Uint16(f)
	channels := int(binary.LittleEndian.Uint16(f[2:]))
	rate := int64(binary.LittleEndian.Uint32(f[4:]))
	align := int(binary.LittleEndian.Uint16(f[12:]))
	depth := int(binary.LittleEndian.Uint16(f[14:]))
	if tag == 0xFFFE { // WAVE_FORMAT_EXTENSIBLE
		// The subformat is a GUID whose first two bytes are the format tag
		// of the format it extends, PCM or IEEE float here.
		if len(f) < 40 || string(f[26:40]) != "\x00\x00\x00\x00\x10\x00\x80\x00\x00\xaa\x00\x38\x9b\x71" {
			return nil, unsupported("this kind of WAV is not supported")
		}
		if valid := int(binary.LittleEndian.Uint16(f[18:])); valid > 0 && valid <= depth {
			depth = valid
		}
		tag = binary.LittleEndian.Uint16(f[24:])
	}
	if channels == 0 || align == 0 || align%channels != 0 {
		return nil, errors.New("wav: bad format")
	}
	d := &pcmDecoder{width: align / channels, unsigned: align/channels == 1}
	switch {
	case tag == 1 && d.width <= 4 && depth > 0 && depth <= 8*d.width:
	case tag == 3 && d.width == 4:
		d.float = true
	case tag == 3:
		return nil, unsupported("%d-bit floating-point WAV is not supported", 8*d.width)
	default:
		return nil, unsupported("this kind of WAV is not supported")
	}
	if err := d.open(r, rate, channels, depth, data); err != nil {
		return nil, err
	}
	return d, nil
}

func openAIFF(r io.ReadSeeker) (Decoder, error) {
	start, err := r.Seek(0, io.SeekCurrent)
	if err != nil {
		return nil, err
	}
	var head [12]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return nil, unexpected(err)
	}
	aifc := string(head[8:]) == "AIFC"
	var comm []byte
	data := chunk{off: -1}
	err = chunks(r, start+12, binary.BigEndian, func(c chunk) (bool, error) {
		var err error
		switch c.id {
		case "COMM":
			comm, err = readChunk(r, c, 22)
		case "SSND":
			// The samples start offset bytes into the chunk, after its
			// 8-byte header.
			var b []byte
			if b, err = readChunk(r, c, 8); len(b) == 8 {
				skip := 8 + int64(binary.BigEndian.Uint32(b))
				data = chunk{c.id, c.off + skip, max(c.size-skip, 0)}
			}
		}
		return comm == nil || data.off < 0, err
	})
	if err != nil {
		return nil, err
	}
	if len(comm) < 18 || data.off < 0 || aifc && len(comm) < 22 {
		return nil, errors.New("aiff: no format or data")
	}

	channels := int(binary.BigEndian.Uint16(comm))
	frames := int64(binary.BigEndian.Uint32(comm[2:]))
	depth := int(binary.BigEndian.Uint16(comm[6:]))
	rate := extendedRate(comm[8:18])
	if depth == 0 || depth > 32 || rate == 0 {
		return nil, errors.New("aiff: bad format")
	}
	d := &pcmDecoder{width: (depth + 7) / 8, big: true}
	if aifc {
		switch string(comm[18:22]) {
		case "NONE":
		case "sowt":
			d.big = false
		case "fl32", "FL32":
			if depth != 32 {
				return nil, errors.New("aiff: bad format")
			}
			d.float = true
		default:
			return nil, unsupported("compressed AIFF is not supported")
		}
	}
	data.size = min(data.size, frames*int64(channels*d.width))
	if err := d.open(r, rate, channels, depth, data); err != nil {
		return nil, err
	}
	return d, nil
}

// extendedRate returns the sample rate in an 80-bit IEEE extended number,
// rounded, or 0 when it is not between 1 and 2^32.
func extendedRate(b []byte) int64 {
	exp := int(binary.BigEndian.Uint16(b))
	mant := binary.BigEndian.Uint64(b[2:])
	shift := 16383 + 63 - exp // a sign bit makes exp too large
	if shift < 32 || shift > 63 {
		return 0
	}
	return int64((mant>>(shift-1) + 1) >> 1)
}

// open checks the format and positions r at the first frame. The length is
// the data's size, or what the file holds after its start when the size is
// -1, unknown.
func (d *pcmDecoder) open(r io.ReadSeeker, rate int64, channels, depth int, data chunk) error {
	switch {
	case channels == 0 || rate == 0:
		return errors.New("pcm: bad format")
	case channels > 2:
		return unsupportedChannels(channels)
	}
	size, err := r.Seek(0, io.SeekEnd)
	if err != nil {
		return err
	}
	frameBytes := int64(channels * d.width)
	d.r = r
	d.format = Format{Rate: int(rate), Channels: channels, Bits: depth}
	d.start = data.off
	if data.size < 0 {
		data.size = max(size-data.off, 0)
	}
	d.length = data.size / frameBytes
	_, err = r.Seek(d.start, io.SeekStart)
	return err
}

func (d *pcmDecoder) Format() Format { return d.format }

func (d *pcmDecoder) Len() int64 { return d.length }

func (d *pcmDecoder) Read(p []float32) (int, error) {
	if d.err != nil {
		return 0, d.err
	}
	if d.pos >= d.length {
		return 0, io.EOF
	}
	ch := d.format.Channels
	frameBytes := ch * d.width
	want := int(min(int64(len(p)/ch), d.length-d.pos))
	if cap(d.buf) < want*frameBytes {
		d.buf = make([]byte, want*frameBytes)
	}
	n, err := io.ReadFull(d.r, d.buf[:want*frameBytes])
	k := n / frameBytes
	if k < want {
		// The file is shorter than its header says, or the stream failed.
		d.err = err
		if err == io.EOF {
			d.err = io.ErrUnexpectedEOF
		}
	}
	b := d.buf[:k*frameBytes]
	shift := uint(32 - 8*d.width)
	for i := range p[:k*ch] {
		s := b[i*d.width : (i+1)*d.width]
		var x uint32
		if d.big {
			for _, c := range s {
				x = x<<8 | uint32(c)
			}
		} else {
			for _, c := range slices.Backward(s) {
				x = x<<8 | uint32(c)
			}
		}
		if d.float && x&0x7F800000 == 0x7F800000 {
			// NaN or infinity: deliver the frames before it.
			k = i / ch
			d.err = errors.New("pcm: a sample is not a finite number")
			break
		}
		switch {
		case d.float:
			p[i] = math.Float32frombits(x)
		case d.unsigned:
			p[i] = float32(int32(x<<shift^0x80000000)) * 0x1p-31
		default:
			// Left-justified, the sample is exact in float32 up to 24 bits.
			p[i] = float32(int32(x<<shift)) * 0x1p-31
		}
	}
	d.pos += int64(k)
	if k == 0 {
		return 0, d.err
	}
	return k, nil
}

func (d *pcmDecoder) SeekFrame(frame int64) error {
	if frame < 0 {
		return errors.New("pcm: seek before the start")
	}
	d.pos = min(frame, d.length)
	d.err = nil
	_, err := d.r.Seek(d.start+d.pos*int64(d.format.Channels*d.width), io.SeekStart)
	if err != nil {
		d.err = err
	}
	return err
}
