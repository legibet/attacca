// Package decode turns the bytes of an audio file into frames of float32
// samples. Each format has its own file; Open recognises the format by the
// file's first bytes.
//
// The input is a network stream: a decoder reads forward in playback, opens
// the file by reading its headers only, and seeks with as few reads at far
// offsets as the format allows.
package decode

import (
	"errors"
	"fmt"
	"io"
)

// Format describes the audio a Decoder gives.
type Format struct {
	Rate     int // frames per second
	Channels int // 1 or 2
	Bits     int // bits per sample of a lossless file, 0 for a lossy one
}

// A Decoder gives the audio of one file as interleaved float32 samples,
// nominally in [-1, 1]: a floating-point WAV or AIFF file, and the sound a
// Vorbis file decodes to, may go beyond it. A frame is one sample per
// channel.
type Decoder interface {
	Format() Format
	// Len is the number of frames, or -1 when the file does not say.
	Len() int64
	// Read decodes whole frames into p and returns how many frames it wrote; io.EOF after the last.
	Read(p []float32) (int, error)
	// SeekFrame makes the next Read start at exactly frame, and read there
	// what a decode from the start reads. (go vet keeps the name Seek for
	// io.Seeker's method.) One exception: AAC may fill bands with noise
	// (perceptual noise substitution) from a generator that runs through
	// the whole stream, so after a seek those bands hold other noise of the
	// same level.
	SeekFrame(frame int64) error
}

// ErrUnsupported is wrapped by the error for audio that is valid but not
// played. The error's message names the reason for the listener, such as
// "5.1 audio is not supported".
var ErrUnsupported = errors.New("unsupported audio")

type unsupportedError string

func (e unsupportedError) Error() string { return string(e) }
func (e unsupportedError) Unwrap() error { return ErrUnsupported }

func unsupported(format string, a ...any) error {
	return unsupportedError(fmt.Sprintf(format, a...))
}

// unsupportedChannels is the error for audio with more than two channels.
func unsupportedChannels(n int) error {
	switch n {
	case 6:
		return unsupported("5.1 audio is not supported")
	case 8:
		return unsupported("7.1 audio is not supported")
	}
	return unsupported("%d-channel audio is not supported", n)
}

// formats lists the formats Open knows. match is given the first headSize
// bytes of the file, zero-padded when the file is shorter; open is given the
// stream positioned at the file's first byte.
var formats = []struct {
	match func(head []byte) bool
	open  func(r io.ReadSeeker) (Decoder, error)
}{
	{isFLAC, openFLAC},
	{isWAV, openWAV},
	{isAIFF, openAIFF},
	{isMP4, openMP4},
	{isMP3, openMP3},
	{isOgg, openVorbis},
}

const headSize = 12

// maxRate bounds the sample rate, which sizes the buffers of whoever plays
// the audio. It is the largest rate FLAC can state.
const maxRate = 1<<20 - 1

// Open returns the decoder for the audio in r, which it recognises by its first bytes.
//
// An ID3v2 tag before the audio is skipped: some taggers put one in front of
// any file.
func Open(r io.ReadSeeker) (Decoder, error) {
	start, err := skipID3(r)
	if err != nil {
		return nil, err
	}
	head := make([]byte, headSize)
	if _, err := io.ReadFull(r, head); err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if _, err := r.Seek(start, io.SeekStart); err != nil {
		return nil, err
	}
	for _, f := range formats {
		if !f.match(head) {
			continue
		}
		d, err := f.open(r)
		if err == nil && d.Format().Rate > maxRate {
			return nil, unsupported("audio at %d Hz is not supported", d.Format().Rate)
		}
		return d, err
	}
	return nil, unsupported("this audio format is not supported")
}

// skipID3 positions r after an ID3v2 tag at its start, if there is one, and
// returns that offset.
func skipID3(r io.ReadSeeker) (int64, error) {
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return 0, err
	}
	var h [10]byte
	n, err := io.ReadFull(r, h[:])
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return 0, err
	}
	var start int64
	if n == len(h) && string(h[:3]) == "ID3" && (h[6]|h[7]|h[8]|h[9])&0x80 == 0 {
		// The size is synchsafe: 7 bits a byte. A footer adds 10 bytes.
		size := int64(h[6])<<21 | int64(h[7])<<14 | int64(h[8])<<7 | int64(h[9])
		start = 10 + size
		if h[5]&0x10 != 0 {
			start += 10
		}
	}
	_, err = r.Seek(start, io.SeekStart)
	return start, err
}
