package app

import (
	"cmp"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/legibet/attacca/internal/library"
	"github.com/legibet/attacca/internal/navidrome"
)

// Get info shows everything the library knows of an album or a track in a
// panel over the window: fixed fields, then the participants by role, then
// every raw tag. Every value can be selected and copied.

// infoState is Get info's state: whether the panel is open, and what it
// shows, by ID, so that a new copy of the library shows its own record.
type infoState struct {
	open   *ui.Signal[bool]
	target *ui.Signal[infoTarget]
}

// infoTarget is an album, or a track.
type infoTarget struct {
	albumID, trackID string // one of them
}

// showInfo opens Get info for the album albumID, or the track trackID.
func (a *App) showInfo(albumID, trackID string) {
	a.info.target.Set(infoTarget{albumID: albumID, trackID: trackID})
	a.info.open.Set(true)
}

// showInfoShown opens Get info for the album shown, or else for the track
// playing, as Cmd+I does; Now playing shows the track. With neither, it
// does nothing.
func (a *App) showInfoShown() {
	if id, ok := strings.CutPrefix(a.nav.Peek().Path(), "/album/"); ok && !a.nowPlaying.open.Peek() {
		id, err := url.PathUnescape(id)
		if lib := a.lib.Peek(); err == nil && lib != nil && lib.Album(id) != nil {
			a.showInfo(id, "")
			return
		}
	}
	if t := a.play.track.Peek(); t != nil {
		a.showInfo("", t.ID)
	}
}

// infoRecord is the record Get info shows, as the library shown has it:
// an album, or a track and its album; album is nil while the library
// lacks it. plays is the revision of the plays it shows.
type infoRecord struct {
	album *library.Album
	track *library.Track
	plays int
}

var infoLook = s.Of(s.Background(raised), s.Radius(radiusPanel), s.BorderWidth(1), s.BorderColor(hairline), s.Overflow(s.Clip),
	s.Shadow(s.BoxShadow{Y: panelShadowY, Blur: panelShadowBlur, Spread: panelShadowSpread, Color: panelShadow}))

// infoPanel builds Get info while it is open: a header with the cover and
// the name, over the three parts, which scroll, hairlines between them,
// over a faint scrim. A new copy of the library shows its record in
// place, and one that lacks it closes the panel.
func (a *App) infoPanel() {
	c := ui.Current()
	ui.DialogBase(a.info.open, func(back, panel ui.Element) {
		rec := ui.NewMemo(func() infoRecord {
			lib := a.lib.Get()
			if lib == nil {
				return infoRecord{}
			}
			r := infoRecord{plays: a.playsRev.Get()}
			if target := a.info.target.Get(); target.trackID != "" {
				if r.track = lib.Track(target.trackID); r.track != nil {
					r.album = r.track.Album
				}
			} else {
				r.album = lib.Album(target.albumID)
			}
			return r
		})
		ui.Watch(func() bool { return rec.Get().album == nil }, func(gone, _ bool) {
			if gone {
				a.info.open.Set(false)
			}
		})
		back.Style(s.Background(scrim))
		// The panel takes the focus, rather than its close button, and
		// Space plays and pauses there as in the window.
		a.layerKeys(panel)
		panel.Label("Info").Style(infoLook,
			s.Width(func() float32 { return min(infoWidth, c.Size().Get().Width-2*infoMargin) }),
			s.MaxHeight(func() float32 { return c.Size().Get().Height - 2*infoMargin })).
			Children(func() {
				ui.DynamicOn(func() infoRecord { r := rec.Get(); r.plays = 0; return r }, func(r infoRecord) {
					if r.album != nil {
						a.infoHeader(r)
					}
				})
				ui.ScrollView().Style(s.Shrink(1), s.MinHeight(0)).Children(func() {
					ui.DynamicOn(rec.Get, func(r infoRecord) {
						if r.album != nil {
							infoBody(r)
						}
					})
				})
			})
	})
}

// infoHeader shows the album's cover beside the name: an album's name and
// artists, or a track's work, movement and album. Its text can be
// selected too.
func (a *App) infoHeader(r infoRecord) {
	al, t := r.album, r.track
	artists := creditNames(al.Credits)
	name, lines := al.Name, []string{joinNames(artists, min(len(artists), infoArtists))}
	if t != nil {
		name, lines = t.Title, []string{al.Name}
		if t.Work != "" {
			name, lines = t.Work, []string{t.Movement, al.Name}
		}
	}
	ui.Row().Style(s.NoShrink(true), s.Align(s.Start), s.Gap(space4), s.Padding(space5, space4, space5, space6)).
		Draw(rule(edgeBottom)).
		Children(func() {
			a.albumThumb(func() library.Cover { return al.Cover }, infoCoverSize).Style(s.NoShrink(true))
			ui.Column().Style(s.Grow(1), s.Shrink(1), s.MinWidth(0), s.Gap(space1)).Selectable().Children(func() {
				typeSectionTitle.text(title(name)).Style(s.TextColor(textPrimary), s.Pretty(true))
				for _, l := range lines {
					if l != "" {
						typeBody.text(l).Style(s.TextColor(textSecondary), s.Pretty(true))
					}
				}
			})
			iconButton(iconClose, iconSize, "Close").Style(s.TextColor(textSecondary), s.NoShrink(true)).
				OnClick(func() { a.info.open.Set(false) })
		})
}

// infoBody lists a record's fixed fields, its credits and its tags, the
// parts apart by hairlines, its values in one selection.
func infoBody(r infoRecord) {
	fixed, people, tags := albumFields(r.album), r.album.Participants, r.album.Tags
	if r.track != nil {
		fixed, people, tags = trackFields(r.track), r.track.Participants, r.track.Tags
	}
	parts := []struct {
		heading string
		fields  []infoField
	}{{"", fixed}, {"Credits", participantFields(people)}, {"Tags", tagFields(tags)}}
	ui.Column().Selectable().Children(func() {
		first := true
		for _, part := range parts {
			if len(part.fields) == 0 {
				continue
			}
			col := ui.Column().Style(s.Gap(space2), s.Padding(space5, space6))
			if !first {
				col.Draw(func(p *ui.Painter, r ui.Rect) {
					r.X, r.W = r.X+space6, r.W-2*space6
					rule(edgeTop)(p, r)
				})
			}
			first = false
			col.Children(func() {
				if part.heading != "" {
					typePartHeading.text(part.heading).Style(s.TextColor(textPrimary), s.MarginBottom(space1)).Unselectable()
				}
				for _, f := range part.fields {
					infoRow(f)
				}
			})
		}
	})
}

// infoField is a label and its values, a line each.
type infoField struct {
	label  string
	values []string
	// roles qualify the values, as the performers' instruments, where set.
	roles []string
}

// infoRow sets a field as the release facts are set: a quiet label, and
// its values beside it, a line each, from one edge.
func infoRow(f infoField) {
	ui.Row().Style(s.Align(s.Baseline)).Children(func() {
		typeCaption.text(f.label).Style(s.TextColor(textTertiary), s.Width(infoLabelWidth), s.NoShrink(true), s.PaddingEnd(space3)).
			Unselectable()
		ui.Column().Style(s.Grow(1), s.Shrink(1), s.MinWidth(0), s.Gap(space1/2)).Children(func() {
			for i, v := range f.values {
				if i < len(f.roles) && f.roles[i] != "" {
					// An en space sets the role a little apart.
					ui.RichText(func() {
						ui.Text(v + " ")
						ui.Text(f.roles[i]).Style(typeSecondary.look, s.TextColor(textSecondary))
					}).Style(typeBody.look, s.TextColor(textPrimary))
					continue
				}
				typeBodyTabular.text(v).Style(s.TextColor(textPrimary))
			}
		})
	})
}

// fields collects the fields that have a value, in order.
type fields []infoField

func (fs *fields) add(label string, values ...string) {
	values = slices.DeleteFunc(slices.Clone(values), func(v string) bool { return v == "" })
	if len(values) > 0 {
		*fs = append(*fs, infoField{label: label, values: values})
	}
}

// albumFields are an album's fixed fields: what the release facts show, in
// their order, with the dates in full, and its extent, size and plays.
func albumFields(al *library.Album) []infoField {
	var fs fields
	if al.RecordingDate != "" {
		fs.add("Recorded", longDate(al.RecordingDate))
	} else {
		fs.add("Recorded", al.Recorded.String())
	}
	fs.add("Released", longDate(al.ReleaseDate))
	fs.add("Original release", longDate(al.OriginalDate))
	fs.add("Label", al.Labels...)
	fs.add("Catalogue no.", al.CatalogNum)
	fs.add("Edition", al.Edition)
	fs.add("Series", al.Series...)
	genre := "Genre"
	if len(al.Genres) > 1 {
		genre = "Genres"
	}
	fs.add(genre, al.Genres...)
	fs.add("Period", al.Periods...)
	if al.DiscCount > 1 {
		fs.add("Discs", strconv.Itoa(al.DiscCount))
	}
	fs.add("Tracks", strconv.Itoa(al.TrackCount()))
	if al.Duration > 0 {
		fs.add("Length", longDuration(al.Duration))
	}
	fs.add("Format", al.FormatSummary)
	var size int64
	for _, t := range al.Tracks {
		size += t.Size
	}
	fs.add("Size", fileSize(size))
	fs.add("Added", day(al.Added))
	fs.addPlays(al.PlayCount, al.LastPlayed)
	fs.add("ID", al.ID)
	return fs
}

// trackFields are a track's fixed fields: its place in the work and on the
// album, its dates, the album's release facts, and its file.
func trackFields(t *library.Track) []infoField {
	al := t.Album
	var fs fields
	fs.add("Title", t.Title)
	fs.add("Work", t.Work)
	if t.Work != "" {
		fs.add("Movement", t.Movement)
	}
	var composers []string
	for _, cm := range t.Composers {
		composers = append(composers, cm.Name)
	}
	fs.add("Composer", composers...)
	fs.add("Album", al.Name)
	if al.DiscCount > 1 {
		fs.add("Disc", fmt.Sprintf("%d of %d", t.Disc, al.DiscCount), t.DiscSubtitle)
	}
	onDisc := 0
	for _, x := range al.Tracks {
		if x.Disc == t.Disc {
			onDisc++
		}
	}
	fs.add("Track", fmt.Sprintf("%d of %d", t.Number, onDisc))
	var recorded []string
	for _, d := range t.RecordingDates {
		recorded = append(recorded, longDate(d))
	}
	fs.add("Recorded", recorded...)
	fs.add("Released", longDate(al.ReleaseDate))
	fs.add("Label", al.Labels...)
	fs.add("Catalogue no.", al.CatalogNum)
	fs.add("Edition", al.Edition)
	fs.add("Series", al.Series...)
	fs.add("Duration", clock(t.Duration))
	f := t.Format
	fs.add("Codec", f.Codec)
	if f.SampleRate > 0 {
		fs.add("Sample rate", strconv.FormatFloat(float64(f.SampleRate)/1000, 'f', -1, 64)+" kHz")
	}
	if f.BitDepth > 0 {
		fs.add("Bit depth", strconv.Itoa(f.BitDepth)+"-bit")
	}
	if f.BitRate > 0 {
		fs.add("Bit rate", strconv.Itoa(f.BitRate)+" kbps")
	}
	fs.add("Channels", channels(f.Channels))
	fs.add("Size", fileSize(t.Size))
	fs.add("Path", t.Path)
	fs.add("Comment", t.Comment)
	fs.addPlays(t.PlayCount, t.LastPlayed)
	fs.add("ID", t.ID)
	return fs
}

func (fs *fields) addPlays(count int, last time.Time) {
	if count > 0 {
		fs.add("Plays", strconv.Itoa(count))
	}
	fs.add("Last played", day(last))
}

// participantRoles orders the roles of participants: who wrote the music,
// who performs it, then whom the tags credit for the album; other roles
// follow in order of name.
var participantRoles = []string{"composer", "lyricist", "arranger", "conductor", "performer", "artist", "albumartist"}

// participantFields lists the participants by role, each with the
// sub-role the tags give, as a performer's instrument.
func participantFields(ps navidrome.Participants) []infoField {
	roles := slices.SortedFunc(maps.Keys(ps), func(x, y string) int {
		i, j := slices.Index(participantRoles, x), slices.Index(participantRoles, y)
		if i < 0 {
			i = len(participantRoles)
		}
		if j < 0 {
			j = len(participantRoles)
		}
		return cmp.Or(cmp.Compare(i, j), cmp.Compare(x, y))
	})
	var fs []infoField
	for _, role := range roles {
		f := infoField{label: roleLabel(role)}
		for _, p := range ps[role] {
			f.values = append(f.values, p.Name)
			f.roles = append(f.roles, library.DisplayRole(p.SubRole))
		}
		if len(f.values) > 0 {
			fs = append(fs, f)
		}
	}
	return fs
}

// roleLabel names a participant role of Navidrome's in sentence case.
func roleLabel(role string) string {
	switch role {
	case "albumartist":
		return "Album artist"
	case "djmixer":
		return "DJ mixer"
	case "maincredit":
		return "Main credit"
	}
	if role == "" {
		return role
	}
	return strings.ToUpper(role[:1]) + role[1:]
}

// tagFields lists every tag as the library has it, by name.
func tagFields(tags navidrome.Tags) []infoField {
	var fs fields
	for _, name := range slices.Sorted(maps.Keys(tags)) {
		fs.add(name, tags[name]...)
	}
	return fs
}

// longDate spells out a date tagged as "1996", "1996-05" or "1996-05-12":
// "1996", "May 1996" or "12 May 1996". Other text is returned as it is.
func longDate(d string) string {
	for _, layout := range []struct{ in, out string }{
		{"2006-01-02", "2 January 2006"}, {"2006-01", "January 2006"},
	} {
		if t, err := time.Parse(layout.in, d); err == nil {
			return t.Format(layout.out)
		}
	}
	return d
}

// day formats the day of a time, "17 November 2026", or "" for none.
func day(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Local().Format("2 January 2006")
}

// fileSize formats a size in bytes as Finder does, in powers of 1000, to
// three figures: "48.2 MB", "1.12 GB".
func fileSize(n int64) string {
	if n <= 0 {
		return ""
	}
	units := []string{"bytes", "KB", "MB", "GB", "TB"}
	v, u := float64(n), 0
	for v >= 1000 && u < len(units)-1 {
		v /= 1000
		u++
	}
	if u == 0 {
		return fmt.Sprintf("%d bytes", n)
	}
	decimals := 0 // three figures
	switch {
	case v < 10:
		decimals = 2
	case v < 100:
		decimals = 1
	}
	return strconv.FormatFloat(v, 'f', decimals, 64) + " " + units[u]
}

// channels names a channel count: mono, stereo, or the count.
func channels(n int) string {
	switch {
	case n <= 0:
		return ""
	case n == 1:
		return "Mono"
	case n == 2:
		return "Stereo"
	}
	return strconv.Itoa(n) + " channels"
}
