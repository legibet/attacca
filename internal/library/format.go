package library

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Format is a track's audio format.
type Format struct {
	// Codec is the upper-case file suffix, e.g. "FLAC".
	Codec      string
	SampleRate int // Hz
	BitDepth   int
	Channels   int
	BitRate    int // kbit/s
}

// String formats the codec and resolution, e.g. "FLAC · 96 kHz / 24-bit".
// A format without a bit depth, such as MP3, shows its bitrate instead:
// "MP3 · 44.1 kHz · 320 kbps".
func (f Format) String() string {
	parts := []string{f.Codec}
	if f.SampleRate > 0 {
		res := kHz(f.SampleRate) + " kHz"
		if f.BitDepth > 0 {
			res += " / " + strconv.Itoa(f.BitDepth) + "-bit"
		}
		parts = append(parts, res)
	}
	if f.BitDepth == 0 && f.BitRate > 0 {
		parts = append(parts, strconv.Itoa(f.BitRate)+" kbps")
	}
	return strings.Join(slices.DeleteFunc(parts, func(s string) bool { return s == "" }), " · ")
}

// summarizeFormats describes the formats of an album's tracks. Tracks that
// share a codec give one line with sample rate and bit depth ranges, e.g.
// "FLAC · 44.1–96 kHz / 16–24-bit"; different codecs give "Mixed formats".
func summarizeFormats(formats []Format) string {
	if len(formats) == 0 {
		return ""
	}
	first := formats[0]
	minRate, maxRate := first.SampleRate, first.SampleRate
	minDepth, maxDepth := first.BitDepth, first.BitDepth
	for _, f := range formats[1:] {
		if f.Codec != first.Codec {
			return "Mixed formats"
		}
		minRate, maxRate = min(minRate, f.SampleRate), max(maxRate, f.SampleRate)
		minDepth, maxDepth = min(minDepth, f.BitDepth), max(maxDepth, f.BitDepth)
	}
	if minRate == maxRate && minDepth == maxDepth {
		if maxDepth > 0 {
			first.BitRate = 0 // varies by track; not part of a lossless summary
		}
		return first.String()
	}
	parts := []string{first.Codec}
	if maxRate > 0 {
		res := span(kHz(minRate), kHz(maxRate)) + " kHz"
		if maxDepth > 0 {
			res += " / " + span(strconv.Itoa(minDepth), strconv.Itoa(maxDepth)) + "-bit"
		}
		parts = append(parts, res)
	}
	return strings.Join(parts, " · ")
}

func kHz(hz int) string {
	return strconv.FormatFloat(float64(hz)/1000, 'f', -1, 64)
}

func span(lo, hi string) string {
	if lo == hi {
		return lo
	}
	return lo + "–" + hi
}

// YearRange is a span of years. The zero value means unknown.
type YearRange struct {
	From, To int
}

// IsZero reports whether the range is unknown.
func (r YearRange) IsZero() bool { return r.From == 0 }

// String returns "1971", "1975–1981", or "" when unknown.
func (r YearRange) String() string {
	switch {
	case r.IsZero():
		return ""
	case r.From == r.To:
		return strconv.Itoa(r.From)
	default:
		return fmt.Sprintf("%d–%d", r.From, r.To)
	}
}

// add widens the range to include year y; 0 leaves it unchanged.
func (r YearRange) add(y int) YearRange {
	switch {
	case y == 0:
		return r
	case r.IsZero():
		return YearRange{From: y, To: y}
	}
	return YearRange{From: min(r.From, y), To: max(r.To, y)}
}

// yearRange builds a range from a minimum and maximum year, either of which
// may be 0.
func yearRange(lo, hi int) YearRange {
	switch {
	case lo == 0 && hi == 0:
		return YearRange{}
	case lo == 0:
		lo = hi
	case hi == 0:
		hi = lo
	}
	return YearRange{From: min(lo, hi), To: max(lo, hi)}
}

// year returns the year of a possibly partial ISO date, or 0.
func year(date string) int {
	if len(date) < 4 {
		return 0
	}
	y, err := strconv.Atoi(date[:4])
	if err != nil || y <= 0 {
		return 0
	}
	return y
}
