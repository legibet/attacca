// Package library is Attacca's in-memory copy of a Navidrome library. It
// builds albums, tracks, work groups and browse facets from the native API
// entries, and keeps a copy on disk between launches.
//
// A Library does not change once built, except for the play counts and times
// that RecordPlay updates and the favorites that SetFavorite changes. It is
// safe to read from any goroutine; read those fields only on the goroutine
// that calls RecordPlay and SetFavorite.
package library

import (
	"cmp"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/text/collate"
	"golang.org/x/text/language"

	"github.com/legibet/attacca/internal/navidrome"
)

// Library is the whole library as the UI reads it.
type Library struct {
	// ServerURL and User identify where the library came from.
	ServerURL string
	User      string

	// Albums holds every album, sorted by name.
	Albums []*Album

	// Browse facets, each sorted by name. A facet whose tag no album carries
	// is empty.
	Composers  []*Facet
	Performers []*Facet
	Genres     []*Facet
	Labels     []*Facet
	Periods    []*Facet
	Series     []*Facet

	albums map[string]*Album
	tracks map[string]*Track
	search searchIndex

	// The entries the library was built from, kept for Save. srcMu
	// synchronizes play/favorite updates with Save's background snapshot.
	srcMu      sync.RWMutex
	srcAlbums  []navidrome.Album
	srcSongs   []navidrome.Song
	srcArtists []navidrome.Artist
}

// Facet is one browse entry: a person, or one value of a tag, with the
// albums it appears on.
type Facet struct {
	// ID is the participant ID for people and empty for tag values.
	ID   string
	Name string
	// SortName is what an index files the entry under: for a person, the
	// sort name the library gives (from a sort tag such as composersort),
	// and otherwise Name.
	SortName string
	// Roles lists a performer's roles across the library for display, e.g.
	// "conductor" or "piano". Empty for other facets.
	Roles []string
	// Kinds groups a performer's roles for filtering. Zero for other facets
	// and for performers whose role is unknown.
	Kinds Kind
	// Albums are the albums the entry appears on, sorted by name. The count
	// shown next to the entry is len(Albums).
	Albums []*Album

	// filterText is the name as a Filter matches it.
	filterText string
}

// Kind is a set of performer role groups, used to filter the performer list.
type Kind uint8

// Performer role groups.
const (
	Conductor Kind = 1 << iota // conductors and chorus masters
	Ensemble                   // orchestras, ensembles, choirs
	Soloist                    // everyone else with a known role
)

// Has reports whether k includes every group in g.
func (k Kind) Has(g Kind) bool { return k&g == g }

// Artist is a person or ensemble as credited on an album or track.
type Artist struct {
	ID   string
	Name string
}

// Credit is an artist with the roles the tags give them, for display: lower
// case, with roman numerals upper case, e.g. "conductor" or "violin II". A
// credit without a known role has no Roles.
type Credit struct {
	Artist
	Roles []string
}

// Album is one album with its tracks.
type Album struct {
	ID string
	// Name is the native album name, without the edition the Subsonic API
	// appends.
	Name string
	// Credits are the album artists in tagged order, with their roles.
	Credits   []Credit
	Composers []Artist

	// Dates keep the precision they are tagged with: "1996", "1996-05" or
	// "1996-05-12". Each meaning comes from its explicit tag (recordingdate,
	// releasedate, originaldate) when the library retains that tag on any
	// album or track. Only a library without the tag falls back to the
	// native API's date scalars, which Navidrome may fill from another
	// meaning. A date that is not known is empty, never borrowed from
	// another meaning.

	// ReleaseDate is the release date; ReleaseYear is its year, 0 when
	// unknown.
	ReleaseDate string
	ReleaseYear int
	// RecordingDate is the recording date when every track has the same
	// single one.
	RecordingDate string
	// Recorded spans the tracks' recording years; zero when none is known.
	Recorded     YearRange
	OriginalDate string
	// Year is the album's one unlabelled year, which its card shows and
	// the grid sorts by: the release year; without it, the year of the
	// original release; without that, the last recording year. 0 when
	// none is known. Labelled dates use the fields above instead.
	Year int

	Labels     []string
	CatalogNum string
	// Edition is the albumversion tag.
	Edition string
	// Series holds the grouping tag values.
	Series  []string
	Genres  []string
	Periods []string

	Duration time.Duration
	// DiscCount is the number of distinct disc numbers among the tracks.
	DiscCount int
	// FormatSummary describes the audio format of all tracks, e.g.
	// "FLAC · 96 kHz / 24-bit" or "FLAC · 44.1–96 kHz / 16–24-bit".
	FormatSummary string
	Cover         Cover

	Added      time.Time
	LastPlayed time.Time
	PlayCount  int
	// Starred reports that the album is a favorite, added to the favorites
	// at StarredAt.
	Starred   bool
	StarredAt time.Time

	// Tracks are in album order: disc, then track number.
	Tracks []*Track
	// Groups partition Tracks into work groups, in album order.
	Groups []*WorkGroup
	// PerWorkCredits reports that the groups' performer credits differ, so
	// each work heading should list its own performers.
	PerWorkCredits bool

	// Tags and Participants are the raw album-level values, for Get Info.
	Tags         navidrome.Tags
	Participants navidrome.Participants

	sortName string
	// filterText is the names a Filter matches: the album's, its album
	// artists' and its composers'.
	filterText string
	srcIndex   int
}

// TrackCount returns the number of tracks.
func (a *Album) TrackCount() int { return len(a.Tracks) }

// Cover describes an album's cover image.
type Cover struct {
	// ID is the cover art ID to pass to the Subsonic getCoverArt call.
	ID string
	// Hash changes when the image changes; use it in cache keys.
	Hash          string
	Width, Height int
}

// Track is one track of an album.
type Track struct {
	ID    string
	Album *Album
	// Title is the full tagged title.
	Title string
	// Work is the work tag, or "".
	Work string
	// Movement is the text of the track's row. In a group of several tracks
	// it is the movement label, e.g. "II. Adagio". In a single-track work it
	// is the secondary text shown after the work name, and empty when it
	// would only repeat the work. For a track without a work tag it is the
	// title.
	Movement     string
	Disc         int
	Number       int
	DiscSubtitle string
	Duration     time.Duration

	Composers []Artist
	// Credits are the track's performers with their roles, those the
	// album's credits name in that order, then the others.
	Credits []Credit
	// RecordingDates are the track's recording dates: several when it was
	// recorded in several sessions, none when unknown. Recorded spans their
	// years. Album describes where dates come from.
	RecordingDates []string
	Recorded       YearRange
	Format         Format

	PlayCount  int
	LastPlayed time.Time
	Path       string
	Size       int64
	Comment    string

	// Tags and Participants are the raw values, for Get Info.
	Tags         navidrome.Tags
	Participants navidrome.Participants

	srcIndex int
}

// WorkGroup is a run of consecutive tracks with the same work tag. A track
// without a work tag forms a group of its own with an empty Work, and so
// does a track that is a complete work by itself (its title is the work
// name, or "Composer: Work"), even when its neighbours share its work tag.
// A change of disc does not end a group.
type WorkGroup struct {
	Work     string
	Tracks   []*Track
	Duration time.Duration
	// Recorded spans the recording years of the tracks; zero when none is
	// known.
	Recorded YearRange
	// Credits is the union of the performer credits of all tracks, ordered
	// as a track's are.
	Credits []Credit
	// NewDisc reports that a disc divider precedes the group: its first
	// track is on a different disc from the previous track, or it is the
	// first group of a multi-disc album.
	NewDisc bool
}

// Single reports whether the group is a single track, shown as one row
// without a heading.
func (g *WorkGroup) Single() bool { return len(g.Tracks) == 1 }

// Album returns the album with the given ID, or nil.
func (l *Library) Album(id string) *Album { return l.albums[id] }

// Track returns the track with the given ID, or nil.
func (l *Library) Track(id string) *Track { return l.tracks[id] }

// RecordPlay counts a play of a track that started at the time at, in the
// track and in its album, and moves their last-played times forward to at.
// An unknown track is ignored.
func (l *Library) RecordPlay(trackID string, at time.Time) {
	t := l.tracks[trackID]
	if t == nil {
		return
	}
	t.PlayCount++
	t.LastPlayed = latest(t.LastPlayed, at)
	t.Album.PlayCount++
	t.Album.LastPlayed = latest(t.Album.LastPlayed, at)
	l.srcMu.Lock()
	l.srcSongs[t.srcIndex].PlayCount = t.PlayCount
	l.srcSongs[t.srcIndex].PlayDate = t.LastPlayed
	l.srcAlbums[t.Album.srcIndex].PlayCount = t.Album.PlayCount
	l.srcAlbums[t.Album.srcIndex].PlayDate = t.Album.LastPlayed
	l.srcMu.Unlock()
}

// HasPlay reports whether the library counts a play of a track that
// started at the time at. The server sets a track's last-played time to the
// start of each play it counts, kept to the second at least, so a play that
// started no later than that has been counted. An unknown track has none.
func (l *Library) HasPlay(trackID string, at time.Time) bool {
	t := l.tracks[trackID]
	return t != nil && !t.LastPlayed.Before(at.Truncate(time.Second))
}

// SetFavorite adds an album to the favorites, as added at the time at, or
// removes it from them. An album already a favorite keeps the time it was
// added. An unknown album is ignored.
func (l *Library) SetFavorite(albumID string, on bool, at time.Time) {
	a := l.albums[albumID]
	switch {
	case a == nil || a.Starred == on:
		return
	case on:
		a.Starred, a.StarredAt = true, at
	default:
		a.Starred, a.StarredAt = false, time.Time{}
	}
	l.srcMu.Lock()
	l.srcAlbums[a.srcIndex].Starred = a.Starred
	l.srcAlbums[a.srcIndex].StarredAt = a.StarredAt
	l.srcMu.Unlock()
}

// Favorites returns the favorite albums, the most recently added first.
func (l *Library) Favorites() []*Album {
	var out []*Album
	for _, a := range l.Albums {
		if a.Starred {
			out = append(out, a)
		}
	}
	slices.SortStableFunc(out, func(x, y *Album) int { return y.StarredAt.Compare(x.StarredAt) })
	return out
}

func latest(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// New builds a library from native API entries. Songs whose album is not
// among albums are ignored. Artists give people their sort names, joined
// by ID; a person missing from artists is sorted by name.
func New(albums []navidrome.Album, songs []navidrome.Song, artists []navidrome.Artist) *Library {
	srcAlbums := slices.Clone(albums)
	srcSongs := slices.Clone(songs)
	l := &Library{
		albums:     make(map[string]*Album, len(srcAlbums)),
		tracks:     make(map[string]*Track, len(srcSongs)),
		srcAlbums:  srcAlbums,
		srcSongs:   srcSongs,
		srcArtists: artists,
	}
	dt := retainedDateTags(srcAlbums, srcSongs)
	for i := range srcAlbums {
		a := newAlbum(&srcAlbums[i], dt)
		a.srcIndex = i
		l.albums[a.ID] = a
		l.Albums = append(l.Albums, a)
	}
	for i := range srcSongs {
		s := &srcSongs[i]
		a := l.albums[s.AlbumID]
		if a == nil {
			continue
		}
		t := newTrack(s, a, dt)
		t.srcIndex = i
		l.tracks[t.ID] = t
		a.Tracks = append(a.Tracks, t)
	}
	for _, a := range l.Albums {
		a.finish(dt)
	}
	SortByName(l.Albums)
	l.buildFacets(artists)
	l.buildSearch()
	return l
}

// dateTags records which explicit date tags a library retains.
type dateTags struct{ recording, release, original bool }

// retainedDateTags reports, per date tag, whether any album or track
// carries it.
func retainedDateTags(albums []navidrome.Album, songs []navidrome.Song) dateTags {
	var dt dateTags
	check := func(t navidrome.Tags) {
		dt.recording = dt.recording || len(t["recordingdate"]) > 0
		dt.release = dt.release || len(t["releasedate"]) > 0
		dt.original = dt.original || len(t["originaldate"]) > 0
	}
	for i := range albums {
		check(albums[i].Tags)
	}
	for i := range songs {
		check(songs[i].Tags)
	}
	return dt
}

func newAlbum(src *navidrome.Album, dt dateTags) *Album {
	a := &Album{
		ID:           src.ID,
		Name:         src.Name,
		Credits:      credits(src.Participants["albumartist"], src.Participants),
		Composers:    artists(src.Participants["composer"]),
		ReleaseDate:  src.ReleaseDate,
		OriginalDate: src.OriginalDate,
		Labels:       src.Tags["recordlabel"],
		CatalogNum:   src.CatalogNum,
		Edition:      strings.Join(src.Tags["albumversion"], "; "),
		Series:       src.Tags["grouping"],
		Cover: Cover{
			ID:     "al-" + src.ID,
			Hash:   src.ImageHash,
			Width:  src.ImageWidth,
			Height: src.ImageHeight,
		},
		Added:        src.CreatedAt,
		LastPlayed:   src.PlayDate,
		PlayCount:    src.PlayCount,
		Starred:      src.Starred,
		StarredAt:    src.StarredAt,
		Tags:         src.Tags,
		Participants: src.Participants,
		sortName:     cmp.Or(src.OrderAlbumName, strings.ToLower(src.Name)),
	}
	for _, g := range src.Genres {
		a.Genres = append(a.Genres, g.Name)
	}
	if dt.release {
		a.ReleaseDate = src.Tags.First("releasedate")
	}
	a.ReleaseYear = year(a.ReleaseDate)
	if dt.original {
		a.OriginalDate = src.Tags.First("originaldate")
	}
	if !dt.recording { // otherwise derived from the tracks in finish
		a.RecordingDate = src.Date
		a.Recorded = yearRange(src.MinYear, src.MaxYear)
	}
	names := []string{a.Name}
	for _, c := range a.Credits {
		names = append(names, c.Name)
	}
	for _, c := range a.Composers {
		names = append(names, c.Name)
	}
	a.filterText = foldName(strings.Join(names, " "))
	return a
}

func newTrack(src *navidrome.Song, a *Album, dt dateTags) *Track {
	t := &Track{
		ID:           src.ID,
		Album:        a,
		Title:        src.Title,
		Work:         src.Tags.First("work"),
		Disc:         src.DiscNumber,
		Number:       src.TrackNumber,
		DiscSubtitle: src.DiscSubtitle,
		Duration:     seconds(src.Duration),
		Composers:    artists(src.Participants["composer"]),
		Credits:      performerCredits(src.Participants),
		Format: Format{
			Codec:      strings.ToUpper(src.Suffix),
			SampleRate: src.SampleRate,
			BitDepth:   src.BitDepth,
			Channels:   src.Channels,
			BitRate:    src.BitRate,
		},
		PlayCount:    src.PlayCount,
		LastPlayed:   src.PlayDate,
		Path:         src.Path,
		Size:         src.Size,
		Comment:      src.Comment,
		Tags:         src.Tags,
		Participants: src.Participants,
	}
	orderLikeAlbum(t.Credits, a.Credits)
	if dt.recording {
		for _, d := range src.Tags["recordingdate"] {
			if d != "" {
				t.RecordingDates = append(t.RecordingDates, d)
			}
		}
	} else if src.Date != "" {
		t.RecordingDates = []string{src.Date}
	}
	for _, d := range t.RecordingDates {
		t.Recorded = t.Recorded.add(year(d))
	}
	return t
}

// finish orders the tracks and derives everything that depends on them.
func (a *Album) finish(dt dateTags) {
	slices.SortStableFunc(a.Tracks, func(x, y *Track) int {
		return cmp.Or(cmp.Compare(x.Disc, y.Disc), cmp.Compare(x.Number, y.Number), cmp.Compare(x.Path, y.Path))
	})
	formats := make([]Format, 0, len(a.Tracks))
	discs := map[int]bool{}
	for _, t := range a.Tracks {
		a.Duration += t.Duration
		discs[t.Disc] = true
		formats = append(formats, t.Format)
		for _, p := range t.Tags["period"] {
			if !slices.Contains(a.Periods, p) {
				a.Periods = append(a.Periods, p)
			}
		}
	}
	if dt.recording {
		same := len(a.Tracks) > 0
		for _, t := range a.Tracks {
			a.Recorded = a.Recorded.add(t.Recorded.From).add(t.Recorded.To)
			same = same && len(t.RecordingDates) == 1 && t.RecordingDates[0] == a.Tracks[0].RecordingDates[0]
		}
		if same {
			a.RecordingDate = a.Tracks[0].RecordingDates[0]
		}
	}
	a.Year = cmp.Or(a.ReleaseYear, year(a.OriginalDate), a.Recorded.To)
	a.DiscCount = len(discs)
	a.FormatSummary = summarizeFormats(formats)
	a.Groups = groupWorks(a.Tracks)
	for _, g := range a.Groups {
		orderLikeAlbum(g.Credits, a.Credits)
	}
	a.PerWorkCredits = creditsDiffer(a.Groups)
}

func (l *Library) buildFacets(artists []navidrome.Artist) {
	sortNames := make(map[string]string, len(artists))
	for _, a := range artists {
		if a.SortArtistName != "" {
			sortNames[a.ID] = a.SortArtistName
		}
	}
	composers, performers := facetSet{}, facetSet{}
	genres, labels, periods, series := facetSet{}, facetSet{}, facetSet{}, facetSet{}
	for _, a := range l.Albums {
		for _, c := range a.Composers {
			composers.add(c.ID, c.Name, a)
		}
		p := a.Participants
		for _, role := range []string{"albumartist", "artist", "conductor", "performer"} {
			for _, x := range p[role] {
				f := performers.add(x.ID, x.Name, a)
				var display string
				switch role {
				case "conductor":
					display = "conductor"
					f.Kinds |= Conductor
				case "performer":
					display = DisplayRole(x.SubRole)
					f.Kinds |= performerKind(x.SubRole)
				}
				if display != "" && !slices.Contains(f.Roles, display) {
					f.Roles = append(f.Roles, display)
				}
			}
		}
		for _, v := range a.Genres {
			genres.add("", v, a)
		}
		for _, v := range a.Labels {
			labels.add("", v, a)
		}
		for _, v := range a.Periods {
			periods.add("", v, a)
		}
		for _, v := range a.Series {
			series.add("", v, a)
		}
	}
	for _, s := range []facetSet{composers, performers} {
		for _, f := range s {
			f.SortName = cmp.Or(sortNames[f.ID], f.Name)
		}
	}
	l.Composers = composers.sorted()
	l.Performers = performers.sorted()
	l.Genres = genres.sorted()
	l.Labels = labels.sorted()
	l.Periods = periods.sorted()
	l.Series = series.sorted()
}

// facetSet collects facet entries keyed by participant ID or tag value.
type facetSet map[string]*Facet

// add records that the entry appears on album a, which must be added in
// name order, and returns the entry.
func (s facetSet) add(id, name string, a *Album) *Facet {
	key := cmp.Or(id, name)
	f := s[key]
	if f == nil {
		f = &Facet{ID: id, Name: name, SortName: name, filterText: foldName(name)}
		s[key] = f
	}
	if n := len(f.Albums); n == 0 || f.Albums[n-1] != a {
		f.Albums = append(f.Albums, a)
	}
	return f
}

// sorted returns the entries in the order of an index: by sort name as
// people read it, accents and case ranking after the letters, so that
// "César" comes before "Claude".
func (s facetSet) sorted() []*Facet {
	out := make([]*Facet, 0, len(s))
	for _, f := range s {
		out = append(out, f)
	}
	col := collate.New(language.Und)
	slices.SortFunc(out, func(x, y *Facet) int {
		return cmp.Or(col.CompareString(x.SortName, y.SortName), col.CompareString(x.Name, y.Name),
			cmp.Compare(x.SortName, y.SortName), cmp.Compare(x.Name, y.Name), cmp.Compare(x.ID, y.ID))
	})
	return out
}

func seconds(s float64) time.Duration {
	return (time.Duration(s*1000+0.5) * time.Millisecond)
}
