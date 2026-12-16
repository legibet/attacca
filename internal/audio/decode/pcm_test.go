package decode

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"testing"
)

// TestPCMDecodes compares each WAV and AIFF fixture with the 24-bit source
// they were made from, the first 400 frames of stereo24.flac. Containers of
// 24 bits and more hold it exactly; 16 and 8 bits are within a step of it.
func TestPCMDecodes(t *testing.T) {
	ref := mustDecodeAll(t, openBytes(t, readFixture(t, "stereo24.flac")))[:800]
	for _, c := range []struct {
		name string
		bits int
		step float64 // 0 for exact
	}{
		{"u8.wav", 8, 0x1p-7},
		{"s16.wav", 16, 0x1p-15},
		{"s24.wav", 24, 0},
		{"s24ext.wav", 24, 0},
		{"s32.wav", 32, 0},
		{"f32.wav", 32, 0},
		{"rf64.wav", 16, 0x1p-15},
		{"s8.aiff", 8, 0x1p-7},
		{"s16.aiff", 16, 0x1p-15},
		{"s24.aiff", 24, 0},
		{"sowt.aifc", 16, 0x1p-15},
		{"fl32.aifc", 32, 0},
	} {
		d := openBytes(t, readFixture(t, c.name))
		if f := d.Format(); f != (Format{8000, 2, c.bits}) || d.Len() != 400 {
			t.Errorf("%s: format %+v, Len %d", c.name, f, d.Len())
			continue
		}
		got := mustDecodeAll(t, d)
		if len(got) != len(ref) {
			t.Errorf("%s: %d samples, want %d", c.name, len(got), len(ref))
			continue
		}
		for i := range got {
			if diff := math.Abs(float64(got[i] - ref[i])); diff > c.step {
				t.Errorf("%s: sample %d is %v, want %v", c.name, i, got[i], ref[i])
				break
			}
		}
		checkSeeks(t, d, got)
	}
}

// TestPCMShortData checks that a file holding less data than its header
// states gives the frames it holds and then io.ErrUnexpectedEOF, and that a
// WAV whose data size was left unknown, as a streaming writer leaves it,
// plays to the end of the file.
func TestPCMShortData(t *testing.T) {
	for _, name := range []string{"s16.wav", "s24.aiff"} {
		data := readFixture(t, name)
		want := mustDecodeAll(t, openBytes(t, data))
		d := openBytes(t, data[:len(data)-100*6])
		got, err := decodeAll(d)
		if d.Len() != 400 || !errors.Is(err, io.ErrUnexpectedEOF) || len(got) >= len(want) || !equalSamples(got, want[:len(got)]) {
			t.Errorf("%s cut short: Len %d, %d samples, %v", name, d.Len(), len(got), err)
		}
	}

	data := readFixture(t, "s16.wav")
	want := mustDecodeAll(t, openBytes(t, data))
	for _, size := range []uint32{0, math.MaxUint32} {
		streamed := bytes.Clone(data)
		binary.LittleEndian.PutUint32(streamed[40:], size) // the data chunk's size
		d := openBytes(t, streamed)
		if got, err := decodeAll(d); d.Len() != 400 || err != nil || !equalSamples(got, want) {
			t.Errorf("data size %#x: Len %d, %d samples, %v", size, d.Len(), len(got), err)
		}
	}
}

// TestPCMRefusesNonFinite checks that a float sample that is NaN or infinite
// ends decoding with an error after the frames before it.
func TestPCMRefusesNonFinite(t *testing.T) {
	const firstFrame = 58 // after the fmt, fact and data chunk headers
	for _, bits := range []uint32{0x7FC00000, 0x7F800000, 0xFF800000} {
		data := bytes.Clone(readFixture(t, "f32.wav"))
		binary.LittleEndian.PutUint32(data[firstFrame+100*8+4:], bits) // frame 100, right
		got, err := decodeAll(openBytes(t, data))
		if err == nil || errors.Is(err, io.EOF) || len(got) != 200 {
			t.Errorf("sample %#x: %d samples, %v", bits, len(got), err)
		}
	}
}

func TestPCMRefusesUnknownSubformat(t *testing.T) {
	data := bytes.Clone(readFixture(t, "s24ext.wav"))
	data[20+30] ^= 1 // a byte of the subformat GUID after its format tag
	if _, err := Open(bytes.NewReader(data)); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("error %v, want ErrUnsupported", err)
	}
}
