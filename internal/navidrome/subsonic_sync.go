package navidrome

import (
	"cmp"
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// subsonicAlbumPageSize is the number of albums requested per
	// /rest/getAlbumList2 page.
	subsonicAlbumPageSize = 500
	// subsonicAlbumWorkers caps concurrent /rest/getAlbum requests during
	// OpenSubsonic library sync so large libraries do not overwhelm the server.
	subsonicAlbumWorkers = 8
)

// SubsonicLibrary downloads albums, songs, and artists using OpenSubsonic
// endpoints (/rest/getAlbumList2, /rest/getAlbum, and /rest/getArtists).
// It fetches each album detail once with bounded concurrency and runs the
// artist fetch in parallel.
func (c *Client) SubsonicLibrary(ctx context.Context) ([]Album, []Song, []Artist, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		failure error
		albums  []Album
		songs   []Song
		artists []Artist
	)
	fail := func(err error) {
		mu.Lock()
		defer mu.Unlock()
		if failure == nil {
			failure = err
			cancel()
		}
	}
	wg.Go(func() {
		var err error
		if albums, songs, err = c.subsonicAlbumsAndSongs(ctx); err != nil {
			fail(err)
		}
	})
	wg.Go(func() {
		var err error
		if artists, err = c.subsonicArtists(ctx); err != nil {
			fail(err)
		}
	})
	wg.Wait()
	if failure != nil {
		return nil, nil, nil, failure
	}
	return albums, songs, artists, nil
}

// subsonicAlbums fetches all album summaries via paginated /rest/getAlbumList2.
func (c *Client) subsonicAlbums(ctx context.Context) ([]Album, error) {
	stubs, err := c.subsonicAlbumStubs(ctx)
	if err != nil {
		return nil, err
	}
	albums := make([]Album, len(stubs))
	for i, st := range stubs {
		albums[i] = mapSubsonicAlbum(st, nil)
	}
	return albums, nil
}

// subsonicAlbumStubs pages through /rest/getAlbumList2 until a short or empty
// page ends the list.
func (c *Client) subsonicAlbumStubs(ctx context.Context) ([]subsonicAlbum, error) {
	var all []subsonicAlbum
	for offset := 0; ; offset += subsonicAlbumPageSize {
		var out struct {
			AlbumList2 struct {
				Album []subsonicAlbum `json:"album"`
			} `json:"albumList2"`
		}
		params := url.Values{
			"type":   {"alphabeticalByName"},
			"size":   {strconv.Itoa(subsonicAlbumPageSize)},
			"offset": {strconv.Itoa(offset)},
		}
		if err := c.callSubsonic(ctx, "getAlbumList2", params, &out); err != nil {
			return nil, err
		}
		page := out.AlbumList2.Album
		all = append(all, page...)
		if len(page) < subsonicAlbumPageSize {
			break
		}
	}
	return all, nil
}

// subsonicAlbumsAndSongs fetches all album stubs via /rest/getAlbumList2 and
// then fetches each album's full metadata and track list via /rest/getAlbum
// with bounded concurrency.
func (c *Client) subsonicAlbumsAndSongs(ctx context.Context) ([]Album, []Song, error) {
	stubs, err := c.subsonicAlbumStubs(ctx)
	if err != nil {
		return nil, nil, err
	}
	if len(stubs) == 0 {
		return nil, nil, nil
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	type albumResult struct {
		album Album
		songs []Song
	}
	results := make([]albumResult, len(stubs))

	var (
		nextIdx atomic.Int64
		mu      sync.Mutex
		failure error
		wg      sync.WaitGroup
	)
	fail := func(err error) {
		mu.Lock()
		defer mu.Unlock()
		if failure == nil {
			failure = err
			cancel()
		}
	}

	workers := min(subsonicAlbumWorkers, len(stubs))
	for range workers {
		wg.Go(func() {
			for {
				i := int(nextIdx.Add(1) - 1)
				if i >= len(stubs) || ctx.Err() != nil {
					return
				}
				var out struct {
					Album subsonicAlbum `json:"album"`
				}
				if err := c.callSubsonic(ctx, "getAlbum", url.Values{"id": {stubs[i].ID}}, &out); err != nil {
					fail(err)
					return
				}
				merged := mergeSubsonicAlbum(stubs[i], out.Album)
				songs := mapSubsonicSongs(merged)
				results[i] = albumResult{
					album: mapSubsonicAlbum(merged, songs),
					songs: songs,
				}
			}
		})
	}
	wg.Wait()
	if failure != nil {
		return nil, nil, failure
	}

	albums := make([]Album, 0, len(results))
	var songs []Song
	for _, r := range results {
		albums = append(albums, r.album)
		songs = append(songs, r.songs...)
	}
	return albums, songs, nil
}

// subsonicArtists fetches artists and their OpenSubsonic sort names via
// /rest/getArtists.
func (c *Client) subsonicArtists(ctx context.Context) ([]Artist, error) {
	var out struct {
		Artists struct {
			Index []struct {
				Artist []struct {
					ID       string `json:"id"`
					Name     string `json:"name"`
					SortName string `json:"sortName"`
				} `json:"artist"`
			} `json:"index"`
		} `json:"artists"`
	}
	if err := c.callSubsonic(ctx, "getArtists", nil, &out); err != nil {
		return nil, err
	}
	seen := make(map[string]bool)
	var artists []Artist
	for _, idx := range out.Artists.Index {
		for _, a := range idx.Artist {
			if a.ID != "" && seen[a.ID] {
				continue
			}
			if a.ID != "" {
				seen[a.ID] = true
			}
			artists = append(artists, Artist{
				ID:             a.ID,
				Name:           a.Name,
				SortArtistName: a.SortName,
			})
		}
	}
	return artists, nil
}

// OpenSubsonic JSON types for getAlbumList2 and getAlbum.

type subsonicItemDate struct {
	Year  int `json:"year"`
	Month int `json:"month"`
	Day   int `json:"day"`
}

func (d subsonicItemDate) format() string {
	switch {
	case d.Year <= 0:
		return ""
	case d.Month > 0 && d.Day > 0:
		return fmt.Sprintf("%04d-%02d-%02d", d.Year, d.Month, d.Day)
	case d.Month > 0:
		return fmt.Sprintf("%04d-%02d", d.Year, d.Month)
	default:
		return fmt.Sprintf("%04d", d.Year)
	}
}

type subsonicNameRef struct {
	Name string `json:"name"`
}

type subsonicArtistRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type subsonicContributor struct {
	Role    string            `json:"role"`
	SubRole string            `json:"subRole"`
	Artist  subsonicArtistRef `json:"artist"`
}

type subsonicDiscTitle struct {
	Disc  int    `json:"disc"`
	Title string `json:"title"`
}

type subsonicAlbum struct {
	ID                  string              `json:"id"`
	Name                string              `json:"name"`
	SortName            string              `json:"sortName"`
	Artist              string              `json:"artist"`
	ArtistID            string              `json:"artistId"`
	Artists             []subsonicArtistRef `json:"artists"`
	Year                int                 `json:"year"`
	Genre               string              `json:"genre"`
	Genres              []subsonicNameRef   `json:"genres"`
	ReleaseDate         subsonicItemDate    `json:"releaseDate"`
	OriginalReleaseDate subsonicItemDate    `json:"originalReleaseDate"`
	RecordLabels        []subsonicNameRef   `json:"recordLabels"`
	Version             string              `json:"version"`
	DiscTitles          []subsonicDiscTitle `json:"discTitles"`
	PlayCount           int                 `json:"playCount"`
	Played              string              `json:"played"`
	Starred             string              `json:"starred"`
	Created             string              `json:"created"`
	Song                []subsonicSong      `json:"song"`
}

type subsonicSong struct {
	ID           string                `json:"id"`
	Title        string                `json:"title"`
	AlbumID      string                `json:"albumId"`
	DiscNumber   int                   `json:"discNumber"`
	Track        int                   `json:"track"`
	Duration     float64               `json:"duration"`
	Year         int                   `json:"year"`
	Suffix       string                `json:"suffix"`
	SamplingRate int                   `json:"samplingRate"`
	BitDepth     int                   `json:"bitDepth"`
	BitRate      int                   `json:"bitRate"`
	ChannelCount int                   `json:"channelCount"`
	Size         int64                 `json:"size"`
	Path         string                `json:"path"`
	Comment      string                `json:"comment"`
	PlayCount    int                   `json:"playCount"`
	Played       string                `json:"played"`
	Artist       string                `json:"artist"`
	ArtistID     string                `json:"artistId"`
	Artists      []subsonicArtistRef   `json:"artists"`
	AlbumArtists []subsonicArtistRef   `json:"albumArtists"`
	Contributors []subsonicContributor `json:"contributors"`
}

// mergeSubsonicAlbum prefers detail fields from /rest/getAlbum and falls back
// to stub fields from /rest/getAlbumList2 when detail omits them.
func mergeSubsonicAlbum(stub, detail subsonicAlbum) subsonicAlbum {
	detail.ID = cmp.Or(detail.ID, stub.ID)
	detail.Name = cmp.Or(detail.Name, stub.Name)
	detail.SortName = cmp.Or(detail.SortName, stub.SortName)
	detail.Artist = cmp.Or(detail.Artist, stub.Artist)
	detail.ArtistID = cmp.Or(detail.ArtistID, stub.ArtistID)
	if len(detail.Artists) == 0 {
		detail.Artists = stub.Artists
	}
	if detail.Year == 0 {
		detail.Year = stub.Year
	}
	detail.Genre = cmp.Or(detail.Genre, stub.Genre)
	if len(detail.Genres) == 0 {
		detail.Genres = stub.Genres
	}
	if detail.ReleaseDate.Year == 0 {
		detail.ReleaseDate = stub.ReleaseDate
	}
	if detail.OriginalReleaseDate.Year == 0 {
		detail.OriginalReleaseDate = stub.OriginalReleaseDate
	}
	if len(detail.RecordLabels) == 0 {
		detail.RecordLabels = stub.RecordLabels
	}
	detail.Version = cmp.Or(detail.Version, stub.Version)
	if len(detail.DiscTitles) == 0 {
		detail.DiscTitles = stub.DiscTitles
	}
	if detail.PlayCount == 0 {
		detail.PlayCount = stub.PlayCount
	}
	detail.Played = cmp.Or(detail.Played, stub.Played)
	detail.Starred = cmp.Or(detail.Starred, stub.Starred)
	detail.Created = cmp.Or(detail.Created, stub.Created)
	return detail
}

func mapSubsonicAlbum(src subsonicAlbum, songs []Song) Album {
	al := Album{
		ID:             src.ID,
		Name:           src.Name,
		OrderAlbumName: src.SortName,
		MinYear:        src.Year,
		MaxYear:        src.Year,
		ReleaseDate:    src.ReleaseDate.format(),
		OriginalDate:   src.OriginalReleaseDate.format(),
		PlayCount:      src.PlayCount,
		PlayDate:       parseSubsonicTime(src.Played),
		Starred:        src.Starred != "",
		StarredAt:      parseSubsonicTime(src.Starred),
		CreatedAt:      parseSubsonicTime(src.Created),
	}
	if len(src.Genres) > 0 {
		al.Genres = make([]Genre, 0, len(src.Genres))
		for _, g := range src.Genres {
			if g.Name != "" {
				al.Genres = append(al.Genres, Genre{Name: g.Name})
			}
		}
	} else if src.Genre != "" {
		al.Genres = []Genre{{Name: src.Genre}}
	}

	var tags Tags
	for _, rl := range src.RecordLabels {
		if rl.Name != "" {
			if tags == nil {
				tags = Tags{}
			}
			tags["recordlabel"] = append(tags["recordlabel"], rl.Name)
		}
	}
	if src.Version != "" {
		if tags == nil {
			tags = Tags{}
		}
		tags["albumversion"] = []string{src.Version}
	}
	al.Tags = tags

	var participants Participants
	addParticipant := func(role string, p Participant) {
		if p.Name == "" {
			return
		}
		if participants == nil {
			participants = Participants{}
		}
		for _, existing := range participants[role] {
			if existing.ID == p.ID && existing.Name == p.Name && existing.SubRole == p.SubRole {
				return
			}
		}
		participants[role] = append(participants[role], p)
	}

	if len(src.Artists) > 0 {
		for _, a := range src.Artists {
			addParticipant("albumartist", Participant{ID: a.ID, Name: a.Name})
		}
	} else if src.Artist != "" {
		addParticipant("albumartist", Participant{ID: src.ArtistID, Name: src.Artist})
	}
	// Aggregate song-level contributors (composers, conductors, performers) onto
	// the album so library browse facets stay populated in OpenSubsonic mode.
	for _, song := range songs {
		for _, role := range []string{"composer", "conductor", "performer", "artist"} {
			for _, p := range song.Participants[role] {
				addParticipant(role, p)
			}
		}
	}
	al.Participants = participants
	return al
}

func mapSubsonicSongs(al subsonicAlbum) []Song {
	if len(al.Song) == 0 {
		return nil
	}
	var discTitles map[int]string
	if len(al.DiscTitles) > 0 {
		discTitles = make(map[int]string, len(al.DiscTitles))
		for _, dt := range al.DiscTitles {
			if dt.Title != "" {
				discTitles[dt.Disc] = dt.Title
			}
		}
	}
	songs := make([]Song, len(al.Song))
	for i, src := range al.Song {
		s := Song{
			ID:           src.ID,
			Title:        src.Title,
			AlbumID:      cmp.Or(src.AlbumID, al.ID),
			DiscNumber:   src.DiscNumber,
			TrackNumber:  src.Track,
			DiscSubtitle: discTitles[src.DiscNumber],
			Duration:     src.Duration,
			Suffix:       src.Suffix,
			SampleRate:   src.SamplingRate,
			BitDepth:     src.BitDepth,
			BitRate:      src.BitRate,
			Channels:     src.ChannelCount,
			Size:         src.Size,
			Path:         src.Path,
			Comment:      src.Comment,
			PlayCount:    src.PlayCount,
			PlayDate:     parseSubsonicTime(src.Played),
		}
		if src.Year > 0 {
			s.Date = strconv.Itoa(src.Year)
		}
		s.Participants = mapSongParticipants(src)
		songs[i] = s
	}
	return songs
}

func mapSongParticipants(src subsonicSong) Participants {
	var participants Participants
	add := func(role string, p Participant) {
		if role == "" || p.Name == "" {
			return
		}
		if participants == nil {
			participants = Participants{}
		}
		participants[role] = append(participants[role], p)
	}
	for _, a := range src.AlbumArtists {
		add("albumartist", Participant{ID: a.ID, Name: a.Name})
	}
	if len(src.Artists) > 0 {
		for _, a := range src.Artists {
			add("artist", Participant{ID: a.ID, Name: a.Name})
		}
	} else if src.Artist != "" {
		add("artist", Participant{ID: src.ArtistID, Name: src.Artist})
	}
	for _, c := range src.Contributors {
		role := strings.ToLower(strings.TrimSpace(c.Role))
		add(role, Participant{ID: c.Artist.ID, Name: c.Artist.Name, SubRole: c.SubRole})
	}
	return participants
}

func parseSubsonicTime(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}
	}
	return t
}
