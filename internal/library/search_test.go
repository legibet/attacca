package library

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/legibet/attacca/internal/navidrome"
)

// searchLibrary builds a small library for search: albums named by the
// keys of works, each with tracks whose titles are "Work: Movement", or
// the work alone for a track that is a whole work.
func searchLibrary() *Library {
	type track struct{ work, title string }
	dvorak := navidrome.Participant{ID: "dv", Name: "Antonín Dvořák"}
	beethoven := navidrome.Participant{ID: "lvb", Name: "Ludwig van Beethoven"}
	specs := []struct {
		name     string
		composer navidrome.Participant
		label    string
		tracks   []track
	}{
		{"Dvořák: Symphony No. 9", dvorak, "Supraphon", []track{
			{"Symphony No. 9 in E minor", "Symphony No. 9 in E minor: I. Adagio"},
			{"Symphony No. 9 in E minor", "Symphony No. 9 in E minor: II. Largo"},
			{"Carnival Overture", "Carnival Overture"},
		}},
		{"Beethoven: Piano Concertos Nos. 3 & 4", beethoven, "Deutsche Grammophon", []track{
			{"Piano Concerto No. 4 in G major", "Piano Concerto No. 4 in G major: I. Allegro moderato"},
			{"Piano Concerto No. 4 in G major", "Piano Concerto No. 4 in G major: II. Andante con moto"},
			// A title that names the composer, which finds the track by its
			// work and movement alone.
			{"Piano Concerto No. 3 in C minor", "Beethoven: Piano Concerto No. 3 in C minor: II. Largo"},
		}},
		// Two recordings of one work on one album.
		{"Bach: Goldberg Variations, Studio & Live", navidrome.Participant{ID: "js", Name: "Johann Sebastian Bach"}, "Sony", []track{
			{"Goldberg Variations", "Goldberg Variations: Aria"},
			{"Goldberg Variations", "Goldberg Variations: Variatio 1"},
			{"Symphony No. 9 in E minor", "Symphony No. 9 in E minor: I. Adagio"}, // a placeholder between them
			{"Goldberg Variations", "Goldberg Variations: Aria"},
		}},
		{"珍藏梁祝：小提琴协奏曲", navidrome.Participant{ID: "hc", Name: "何占豪"}, "中国唱片", []track{
			{"梁山伯与祝英台", "梁山伯与祝英台"},
		}},
		{"Symphonies", dvorak, "Supraphon", []track{{"Symphony No. 8", "Symphony No. 8: I. Allegro"}}},
	}
	var albums []navidrome.Album
	var songs []navidrome.Song
	for i, s := range specs {
		id := fmt.Sprintf("al%d", i)
		albums = append(albums, navidrome.Album{
			ID: id, Name: s.name,
			Participants: navidrome.Participants{"albumartist": {s.composer}, "composer": {s.composer}},
			Tags:         navidrome.Tags{"recordlabel": {s.label}},
		})
		for j, tr := range s.tracks {
			songs = append(songs, navidrome.Song{
				ID: fmt.Sprintf("%s-%d", id, j), AlbumID: id, Title: tr.title, TrackNumber: j + 1,
				Tags:         navidrome.Tags{"work": {tr.work}},
				Participants: navidrome.Participants{"composer": {s.composer}},
			})
		}
	}
	artists := []navidrome.Artist{
		{ID: "lvb", Name: "Ludwig van Beethoven", SortArtistName: "Beethoven, Ludwig van"},
		{ID: "dv", Name: "Antonín Dvořák", SortArtistName: "Dvořák, Antonín"},
	}
	return New(albums, songs, artists)
}

// describe names results as "kind:name", the name of a work or a track
// followed by "@" and its album's ID.
func describe(rs []SearchResult) []string {
	kinds := [...]string{SearchComposer: "composer", SearchPerformer: "performer", SearchAlbum: "album",
		SearchWork: "work", SearchLabel: "label", SearchTrack: "track"}
	var out []string
	for _, r := range rs {
		var s string
		switch r.Kind {
		case SearchAlbum:
			s = r.Album.Name
		case SearchWork:
			s = r.Group.Work + "@" + r.Album.ID
		case SearchTrack:
			s = r.Track.Title + "@" + r.Album.ID
		default:
			s = r.Facet.Name
		}
		out = append(out, kinds[r.Kind]+":"+s)
	}
	return out
}

func TestSearch(t *testing.T) {
	l := searchLibrary()
	for _, tc := range []struct {
		query string
		want  []string
	}{
		// Case and accents are ignored; a person also matches by sort name,
		// which ranks the name first.
		{"DVORAK", []string{"composer:Antonín Dvořák", "performer:Antonín Dvořák", "album:Dvořák: Symphony No. 9"}},
		{"beeth", []string{"composer:Ludwig van Beethoven", "performer:Ludwig van Beethoven", "album:Beethoven: Piano Concertos Nos. 3 & 4"}},
		// Every word must start a word of the name, in any order.
		{"4 con", []string{
			"album:Beethoven: Piano Concertos Nos. 3 & 4",
			"work:Piano Concerto No. 4 in G major@al1",
		}},
		{"certo", nil},
		// A track whose work matches is left to the work; one whose title
		// alone matches is listed.
		{"largo", []string{
			"track:Symphony No. 9 in E minor: II. Largo@al0",
			"track:Beethoven: Piano Concerto No. 3 in C minor: II. Largo@al1",
		}},
		// A work appears once per album that holds it, and a name that
		// starts with the query comes first, the shorter first.
		{"sym", []string{
			"album:Symphonies",
			"album:Dvořák: Symphony No. 9",
			"work:Symphony No. 8@al4",
			"work:Symphony No. 9 in E minor@al2", // albums in order of name
			"work:Symphony No. 9 in E minor@al0",
		}},
		{"goldberg", []string{
			"album:Bach: Goldberg Variations, Studio & Live",
			"work:Goldberg Variations@al2",
		}},
		// Chinese matches inside a word.
		{"梁祝", []string{"album:珍藏梁祝：小提琴协奏曲"}},
		{"祝英台", []string{"work:梁山伯与祝英台@al3"}},
		{"唱片", []string{"label:中国唱片"}},
		{"  ", nil},
	} {
		got := describe(l.Search(tc.query, 5))
		if !slices.Equal(got, tc.want) {
			t.Errorf("Search(%q):\n got %s\nwant %s", tc.query, strings.Join(got, "\n     "), strings.Join(tc.want, "\n     "))
		}
	}
}

func TestSearchLimitsEachKind(t *testing.T) {
	l := searchLibrary()
	got := describe(l.Search("s", 1))
	want := []string{"composer:Johann Sebastian Bach", "performer:Johann Sebastian Bach", "album:Symphonies", "work:Symphony No. 8@al4", "label:Sony"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestFoldName(t *testing.T) {
	for in, want := range map[string]string{
		"Lutosławski: Concerto for Orchestra": "lutoslawski concerto for orchestra",
		"Søndergård":                          "sondergard",
		"L'Arlésienne, Op.23":                 "l arlesienne op 23",
		"珍藏梁祝：小提琴":                            "珍藏梁祝 小提琴",
		"STRAẞE":                              "strasse",
		"Straße":                              "strasse",
		"ΣΟΦΟΣ":                               "σοφοσ",
		"σοφός":                               "σοφοσ",
	} {
		if got := foldName(in); got != want {
			t.Errorf("foldName(%q) = %q, want %q", in, got, want)
		}
	}
}

// BenchmarkSearch searches the real library copied ten times over, as a
// library of tens of thousands of tracks, for queries as they are typed.
func BenchmarkSearch(b *testing.B) {
	snap := loadReal(b)
	albums, songs := snap.srcAlbums, snap.srcSongs
	var manyAlbums []navidrome.Album
	var manySongs []navidrome.Song
	for i := range 10 {
		for _, a := range albums {
			a.ID = fmt.Sprintf("%s-%d", a.ID, i)
			manyAlbums = append(manyAlbums, a)
		}
		for _, s := range songs {
			s.ID, s.AlbumID = fmt.Sprintf("%s-%d", s.ID, i), fmt.Sprintf("%s-%d", s.AlbumID, i)
			manySongs = append(manySongs, s)
		}
	}
	l := New(manyAlbums, manySongs, nil)
	b.Run("index", func(b *testing.B) {
		for b.Loop() {
			l.search = searchIndex{}
			l.buildSearch()
		}
	})
	b.Logf("%d albums, %d tracks", len(l.Albums), len(l.tracks))
	for _, q := range []string{"b", "be", "beethoven", "beethoven sym", "goldberg", "concerto no 2", "梁祝", "xyzzy"} {
		b.Run(q, func(b *testing.B) {
			for b.Loop() {
				l.Search(q, 5)
			}
		})
	}
}

// A filter matches as Search does, each word at the start of a word of any
// of an album's names, or of a facet's name.
func TestFilter(t *testing.T) {
	l := New([]navidrome.Album{{
		ID:   "a",
		Name: "Symphony No. 9",
		Participants: navidrome.Participants{
			"albumartist": {{ID: "p", Name: "Wiener Philharmoniker"}},
			"composer":    {{ID: "c", Name: "Antonín Dvořák"}},
		},
	}, {
		ID:   "b",
		Name: "珍藏梁祝：小提琴协奏曲",
	}}, nil, nil)
	album, composer := l.Album("a"), l.Composers[0]
	for _, tt := range []struct {
		query           string
		album, composer bool
	}{
		{"", true, true},
		{"  ", true, true},
		{"dvorak", true, true},
		{"SYM 9", true, false},
		{"dvorak wiener", true, false}, // words may match different names
		{"phony", false, false},
		{"dvorak berliner", false, false},
		{"philharmoniker 9", true, false},
	} {
		f := NewFilter(tt.query)
		if got := f.MatchesAlbum(album); got != tt.album {
			t.Errorf("%q matches the album: %v, want %v", tt.query, got, tt.album)
		}
		if got := f.MatchesFacet(composer); got != tt.composer {
			t.Errorf("%q matches the composer: %v, want %v", tt.query, got, tt.composer)
		}
	}
	if !NewFilter("梁祝").MatchesAlbum(l.Album("b")) {
		t.Error("Chinese text does not match inside a word")
	}
}

// BenchmarkFilter narrows the real library copied ten times over, as the
// album grid's filter field does as it is typed in.
func BenchmarkFilter(b *testing.B) {
	snap := loadReal(b)
	var albums []*Album
	for range 10 {
		albums = append(albums, New(snap.srcAlbums, snap.srcSongs, nil).Albums...)
	}
	b.Logf("%d albums", len(albums))
	for _, q := range []string{"b", "beethoven", "beethoven sym", "梁祝", "xyzzy"} {
		b.Run(q, func(b *testing.B) {
			f := NewFilter(q)
			for b.Loop() {
				for _, a := range albums {
					f.MatchesAlbum(a)
				}
			}
		})
	}
}
