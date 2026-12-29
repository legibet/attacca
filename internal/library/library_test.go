package library

import (
	"bytes"
	"encoding/gob"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/legibet/attacca/internal/navidrome"
)

// fixture loads the hand-written albums and songs in testdata.
func fixture(t *testing.T) ([]navidrome.Album, []navidrome.Song) {
	t.Helper()
	var albums []navidrome.Album
	var songs []navidrome.Song
	for name, v := range map[string]any{"testdata/albums.json": &albums, "testdata/songs.json": &songs} {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(data, v); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	return albums, songs
}

func fixtureLibrary(t *testing.T) *Library {
	t.Helper()
	albums, songs := fixture(t)
	return New(albums, songs, nil)
}

// creditText renders credits as "Name (role, role); Name".
func creditText(cs []Credit) string {
	var parts []string
	for _, c := range cs {
		if len(c.Roles) == 0 {
			parts = append(parts, c.Name)
		} else {
			parts = append(parts, c.Name+" ("+strings.Join(c.Roles, ", ")+")")
		}
	}
	return strings.Join(parts, "; ")
}

func TestAlbumCredits(t *testing.T) {
	l := fixtureLibrary(t)
	for _, tc := range []struct{ album, want string }{
		{"recital", "Martha Argerich (piano)"},
		{"concerto", "Krystian Zimerman (piano); Herbert von Karajan (conductor); Berliner Philharmoniker (orchestra)"},
		{"box", "Leonard Bernstein (conductor)"},
		{"noworks", "Vladimir Horowitz"},
		{"quartet", "Quatuor Mosaïques; Erich Höbarth (violin I); Andrea Bischof (violin II)"},
		{"anda", "Géza Anda (conductor, piano); Camerata Academica des Mozarteums Salzburg (orchestra)"},
	} {
		if got := creditText(l.Album(tc.album).Credits); got != tc.want {
			t.Errorf("%s credits:\n got %s\nwant %s", tc.album, got, tc.want)
		}
	}
}

// layout renders an album's track list as the UI would lay it out: "|" for
// a disc divider, "[work duration]" for a group heading, "~" for a disc
// label inside a group, and each row's text.
func layout(a *Album) string {
	var b strings.Builder
	for _, g := range a.Groups {
		if g.NewDisc {
			fmt.Fprintf(&b, "| disc %d\n", g.Tracks[0].Disc)
		}
		if g.Single() {
			t := g.Tracks[0]
			switch {
			case g.Work == "":
				fmt.Fprintf(&b, "%s\n", t.Movement)
			case t.Movement == "":
				fmt.Fprintf(&b, "%s\n", g.Work)
			default:
				fmt.Fprintf(&b, "%s / %s\n", g.Work, t.Movement)
			}
			continue
		}
		fmt.Fprintf(&b, "[%s %v]\n", g.Work, g.Duration)
		for i, t := range g.Tracks {
			if i > 0 && t.Disc != g.Tracks[i-1].Disc {
				fmt.Fprintf(&b, "  ~ disc %d\n", t.Disc)
			}
			fmt.Fprintf(&b, "  %s\n", t.Movement)
		}
	}
	return b.String()
}

func TestWorkGroups(t *testing.T) {
	l := fixtureLibrary(t)
	for _, tc := range []struct{ album, want string }{
		{"recital", `
Scherzo No. 3 in C-sharp minor, Op. 39
Nocturne No. 9 in B major, Op. 32, No. 1 / Andante sostenuto
[2 Rhapsodies, Op. 79 15m0s]
  No. 1 in B minor
  No. 2 in G minor
[Piano Sonata in B minor, S. 178 3m0.75s]
  Part 1. Lento assai - Allegro energico
  Part 2. Grandioso
`},
		{"box", `
| disc 1
[Symphony No. 88 in G major 13m0s]
  I. Adagio - Allegro
  II. Largo
[Die Schöpfung, Hob. XXI:2 12m0s]
  No. 1. Part I. Einleitung: Die Vorstellung des Chaos
  ~ disc 2
  No. 2. Nun schwanden vor dem heiligen Strahle
  No. 34. Singt dem Herren alle Stimmen!
[Missa in tempore belli, Hob. XXII:9 15m30s]
  Kyrie
  Gloria
| disc 3
Symphony No. 94 in G major "Surprise" / II. Andante
`},
		{"noworks", `
| disc 1
Träumerei
Étude in D-sharp minor, Op. 8, No. 12
| disc 2
The Stars and Stripes Forever
`},
		{"butterfly", `
| disc 1
The Butterfly Lovers Violin Concerto
The Butterfly Lovers Violin Concerto
| disc 2
The Butterfly Lovers Violin Concerto
[The Butterfly Lovers Violin Concerto 8m20s]
  I. Adagio cantabile
  II. Allegro
`},
		{"noncontig", `
[Lyric Pieces, Book I, Op. 12 3m20s]
  No. 1. Arietta
  No. 2. Waltz
Lyric Pieces, Book III, Op. 43 / No. 1. Butterfly
Lyric Pieces, Book I, Op. 12 / No. 4. Elves' Dance
Lyric Pieces, Op. 71, No. 6 "Gone"
`},
	} {
		if got := layout(l.Album(tc.album)); got != strings.TrimPrefix(tc.want, "\n") {
			t.Errorf("%s:\n got:\n%s\nwant:%s", tc.album, got, tc.want)
		}
	}
}

func TestMovementLabel(t *testing.T) {
	for _, tc := range []struct {
		name, title, work, movementName string
		// want is the label in a multi-track group; wantSingle the
		// secondary text when the track is a single-track work.
		want, wantSingle string
	}{
		{"standard", "Brahms: Symphony No. 2 in D major, Op. 73: II. Adagio non troppo", "Symphony No. 2 in D major, Op. 73", "Adagio non troppo",
			"II. Adagio non troppo", "II. Adagio non troppo"},
		{"work contains a colon", "Tchaikovsky: The Nutcracker, Op. 71: Act I: No. 2. March", "The Nutcracker, Op. 71: Act I", "No. 2. March",
			"No. 2. March", "No. 2. March"},
		{"nested number inside work", "Tchaikovsky: Swan Lake, Op. 20: No. 13. Dances of the Swans (arranged for piano): No. 13d. Dance of the Four Swans",
			"Swan Lake, Op. 20: No. 13. Dances of the Swans (arranged for piano)", "No. 13d. Dance of the Four Swans",
			"No. 13d. Dance of the Four Swans", "No. 13d. Dance of the Four Swans"},
		{"movement keeps its own colon", "Mozart: Requiem in D minor, K. 626: I. Introitus: Requiem aeternam - II. Kyrie", "Requiem in D minor, K. 626", "I. Introitus: Requiem aeternam - II. Kyrie",
			"I. Introitus: Requiem aeternam - II. Kyrie", "I. Introitus: Requiem aeternam - II. Kyrie"},
		// A complete work never joins a group, so both tracks stay single.
		{"title equals composer and work", `Grieg: Lyric Pieces, Op. 71, No. 6 "Gone"`, `Lyric Pieces, Op. 71, No. 6 "Gone"`, `Lyric Pieces, Op. 71, No. 6 "Gone"`,
			"", ""},
		{"work is a prefix of another work", "Mahler: Symphony No. 10: I. Adagio", "Symphony No. 1", "Adagio",
			"Adagio", "Adagio"},
		{"title lacks the work", "Gute Nacht", "Winterreise, D. 911", "No. 1. Gute Nacht",
			"No. 1. Gute Nacht", "No. 1. Gute Nacht"},
		{"no movementname either", "Gute Nacht", "Winterreise, D. 911", "",
			"Gute Nacht", "Gute Nacht"},
		{"hyphen separator", "Vivaldi: The Four Seasons - Spring: I. Allegro", "The Four Seasons", "",
			"Spring: I. Allegro", "Spring: I. Allegro"},
		{"non-music track", "Audience: Applause", "Applause", "Applause",
			"", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			song := func(id string, track int) navidrome.Song {
				return navidrome.Song{ID: id, AlbumID: "a", DiscNumber: 1, TrackNumber: track, Title: tc.title,
					Tags: navidrome.Tags{"work": {tc.work}, "movementname": {tc.movementName}}}
			}
			l := New([]navidrome.Album{{ID: "a"}}, []navidrome.Song{song("t1", 1), song("t2", 2)}, nil)
			if got := l.Track("t1").Movement; got != tc.want {
				t.Errorf("in a group: got %q, want %q", got, tc.want)
			}
			l = New([]navidrome.Album{{ID: "a"}}, []navidrome.Song{song("t1", 1)}, nil)
			if got := l.Track("t1").Movement; got != tc.wantSingle {
				t.Errorf("single track: got %q, want %q", got, tc.wantSingle)
			}
		})
	}
}

// The performers of a work and of a track follow the order of the album's
// credits, and those the album's credits lack come after them in their own
// order.
func TestPerWorkCredits(t *testing.T) {
	l := fixtureLibrary(t)
	for _, tc := range []struct {
		album  string
		differ bool
		groups []string
	}{
		{"concerto", false, []string{
			"Krystian Zimerman (piano); Herbert von Karajan (conductor); Berliner Philharmoniker (orchestra)",
			"Krystian Zimerman (piano); Herbert von Karajan (conductor); Berliner Philharmoniker (orchestra)",
		}},
		{"box", true, []string{
			"Leonard Bernstein (conductor); New York Philharmonic (orchestra)",
			// The soprano sings only in the last track of the work.
			"Leonard Bernstein (conductor); New York Philharmonic (orchestra); Camerata Singers (choir); Abraham Kaplan (chorus master); Judith Blegen (soprano)",
			"Leonard Bernstein (conductor); New York Philharmonic (orchestra)",
			"Leonard Bernstein (conductor); New York Philharmonic (orchestra)",
		}},
		{"noworks", false, []string{"Vladimir Horowitz", "Vladimir Horowitz", "Vladimir Horowitz"}},
	} {
		a := l.Album(tc.album)
		if a.PerWorkCredits != tc.differ {
			t.Errorf("%s: PerWorkCredits = %v, want %v", tc.album, a.PerWorkCredits, tc.differ)
		}
		var got []string
		for _, g := range a.Groups {
			got = append(got, creditText(g.Credits))
		}
		if !slices.Equal(got, tc.groups) {
			t.Errorf("%s group credits:\n got %q\nwant %q", tc.album, got, tc.groups)
		}
		if got, want := creditText(a.Tracks[0].Credits), tc.groups[0]; got != want {
			t.Errorf("%s first track credits:\n got %s\nwant %s", tc.album, got, want)
		}
	}
}

func TestYears(t *testing.T) {
	l := fixtureLibrary(t)
	for _, tc := range []struct {
		album    string
		release  int
		recorded string
	}{
		{"recital", 1961, "1960"},
		{"concerto", 1982, "1981"},
		{"box", 0, "1971–1986"}, // no release date: no release year borrowed
		{"noworks", 1990, ""},   // release year from a partial date; no recording date
	} {
		a := l.Album(tc.album)
		if a.ReleaseYear != tc.release || a.Recorded.String() != tc.recorded {
			t.Errorf("%s: release %d recorded %q, want %d %q", tc.album, a.ReleaseYear, a.Recorded, tc.release, tc.recorded)
		}
	}
}

func TestFormats(t *testing.T) {
	l := fixtureLibrary(t)
	for _, tc := range []struct{ album, summary, firstTrack string }{
		{"recital", "FLAC · 44.1 kHz / 16-bit", "FLAC · 44.1 kHz / 16-bit"},
		{"concerto", "FLAC · 96 kHz / 24-bit", "FLAC · 96 kHz / 24-bit"},
		{"box", "FLAC · 44.1–96 kHz / 16–24-bit", "FLAC · 44.1 kHz / 16-bit"},
		{"noworks", "MP3 · 44.1 kHz · 320 kbps", "MP3 · 44.1 kHz · 320 kbps"},
	} {
		a := l.Album(tc.album)
		if a.FormatSummary != tc.summary || a.Tracks[0].Format.String() != tc.firstTrack {
			t.Errorf("%s: summary %q track %q, want %q %q", tc.album, a.FormatSummary, a.Tracks[0].Format, tc.summary, tc.firstTrack)
		}
	}
}

func TestFacets(t *testing.T) {
	l := fixtureLibrary(t)
	names := func(fs []*Facet) string {
		var out []string
		for _, f := range fs {
			out = append(out, fmt.Sprintf("%s:%d", f.Name, len(f.Albums)))
		}
		return strings.Join(out, ", ")
	}
	for _, tc := range []struct {
		name string
		got  []*Facet
		want string
	}{
		{"periods", l.Periods, "Classical Period:1, Romantic:1"},
		{"series", l.Series, "Bernstein Century:1, The Originals:1"},
		{"labels", l.Labels, "Astrée:1, Deutsche Grammophon:4, Sony Classical:1"},
		{"genres", l.Genres, "Classical:6, Keyboard:1"},
		{"composers", l.Composers, "Edvard Grieg:2, Franz Liszt:1, Frédéric Chopin:1, Johannes Brahms:1, Joseph Haydn:2, Robert Schumann:1, Wolfgang Amadeus Mozart:1"},
	} {
		if got := names(tc.got); got != tc.want {
			t.Errorf("%s:\n got %s\nwant %s", tc.name, got, tc.want)
		}
	}

	byKind := func(k Kind) string {
		var out []string
		for _, f := range l.Performers {
			if f.Kinds.Has(k) {
				out = append(out, f.Name)
			}
		}
		return strings.Join(out, ", ")
	}
	for _, tc := range []struct {
		kind Kind
		want string
	}{
		{Conductor, "Abraham Kaplan, Géza Anda, Herbert von Karajan, Leonard Bernstein"},
		{Ensemble, "Berliner Philharmoniker, Camerata Academica des Mozarteums Salzburg, Camerata Singers, New York Philharmonic"},
		{Soloist, "Andrea Bischof, Emil Gilels, Erich Höbarth, Géza Anda, Judith Blegen, Krystian Zimerman, Martha Argerich"},
	} {
		if got := byKind(tc.kind); got != tc.want {
			t.Errorf("performers of kind %d:\n got %s\nwant %s", tc.kind, got, tc.want)
		}
	}
	// Artists without a known role are listed, under no role group.
	for _, name := range []string{"Quatuor Mosaïques", "Vladimir Horowitz"} {
		i := slices.IndexFunc(l.Performers, func(f *Facet) bool { return f.Name == name })
		if i < 0 || l.Performers[i].Kinds != 0 {
			t.Errorf("%s: missing from performers or has a role group", name)
		}
	}
}

func TestEmptyLibrary(t *testing.T) {
	l := New(nil, nil, nil)
	if len(l.Albums)+len(l.Composers)+len(l.Performers)+len(l.Periods) != 0 || l.Album("x") != nil {
		t.Fatal("empty library is not empty")
	}
}

// An album's Year is its release year, else its original release year,
// else its last recording year.
func TestYear(t *testing.T) {
	albums := []navidrome.Album{
		{ID: "released", Tags: navidrome.Tags{"releasedate": {"1983-03"}, "originaldate": {"1960"}}},
		{ID: "reissue", Tags: navidrome.Tags{"originaldate": {"1960"}}},
		{ID: "unreleased"},
		{ID: "undated"},
	}
	recorded := func(id, album, date string) navidrome.Song {
		return navidrome.Song{ID: id, AlbumID: album, Tags: navidrome.Tags{"recordingdate": {date}}}
	}
	songs := []navidrome.Song{
		recorded("r1", "released", "1959"),
		recorded("i1", "reissue", "1958"),
		recorded("i2", "reissue", "1962"),
		recorded("u1", "unreleased", "1986-05"),
		recorded("u2", "unreleased", "1971"),
		{ID: "d1", AlbumID: "undated"},
	}
	l := New(albums, songs, nil)
	for _, tc := range []struct {
		album string
		year  int
	}{
		{"released", 1983},
		{"reissue", 1960},
		{"unreleased", 1986},
		{"undated", 0},
	} {
		if got := l.Album(tc.album).Year; got != tc.year {
			t.Errorf("%s: year %d, want %d", tc.album, got, tc.year)
		}
	}
}

func TestSortByYear(t *testing.T) {
	l := fixtureLibrary(t)
	ids := func(as []*Album) string {
		var out []string
		for _, a := range as {
			out = append(out, a.ID)
		}
		return strings.Join(out, " ")
	}
	albums := slices.Clone(l.Albums)
	// box and butterfly have no release date: they stand at their last
	// recording years.
	SortByYear(albums)
	if got, want := ids(albums), "quartet noworks box concerto butterfly noncontig anda recital"; got != want {
		t.Errorf("by year: got %s, want %s", got, want)
	}
	albums = append(albums, New([]navidrome.Album{{ID: "undated", Name: "A"}}, nil, nil).Albums...)
	SortByYear(albums)
	if got := albums[len(albums)-1].ID; got != "undated" {
		t.Errorf("by year: %s last, want the album without a year", got)
	}
	SortByRecentlyPlayed(albums)
	if got := ids(albums[:2]); got != "noworks recital" {
		t.Errorf("recently played: got %s first", got)
	}
}

func TestCacheRoundTrip(t *testing.T) {
	l := fixtureLibrary(t)
	l.ServerURL, l.User = "http://music.local:4533", "listener"
	path := t.TempDir() + "/library.cache"
	if err := l.Save(path); err != nil {
		t.Fatal(err)
	}
	if server, user, err := CacheSource(path); err != nil || server != l.ServerURL || user != l.User {
		t.Errorf("CacheSource = %q, %q, %v; want the server and user saved", server, user, err)
	}
	got, err := Load(path, "http://music.local:4533/", "listener")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Albums) != len(l.Albums) || layout(got.Album("box")) != layout(l.Album("box")) {
		t.Error("loaded library differs from the saved one")
	}
	for _, tc := range []struct{ server, user string }{
		{"http://other.local:4533", "listener"},
		{"http://music.local:4533", "someone-else"},
	} {
		if _, err := Load(path, tc.server, tc.user); !errors.Is(err, errCacheMismatch) {
			t.Errorf("Load(%s, %s): got %v, want errCacheMismatch", tc.server, tc.user, err)
		}
	}

	old := t.TempDir() + "/old.cache"
	var buf bytes.Buffer
	if err := gob.NewEncoder(&buf).Encode(cacheHeader{Version: cacheVersion - 1, ServerURL: l.ServerURL, User: l.User}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(old, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(old, l.ServerURL, l.User); !errors.Is(err, errCacheMismatch) {
		t.Errorf("old cache version: got %v, want errCacheMismatch", err)
	}
}

func TestDatesFromExplicitTags(t *testing.T) {
	tags := func(kv ...string) navidrome.Tags {
		out := navidrome.Tags{}
		for i := 0; i < len(kv); i += 2 {
			out[kv[i]] = append(out[kv[i]], kv[i+1])
		}
		return out
	}
	albums := []navidrome.Album{
		// Native scalars filled by legacy date handling: releaseDate is
		// the recording date, minYear/maxYear and date mix meanings.
		{ID: "nocturnes", ReleaseDate: "1967-02-21", OriginalDate: "1967", MinYear: 1965, MaxYear: 1967,
			Tags: tags("recordingdate", "1965", "recordingdate", "1967-02-21", "originaldate", "1967")},
		// Tracks without a recording date: native date and years fell back
		// to the release date.
		{ID: "release-only", Date: "1995", ReleaseDate: "1995", MinYear: 1995, MaxYear: 1995,
			Tags: tags("releasedate", "1995")},
		{ID: "sessions", MinYear: 1981, MaxYear: 1983, ReleaseDate: "1983-03",
			Tags: tags("recordingdate", "1981-04", "recordingdate", "1982-05", "releasedate", "1983-03")},
		{ID: "one-date", Date: "1971-08", MinYear: 1971, MaxYear: 1971,
			Tags: tags("recordingdate", "1971-08")},
	}
	songs := []navidrome.Song{
		{ID: "n1", AlbumID: "nocturnes", TrackNumber: 1, Date: "1965", Tags: tags("recordingdate", "1965")},
		// A recording date to the day, which Navidrome's date gives as a year.
		{ID: "n2", AlbumID: "nocturnes", TrackNumber: 2, Date: "1967",
			Tags: tags("recordingdate", "1967-02-21", "originaldate", "1967")},
		{ID: "r1", AlbumID: "release-only", TrackNumber: 1, Date: "1995", Tags: tags("releasedate", "1995")},
		{ID: "s1", AlbumID: "sessions", TrackNumber: 1, Date: "1981-04", Tags: tags("recordingdate", "1981-04", "recordingdate", "1982-05")},
		{ID: "s2", AlbumID: "sessions", TrackNumber: 2, Date: "1983-03", Tags: tags("releasedate", "1983-03")},
		{ID: "o1", AlbumID: "one-date", TrackNumber: 1, Date: "1971-08", Tags: tags("recordingdate", "1971-08")},
		{ID: "o2", AlbumID: "one-date", TrackNumber: 2, Date: "1971-08", Tags: tags("recordingdate", "1971-08")},
	}

	albumDates := func(a *Album) string {
		return fmt.Sprintf("release %q (%d), original %q, recorded %q, recording date %q",
			a.ReleaseDate, a.ReleaseYear, a.OriginalDate, a.Recorded, a.RecordingDate)
	}
	trackDates := func(tr *Track) string {
		return fmt.Sprintf("%q %q", tr.RecordingDates, tr.Recorded)
	}

	t.Run("library retains the tags", func(t *testing.T) {
		l := New(albums, songs, nil)
		for _, tc := range []struct{ album, want string }{
			{"nocturnes", `release "" (0), original "1967", recorded "1965–1967", recording date ""`},
			{"release-only", `release "1995" (1995), original "", recorded "", recording date ""`},
			{"sessions", `release "1983-03" (1983), original "", recorded "1981–1982", recording date ""`},
			{"one-date", `release "" (0), original "", recorded "1971", recording date "1971-08"`},
		} {
			if got := albumDates(l.Album(tc.album)); got != tc.want {
				t.Errorf("%s:\n got %s\nwant %s", tc.album, got, tc.want)
			}
		}
		for _, tc := range []struct{ track, want string }{
			{"n2", `["1967-02-21"] "1967"`},
			{"r1", `[] ""`},
			{"s1", `["1981-04" "1982-05"] "1981–1982"`},
			{"s2", `[] ""`},
		} {
			if got := trackDates(l.Track(tc.track)); got != tc.want {
				t.Errorf("%s: got %s, want %s", tc.track, got, tc.want)
			}
		}
	})

	t.Run("library without the tags", func(t *testing.T) {
		var bareAlbums []navidrome.Album
		var bareSongs []navidrome.Song
		for _, a := range albums {
			a.Tags = nil
			bareAlbums = append(bareAlbums, a)
		}
		for _, s := range songs {
			s.Tags = nil
			bareSongs = append(bareSongs, s)
		}
		l := New(bareAlbums, bareSongs, nil)
		if got, want := albumDates(l.Album("nocturnes")), `release "1967-02-21" (1967), original "1967", recorded "1965–1967", recording date ""`; got != want {
			t.Errorf("nocturnes:\n got %s\nwant %s", got, want)
		}
		if got, want := trackDates(l.Track("n2")), `["1967"] "1967"`; got != want {
			t.Errorf("n2: got %s, want %s", got, want)
		}
	})
}

// Tracks whose titles all repeat the work are still movements when their
// movementname tags name the parts.
func TestRepeatedTitlesWithMovementNames(t *testing.T) {
	var songs []navidrome.Song
	for i, mn := range []string{"Prelude", "Allemande", "Courante"} {
		songs = append(songs, navidrome.Song{
			ID: mn, AlbumID: "suites", DiscNumber: 1, TrackNumber: i + 1,
			Title: "Bach: Cello Suite No. 1 in G major, BWV 1007",
			Tags:  navidrome.Tags{"work": {"Cello Suite No. 1 in G major, BWV 1007"}, "movementname": {mn}},
		})
	}
	a := New([]navidrome.Album{{ID: "suites"}}, songs, nil).Album("suites")
	want := "[Cello Suite No. 1 in G major, BWV 1007 0s]\n  Prelude\n  Allemande\n  Courante\n"
	if got := layout(a); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

// Favorites list the most recently added first. Adding an album already a
// favorite keeps the time it was added, so that applying a change again on
// a refreshed copy that has it does not move it.
func TestFavorites(t *testing.T) {
	l := fixtureLibrary(t)
	l.SetFavorite("concerto", false, time.Time{}) // a favorite in the fixture
	ids := func() string {
		var out []string
		for _, a := range l.Favorites() {
			out = append(out, a.ID)
		}
		return strings.Join(out, " ")
	}
	t0 := time.Date(2026, 11, 17, 20, 0, 0, 0, time.UTC)
	l.SetFavorite("recital", true, t0)
	l.SetFavorite("box", true, t0.Add(time.Minute))
	l.SetFavorite("concerto", true, t0.Add(2*time.Minute))
	if got := ids(); got != "concerto box recital" {
		t.Fatalf("favorites %q, want the most recent first", got)
	}
	l.SetFavorite("recital", true, t0.Add(time.Hour))
	l.SetFavorite("box", false, t0.Add(time.Hour))
	l.SetFavorite("unknown", true, t0)
	if got := ids(); got != "concerto recital" {
		t.Errorf("favorites %q after adding one again and removing one", got)
	}
	if a := l.Album("box"); a.Starred || !a.StarredAt.IsZero() {
		t.Errorf("a removed favorite keeps %v, %v", a.Starred, a.StarredAt)
	}
}

// An index sorts names as people read them, accents ranking after letters.
func TestFacetsSortByReading(t *testing.T) {
	var albums []navidrome.Album
	for i, name := range []string{"Claude Debussy", "César Franck", "Tōru Takemitsu", "Traditional", "carl Orff"} {
		albums = append(albums, navidrome.Album{
			ID: fmt.Sprint(i), Name: "Album",
			Participants: navidrome.Participants{"composer": {{ID: fmt.Sprint("c", i), Name: name}}},
		})
	}
	var got []string
	for _, f := range New(albums, nil, nil).Composers {
		got = append(got, f.Name)
	}
	want := "carl Orff, César Franck, Claude Debussy, Tōru Takemitsu, Traditional"
	if s := strings.Join(got, ", "); s != want {
		t.Errorf("composers sort as\n%s, want\n%s", s, want)
	}
}

// People sort by the sort name the library gives them and by their name
// when it gives none, the two kinds interleaving; accents rank after
// letters in either.
func TestPeopleSortBySortName(t *testing.T) {
	people := []struct{ id, name, sort, role string }{
		{"debussy", "Claude Debussy", "", "composer"},
		{"jsb", "Johann Sebastian Bach", "Bach, Johann Sebastian", "composer"},
		{"franck", "César Franck", "Franck, César", "composer"},
		{"elgar", "Edward Elgar", "", "composer"},
		{"cpe", "Carl Philipp Emanuel Bach", "Bach, Carl Philipp Emanuel", "composer"},
		{"dvorak", "Antonín Dvořák", "Dvořák, Antonín", "composer"},
		{"boulez", "Pierre Boulez", "Boulez, Pierre", "conductor"},
		{"bohm", "Karl Böhm", "Böhm, Karl", "conductor"},
		{"vpo", "Wiener Philharmoniker", "", "performer"},
		{"bpo", "Berliner Philharmoniker", "", "performer"},
	}
	var albums []navidrome.Album
	var artists []navidrome.Artist
	for i, p := range people {
		albums = append(albums, navidrome.Album{
			ID: fmt.Sprint(i), Name: "Album",
			Participants: navidrome.Participants{p.role: {{ID: p.id, Name: p.name}}},
		})
		artists = append(artists, navidrome.Artist{ID: p.id, Name: p.name, SortArtistName: p.sort})
	}
	l := New(albums, nil, artists)
	for _, tc := range []struct {
		facets []*Facet
		want   string
	}{
		{l.Composers, "cpe jsb debussy dvorak elgar franck"},
		{l.Performers, "bpo bohm boulez vpo"},
	} {
		var got []string
		for _, f := range tc.facets {
			got = append(got, f.ID)
		}
		if s := strings.Join(got, " "); s != tc.want {
			t.Errorf("people sort as %q, want %q", s, tc.want)
		}
	}
	for _, f := range slices.Concat(l.Composers, l.Performers) {
		want := f.Name
		for _, p := range people {
			if p.id == f.ID && p.sort != "" {
				want = p.sort
			}
		}
		if f.SortName != want {
			t.Errorf("%s files under %q, want %q", f.Name, f.SortName, want)
		}
	}
}

func TestRecordPlayAndSetFavoritePersistAcrossSaveLoad(t *testing.T) {
	l := fixtureLibrary(t)
	l.ServerURL, l.User = "http://music.local:4533", "listener"
	al := l.Album("quartet")
	tr := al.Tracks[0]
	wantTrackCount := tr.PlayCount + 1
	wantAlbumCount := al.PlayCount + 1
	playAt := time.Date(2026, 12, 1, 15, 30, 0, 0, time.UTC)
	starAt := time.Date(2026, 12, 1, 15, 31, 0, 0, time.UTC)

	l.RecordPlay(tr.ID, playAt)
	l.SetFavorite(al.ID, true, starAt)

	path := t.TempDir() + "/library.cache"
	if err := l.Save(path); err != nil {
		t.Fatal(err)
	}
	reloaded, err := Load(path, l.ServerURL, l.User)
	if err != nil {
		t.Fatal(err)
	}
	gotTrack := reloaded.Track(tr.ID)
	gotAlbum := reloaded.Album(al.ID)
	if gotTrack.PlayCount != wantTrackCount || !gotTrack.LastPlayed.Equal(playAt) {
		t.Errorf("reloaded track play = (%d, %v), want (%d, %v)", gotTrack.PlayCount, gotTrack.LastPlayed, wantTrackCount, playAt)
	}
	if gotAlbum.PlayCount != wantAlbumCount || !gotAlbum.LastPlayed.Equal(playAt) {
		t.Errorf("reloaded album play = (%d, %v), want (%d, %v)", gotAlbum.PlayCount, gotAlbum.LastPlayed, wantAlbumCount, playAt)
	}
	if !gotAlbum.Starred || !gotAlbum.StarredAt.Equal(starAt) {
		t.Errorf("reloaded album favorite = (%v, %v), want (true, %v)", gotAlbum.Starred, gotAlbum.StarredAt, starAt)
	}

	l.SetFavorite(al.ID, false, time.Time{})
	if err := l.Save(path); err != nil {
		t.Fatal(err)
	}
	reloaded, err = Load(path, l.ServerURL, l.User)
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.Album(al.ID); got.Starred || !got.StarredAt.IsZero() {
		t.Errorf("reloaded unstarred album = (%v, %v), want (false, zero)", got.Starred, got.StarredAt)
	}
}
