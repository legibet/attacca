package decode

import (
	"encoding/binary"
	"errors"

	aacpcm "github.com/tphakala/go-aac/pcm"
)

// AAC-LC is decoded by go-aac (LGPL-2.1-or-later), a pure-Go port of
// FFmpeg's fixed-point decoder, on every platform: its output is the same
// to the sample wherever the app runs. It decodes mono and stereo AAC-LC
// and refuses HE-AAC, whose SBR it would otherwise drop. The MP4 container
// is mp4.go's.

// aacFrames is how many frames every AAC-LC packet decodes to.
const aacFrames = 1024

// aacCodec decodes the packets of an AAC track. A packet's sound overlaps
// the one before, so a seek decodes one packet before its target.
type aacCodec struct {
	d        *aacpcm.FrameDecoder
	channels int
	buf      []byte
}

// newAAC opens a decoder for a track configured by its
// AudioSpecificConfig.
func newAAC(asc []byte) (*aacCodec, error) {
	info, err := aacpcm.ParseASC(asc)
	if err != nil {
		return nil, aacError(err, info)
	}
	d, err := aacpcm.NewRawDecoder(asc)
	if err != nil {
		return nil, aacError(err, info)
	}
	return &aacCodec{d: d, channels: d.Channels()}, nil
}

// aacError names the reason go-aac refuses a stream.
func aacError(err error, info aacpcm.ASCInfo) error {
	switch {
	case errors.Is(err, aacpcm.ErrUnsupportedPS):
		return unsupported("HE-AAC v2 is not supported")
	case errors.Is(err, aacpcm.ErrUnsupportedSBR):
		return unsupported("HE-AAC is not supported")
	case errors.Is(err, aacpcm.ErrUnsupported) && info.Channels > 2:
		// Channel configurations 3 to 6 have that many channels; 7 is 7.1.
		n := info.Channels
		if n == 7 {
			n = 8
		}
		return unsupportedChannels(n)
	case errors.Is(err, aacpcm.ErrUnsupported):
		return unsupported("this kind of AAC is not supported")
	}
	return err
}

func (c *aacCodec) reset() { _ = c.d.Reset() }

func (c *aacCodec) decode(pcm []float32, packet []byte) ([]float32, error) {
	buf, n, err := c.d.DecodeFrame(c.buf[:0], packet)
	if err != nil {
		return pcm, aacError(err, aacpcm.ASCInfo{})
	}
	c.buf = buf
	for i := range n * c.channels {
		pcm = append(pcm, float32(int16(binary.LittleEndian.Uint16(buf[2*i:])))*0x1p-15)
	}
	return pcm, nil
}
