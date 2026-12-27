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
// of the names given.
func TestFilter(t *testing.T) {
	names := []string{"Symphony No. 9", "Antonín Dvořák", "Wiener Philharmoniker"}
	for q, want := range map[string]bool{
		"":                 true,
		"  ":               true,
		"dvorak":           true,
		"SYM 9":            true,
		"dvorak wiener":    true, // words may match different names
		"phony":            false,
		"dvorak berliner":  false,
		"philharmoniker 9": true,
	} {
		if got := NewFilter(q).Matches(names...); got != want {
			t.Errorf("%q matches %v, want %v", q, got, want)
		}
	}
	if !NewFilter("梁祝").Matches("珍藏梁祝：小提琴协奏曲") {
		t.Error("Chinese text does not match inside a word")
	}
}

// MatchesAlbum and MatchesFacet match identically to Matches for pre-folded
// structs from New (including all six facet slices) and for structs created
// outside New, including zero-value structs.
func TestFilterMatchesAlbumAndFacet(t *testing.T) {
	albums := []navidrome.Album{
		{
			ID:   "a1",
			Name: "Dvořák: Symphony No. 9",
			Participants: navidrome.Participants{
				"albumartist": {
					{ID: "p1", Name: "Wiener Philharmoniker"},
					{ID: "p2", Name: "Karl Böhm"},
				},
				"composer": {
					{ID: "c1", Name: "Antonín Dvořák"},
				},
			},
			Genres: []navidrome.Genre{{Name: "Symphony"}},
			Tags: navidrome.Tags{
				"recordlabel": {"Deutsche Grammophon"},
				"grouping":    {"The Originals"},
			},
		},
		{
			ID:   "a2",
			Name: "Lutosławski: Concerto for Orchestra & Œdipe",
			Participants: navidrome.Participants{
				"albumartist": {{ID: "p3", Name: "Thomas Søndergård"}},
				"composer":    {{ID: "c2", Name: "Witold Lutosławski"}},
			},
			Genres: []navidrome.Genre{{Name: "Orchestral"}},
			Tags: navidrome.Tags{
				"recordlabel": {"Chandos"},
				"grouping":    {"Straße Edition"},
			},
		},
		{
			ID:   "a3",
			Name: "珍藏梁祝：小提琴协奏曲",
			Participants: navidrome.Participants{
				"albumartist": {{ID: "p4", Name: "吕思清"}},
				"composer":    {{ID: "c3", Name: "何占豪"}},
			},
			Genres: []navidrome.Genre{{Name: "协奏曲"}},
			Tags: navidrome.Tags{
				"recordlabel": {"中国唱片"},
				"grouping":    {"名家名曲"},
			},
		},
		{
			ID:   "a4",
			Name: "---",
			Tags: navidrome.Tags{
				"recordlabel": {"..."},
			},
		},
	}
	songs := []navidrome.Song{
		{ID: "s1", AlbumID: "a1", Title: "I. Adagio", Tags: navidrome.Tags{"period": {"Romantic"}}},
		{ID: "s2", AlbumID: "a2", Title: "I. Intrada", Tags: navidrome.Tags{"period": {"20th Century"}}},
		{ID: "s3", AlbumID: "a3", Title: "梁祝", Tags: navidrome.Tags{"period": {"现代"}}},
		{ID: "s4", AlbumID: "a4", Title: "Track 1"},
	}
	l := New(albums, songs, nil)

	for _, a := range l.Albums {
		if !a.filterFolded {
			t.Errorf("album %q: filterFolded is false after New", a.Name)
		}
	}
	allFacets := [][]*Facet{l.Composers, l.Performers, l.Genres, l.Labels, l.Periods, l.Series}
	for i, fs := range allFacets {
		if len(fs) == 0 {
			t.Fatalf("facet slice %d is empty in test library", i)
		}
		for _, fa := range fs {
			if !fa.filterFolded {
				t.Errorf("facet %q: filterFolded is false after New", fa.Name)
			}
		}
	}

	queries := []string{
		"", "  ",
		"dvorak", "DVORAK", "antonin", "bohm wiener", "sym 9 dvorak bohm",
		"lutoslawski", "sondergard", "oedipe", "strasse", "STRAẞE",
		"梁祝", "协奏", "何占豪", "中国", "唱片",
		"romantic", "20th", "originals", "chandos", "symphony",
		"phony", "berliner", "xyzzy",
	}

	albumNames := func(a *Album) []string {
		names := make([]string, 0, 1+len(a.Credits)+len(a.Composers))
		names = append(names, a.Name)
		for _, c := range a.Credits {
			names = append(names, c.Name)
		}
		for _, c := range a.Composers {
			names = append(names, c.Name)
		}
		return names
	}

	for _, q := range queries {
		f := NewFilter(q)
		for _, a := range l.Albums {
			want := f.Matches(albumNames(a)...)
			if got := f.MatchesAlbum(a); got != want {
				t.Errorf("MatchesAlbum(%q, %q) = %v, want %v", q, a.Name, got, want)
			}
		}
		for _, fs := range allFacets {
			for _, fa := range fs {
				want := f.Matches(fa.Name)
				if got := f.MatchesFacet(fa); got != want {
					t.Errorf("MatchesFacet(%q, %q) = %v, want %v", q, fa.Name, got, want)
				}
			}
		}
	}

	// Uninitialized structs created outside New fall back to on-demand folding.
	uninitAlbums := []*Album{
		{},
		{
			Name:      "Dvořák: Symphony No. 9",
			Credits:   []Credit{{Artist: Artist{Name: "Karl Böhm"}}},
			Composers: []Artist{{Name: "Antonín Dvořák"}},
		},
		{Name: "珍藏梁祝：小提琴协奏曲"},
	}
	uninitFacets := []*Facet{
		{},
		{Name: "Thomas Søndergård"},
		{Name: "中国唱片"},
	}
	for _, q := range queries {
		f := NewFilter(q)
		for _, a := range uninitAlbums {
			want := f.Matches(albumNames(a)...)
			if got := f.MatchesAlbum(a); got != want {
				t.Errorf("uninit MatchesAlbum(%q, %q) = %v, want %v", q, a.Name, got, want)
			}
			if a.filterFolded {
				t.Errorf("uninit MatchesAlbum mutated filterFolded on %q", a.Name)
			}
		}
		for _, fa := range uninitFacets {
			want := f.Matches(fa.Name)
			if got := f.MatchesFacet(fa); got != want {
				t.Errorf("uninit MatchesFacet(%q, %q) = %v, want %v", q, fa.Name, got, want)
			}
			if fa.filterFolded {
				t.Errorf("uninit MatchesFacet mutated filterFolded on %q", fa.Name)
			}
		}
		if got, want := f.MatchesAlbum(nil), f.Empty(); got != want {
			t.Errorf("MatchesAlbum(%q, nil) = %v, want %v", q, got, want)
		}
		if got, want := f.MatchesFacet(nil), f.Empty(); got != want {
			t.Errorf("MatchesFacet(%q, nil) = %v, want %v", q, got, want)
		}
	}
}

func TestFilterZeroAllocs(t *testing.T) {
	l := searchLibrary()
	f := NewFilter("dvorak sym")
	if allocs := testing.AllocsPerRun(100, func() {
		for _, a := range l.Albums {
			_ = f.MatchesAlbum(a)
		}
	}); allocs != 0 {
		t.Errorf("MatchesAlbum allocated %.0f times per run, want 0", allocs)
	}
	if allocs := testing.AllocsPerRun(100, func() {
		for _, fa := range l.Composers {
			_ = f.MatchesFacet(fa)
		}
	}); allocs != 0 {
		t.Errorf("MatchesFacet allocated %.0f times per run, want 0", allocs)
	}
}

// BenchmarkFilter narrows the real library copied ten times over by the
// names of each album, as the album grid's filter field does as it is
// typed in.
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
					_ = f.MatchesAlbum(a)
				}
			}
		})
	}
}

// BenchmarkFilterFolding compares on-demand folding (Matches) against
// pre-folded keys (MatchesAlbum / MatchesFacet) across 5,000 albums and
// 5,000 facets.
func BenchmarkFilterFolding(b *testing.B) {
	const count = 5000
	composers := []string{"Antonín Dvořák", "Ludwig van Beethoven", "Witold Lutosławski", "César Franck", "何占豪"}
	performers := []string{"Wiener Philharmoniker", "Karl Böhm", "Thomas Søndergård", "Berliner Philharmoniker", "吕思清"}
	titles := []string{"Symphony No. 9 in E minor", "Piano Concertos Nos. 3 & 4", "Concerto for Orchestra", "L'Arlésienne, Op. 23", "珍藏梁祝：小提琴协奏曲"}

	rawAlbums := make([]navidrome.Album, count)
	for i := range count {
		cName := composers[i%len(composers)]
		pName := performers[i%len(performers)]
		tName := titles[i%len(titles)]
		rawAlbums[i] = navidrome.Album{
			ID:   fmt.Sprintf("al-%d", i),
			Name: fmt.Sprintf("%s (%d)", tName, i),
			Participants: navidrome.Participants{
				"albumartist": {{ID: fmt.Sprintf("p-%d", i), Name: fmt.Sprintf("%s %d", pName, i)}},
				"composer":    {{ID: fmt.Sprintf("c-%d", i%len(composers)), Name: cName}},
			},
		}
	}
	l := New(rawAlbums, nil, nil)
	albums := l.Albums
	facets := l.Performers

	f := NewFilter("dvorak sym")
	b.Run("Albums5000/Matches", func(b *testing.B) {
		for b.Loop() {
			for _, a := range albums {
				names := make([]string, 0, 1+len(a.Credits)+len(a.Composers))
				names = append(names, a.Name)
				for _, c := range a.Credits {
					names = append(names, c.Name)
				}
				for _, c := range a.Composers {
					names = append(names, c.Name)
				}
				_ = f.Matches(names...)
			}
		}
	})
	b.Run("Albums5000/MatchesAlbum", func(b *testing.B) {
		for b.Loop() {
			for _, a := range albums {
				_ = f.MatchesAlbum(a)
			}
		}
	})
	ff := NewFilter("sondergard")
	b.Run("Facets5000/Matches", func(b *testing.B) {
		for b.Loop() {
			for _, fa := range facets {
				_ = ff.Matches(fa.Name)
			}
		}
	})
	b.Run("Facets5000/MatchesFacet", func(b *testing.B) {
		for b.Loop() {
			for _, fa := range facets {
				_ = ff.MatchesFacet(fa)
			}
		}
	})
}
