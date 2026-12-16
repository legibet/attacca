package navidrome

import "time"

// Tags maps a tag name, such as "work" or "recordlabel", to its values.
type Tags map[string][]string

// First returns the first value of the tag, or "" when it is absent.
func (t Tags) First(name string) string {
	if v := t[name]; len(v) > 0 {
		return v[0]
	}
	return ""
}

// Participants maps a role, such as "albumartist", "composer", "conductor"
// or "performer", to the people credited with it, in tagged order.
type Participants map[string][]Participant

// Participant is one person or ensemble credited with a role.
type Participant struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// SubRole qualifies the role, e.g. "Piano" or "Orchestra" for a performer.
	SubRole string `json:"subRole,omitempty"`
}

// Genre is a genre as the native API returns it.
type Genre struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Album is an entry of the native /api/album list.
type Album struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	OrderAlbumName string `json:"orderAlbumName"`

	// Date is the recording date when all tracks share one.
	Date string `json:"date"`
	// MinYear and MaxYear span the tracks' recording years; 0 when unknown.
	MinYear      int    `json:"minYear"`
	MaxYear      int    `json:"maxYear"`
	ReleaseDate  string `json:"releaseDate"`
	OriginalDate string `json:"originalDate"`
	CatalogNum   string `json:"catalogNum"`

	Genres       []Genre      `json:"genres"`
	Tags         Tags         `json:"tags"`
	Participants Participants `json:"participants"`

	ImageHash   string `json:"imageHash"`
	ImageWidth  int    `json:"imageWidth"`
	ImageHeight int    `json:"imageHeight"`

	PlayCount int       `json:"playCount"`
	PlayDate  time.Time `json:"playDate"`
	Starred   bool      `json:"starred"`
	StarredAt time.Time `json:"starredAt"`
	CreatedAt time.Time `json:"createdAt"`
}

// Song is an entry of the native /api/song list.
type Song struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	AlbumID      string `json:"albumId"`
	DiscNumber   int    `json:"discNumber"`
	TrackNumber  int    `json:"trackNumber"`
	DiscSubtitle string `json:"discSubtitle"`
	// Duration is in seconds.
	Duration float64 `json:"duration"`

	// Date is the recording date.
	Date string `json:"date"`

	Suffix     string `json:"suffix"`
	SampleRate int    `json:"sampleRate"`
	BitDepth   int    `json:"bitDepth"`
	// BitRate is in kbit/s.
	BitRate  int    `json:"bitRate"`
	Channels int    `json:"channels"`
	Size     int64  `json:"size"`
	Path     string `json:"path"`
	Comment  string `json:"comment"`

	Tags         Tags         `json:"tags"`
	Participants Participants `json:"participants"`

	PlayCount int       `json:"playCount"`
	PlayDate  time.Time `json:"playDate"`
}

// Artist is an entry of the native /api/artist list.
type Artist struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// SortArtistName is the sort name from the sort tags, or "".
	SortArtistName string `json:"sortArtistName"`
}
