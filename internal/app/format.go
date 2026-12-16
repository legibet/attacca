package app

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/legibet/attacca/internal/library"
)

// keyText writes a shortcut of the platform's modifier and key for the
// interface: ⌘K on macOS, Ctrl+K elsewhere.
func keyText(key string) string {
	if onMac {
		return "⌘" + key
	}
	return "Ctrl+" + key
}

// clock formats d as minutes and seconds, with hours when it has them:
// "6:05", "1:02:09".
func clock(d time.Duration) string {
	s := int(d.Round(time.Second) / time.Second)
	if s >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
	}
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

// longDuration formats a length to the nearest minute, with hours when it
// has them: "59 min", "12 h 46 min". A length under half a minute is
// "1 min".
func longDuration(d time.Duration) string {
	m := int(d.Round(time.Minute) / time.Minute)
	switch {
	case m < 60:
		return fmt.Sprintf("%d min", max(m, 1))
	case m%60 == 0:
		return fmt.Sprintf("%d h", m/60)
	default:
		return fmt.Sprintf("%d h %d min", m/60, m%60)
	}
}

// formatLabel is the audio format of a track, "FLAC · 96 kHz / 24-bit", and
// when the device plays it at another rate, that rate after an arrow:
// "FLAC · 96 kHz / 24-bit → 48 kHz". output is zero until the track has
// started.
func formatLabel(f library.Format, output int) string {
	label := f.String()
	if output > 0 && f.SampleRate > 0 && output != f.SampleRate {
		label += " → " + strconv.FormatFloat(float64(output)/1000, 'f', -1, 64) + " kHz"
	}
	return label
}

// plural counts n of a noun: "1 track", "12 tracks".
func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// composersLine names up to composersShown composers, "Franz Schubert,
// Robert Schumann", and counts more.
func composersLine(cs []library.Artist) string {
	if len(cs) > composersShown {
		return plural(len(cs), "composer")
	}
	names := make([]string, len(cs))
	for i, a := range cs {
		names[i] = a.Name
	}
	return strings.Join(names, ", ")
}

// creditNames returns the names of credits.
func creditNames(credits []library.Credit) []string {
	names := make([]string, len(credits))
	for i, cr := range credits {
		names[i] = cr.Name
	}
	return names
}

// joinNames lists the first n names and counts the rest.
func joinNames(names []string, n int) string {
	s := strings.Join(names[:n], ", ")
	if more := len(names) - n; more > 0 {
		s += fmt.Sprintf(" +%d more", more)
	}
	return s
}

// unbroken joins the words of s with no-break spaces, so that a line does
// not break inside it.
func unbroken(s string) string { return strings.ReplaceAll(s, " ", "\u00a0") }

var titleBreaks = strings.NewReplacer(
	" — ", "\u00a0— ", " – ", "\u00a0– ", " - ", "\u00a0- ",
	"No. ", "No.\u00a0", "Nos. ", "Nos.\u00a0", "Op. ", "Op.\u00a0", "Hob. ", "Hob.\u00a0", "BWV ", "BWV\u00a0",
	"-flat", "-\u2060flat", "-sharp", "-\u2060sharp", " major", "\u00a0major", " minor", "\u00a0minor")

// title sets a name of music so that it breaks between lines where a reader
// expects: a spaced dash stays on the line of the word before it, so that
// no line starts with a dash; a number on the line of its "No.", "Op." or
// catalogue; and a key together, "flat" or "sharp" and "major" or "minor"
// on the line of its note.
func title(s string) string { return titleBreaks.Replace(s) }
