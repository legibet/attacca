package app

import (
	"testing"
	"time"

	"github.com/legibet/attacca/internal/library"
)

// An album's or the queue's length is rounded to the nearest minute.
func TestLongDurationRounds(t *testing.T) {
	for _, tc := range []struct {
		d    time.Duration
		want string
	}{
		{10 * time.Second, "1 min"},
		{89 * time.Second, "1 min"},
		{90 * time.Second, "2 min"},
		{59*time.Minute + 29*time.Second, "59 min"},
		{59*time.Minute + 30*time.Second, "1 h"},
		{12*time.Hour + 45*time.Minute + 40*time.Second, "12 h 46 min"},
	} {
		if got := longDuration(tc.d); got != tc.want {
			t.Errorf("%v: %q, want %q", tc.d, got, tc.want)
		}
	}
}

// The format names the device's rate after an arrow only when the device
// plays the track at another rate.
func TestFormatLabelNamesOutputRate(t *testing.T) {
	flac := library.Format{Codec: "FLAC", SampleRate: 96000, BitDepth: 24}
	for _, tc := range []struct {
		output int
		want   string
	}{
		{0, "FLAC · 96 kHz / 24-bit"},
		{96000, "FLAC · 96 kHz / 24-bit"},
		{48000, "FLAC · 96 kHz / 24-bit → 48 kHz"},
		{44100, "FLAC · 96 kHz / 24-bit → 44.1 kHz"},
	} {
		if got := formatLabel(flac, tc.output); got != tc.want {
			t.Errorf("at %d Hz: %q, want %q", tc.output, got, tc.want)
		}
	}
}
