package app

import (
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/legibet/attacca/internal/library"
)

// The track list reads as a typeset programme: works under serif headings
// with their movements below, single pieces as one row each, and disc
// dividers between works. Track numbers hang in a narrow gutter and the
// durations line up at the right edge.

// progKind is the kind of a row of the programme list.
type progKind uint8

const (
	progSleeve progKind = iota // the sleeve, when it stacks above the programme
	progHeader                 // the title, the credits and the actions
	progDisc                   // a disc divider
	progWork                   // the heading of a work of several tracks
	progTrack                  // a movement under its heading
	progSingle                 // a work in one track, or a track without a work
)

// progItem is a row of the programme list, holding the records it shows:
// a refresh, which brings new records, makes the rows anew in place.
type progItem struct {
	kind  progKind
	album *library.Album // of the sleeve and the header
	group *library.WorkGroup
	track int // in group.Tracks
	pos   int // the track's place in the album

	// disc labels a disc divider, or the disc change inside a work at a
	// movement, as "Disc 2"; discTitle is that disc's subtitle.
	disc, discTitle string
	// composer is shown with the work when the album has several
	// composers and it differs from the work before.
	composer string
	// rule sets a hairline between the work and the one before.
	rule bool
}

// progKey is a row's identity in the programme list: a work's heading by
// the work's first track, and a track's row by the track, whether it
// stands alone or under a heading, so that a row and the keyboard's
// selection stay with their track when a new copy of the library moves
// or regroups it.
type progKey struct {
	kind progKind
	id   string
}

func (it progItem) key() progKey {
	switch it.kind {
	case progWork:
		return progKey{progWork, it.group.Tracks[0].ID}
	case progTrack, progSingle:
		return progKey{progTrack, it.group.Tracks[it.track].ID}
	}
	return progKey{it.kind, it.disc}
}

// programmeItems lays out an album's programme as rows: the sleeve first
// when stacked, the header, then the works with their disc dividers.
func programmeItems(al *library.Album, stacked bool) []progItem {
	var items []progItem
	if stacked {
		items = append(items, progItem{kind: progSleeve, album: al})
	}
	items = append(items, progItem{kind: progHeader, album: al})
	pos := 0
	prevComposer := ""
	var prev *library.WorkGroup // the work before, nil at the top of a disc
	for _, g := range al.Groups {
		first := g.Tracks[0]
		if g.NewDisc {
			items = append(items, progItem{kind: progDisc, disc: discLabel(first.Disc), discTitle: first.DiscSubtitle})
			prev, prevComposer = nil, ""
		}
		composer := ""
		if len(al.Composers) > 1 {
			if c := composersLine(first.Composers); c != prevComposer {
				composer, prevComposer = c, c
			}
		}
		// A hairline sets a work of several tracks apart; single pieces
		// in a row read as one list, ruled off where the composer changes.
		rule := prev != nil && (!g.Single() || !prev.Single() || composer != "" || al.PerWorkCredits)
		if g.Single() {
			items = append(items, progItem{kind: progSingle, group: g, pos: pos, composer: composer, rule: rule})
			pos++
			prev = g
			continue
		}
		items = append(items, progItem{kind: progWork, group: g, pos: pos, composer: composer, rule: rule})
		for i, t := range g.Tracks {
			it := progItem{kind: progTrack, group: g, track: i, pos: pos}
			if i > 0 && t.Disc != g.Tracks[i-1].Disc {
				it.disc, it.discTitle = discLabel(t.Disc), t.DiscSubtitle
			}
			items = append(items, it)
			pos++
		}
		prev = g
	}
	return items
}

func discLabel(n int) string { return "Disc " + strconv.Itoa(n) }

// trackList makes the rows of a programme's track list.
type trackList struct {
	a       *App
	v       *albumVisit
	current *ui.Selector[string] // the current track of the queue
	keys    *rowKeys[progKey]
	play    func(k progKey) // queues the album and plays from the row with key k
}

// row makes the row of it.
func (t *trackList) row(it progItem) {
	switch it.kind {
	case progDisc:
		discName(it).Style(s.Padding(workGap, 0, space2, 0)).Draw(rule(edgeBottom))
	case progWork:
		t.workHeading(it)
	case progTrack:
		t.movementRow(it)
	case progSingle:
		t.singleRow(it)
	}
}

// discName names a disc, as "Disc 2", and its subtitle when it has one,
// quieter, for a disc divider and for the disc change inside a work.
func discName(it progItem) ui.Element {
	return ui.Row().Style(s.Gap(space2), s.Align(s.Baseline)).Children(func() {
		typeCaption.tabularFigures().withWeight(weightSemibold).text(it.disc).
			Style(s.TextColor(textSecondary), s.NoShrink(true))
		if it.discTitle != "" {
			typeCaption.text(it.discTitle).Style(s.TextColor(textTertiary), s.Shrink(1), s.MinWidth(0))
		}
	})
}

// rowBox makes e the box of the row of it, padded top and bottom around
// its text, whose hover fill reaches past the text at the sides and shows
// while the keys have selected it. A ruled row has a hairline above it,
// in the middle of the room it leaves there. A ruled row's padding above
// is the row's own; another's has extra for room.
func (t *trackList) rowBox(e ui.Element, it progItem, extra, bottom float32) ui.Element {
	top := trackRowPaddingY + extra
	if it.rule {
		top = trackRowPaddingY
		e.Style(s.MarginTop(2 * workGap)).DrawOver(func(p *ui.Painter, r ui.Rect) {
			rule(edgeTop)(p, ui.Rect{X: r.X + trackBleed, Y: r.Y - workGap, W: r.W - 2*trackBleed, H: workGap})
		})
	}
	selected := t.keys.selected(it.key())
	return e.Group().AccessSelected(selected).
		Style(trackRowLook, s.PaddingTop(top), s.PaddingBottom(bottom), s.When(selected, s.Background(fillHover)))
}

var trackRowLook = s.Of(plate, s.MarginLeft(-trackBleed), s.MarginRight(-trackBleed), s.PaddingX(trackBleed))

// workHeading heads a work of several tracks: its composer when the album
// has several, its name and total duration, and its performers when they
// differ from work to work. A click queues the album and plays from the
// work's first track.
func (t *trackList) workHeading(it progItem) {
	g := it.group
	e := t.rowBox(ui.Column(), it, space2, space1+trackRowPaddingY).
		Label("Play "+g.Work).Role(ui.RoleButton).
		Style(s.PaddingStart(trackBleed+trackIndent), s.Cursor(s.CursorPointer)).
		OnClick(func() { t.play(it.key()) }).
		ContextMenu(func(m *ui.Menu) { t.a.tracksMenu(m, trackIDs(g.Tracks)) })
	e.Children(func() {
		if it.composer != "" {
			typeSecondary.text(it.composer).Style(s.TextColor(textSecondary), s.MarginBottom(space1/2))
		}
		ui.Row().Style(s.Align(s.Start), s.Gap(space4)).Children(func() {
			typeWorkHeading.text(title(g.Work)).Style(s.TextColor(textPrimary), s.Pretty(true), s.Grow(1), s.Shrink(1), s.MinWidth(0))
			durationText(g.Duration, typeWorkHeading.line())
		})
		if t.v.album.Peek().PerWorkCredits && len(g.Credits) > 0 {
			workCredits(g.Credits).Style(s.MarginTop(space1))
		}
	})
}

// movementRow is a movement under its work's heading: the track number,
// the movement and its duration.
func (t *trackList) movementRow(it progItem) {
	tr := it.group.Tracks[it.track]
	extra := float32(0)
	if it.disc != "" {
		extra = space2 // room over the disc label
	}
	row := t.trackRow(ui.Row(), it, extra, trackRowPaddingY, []string{tr.ID})
	current := func() bool { return t.current.Is(tr.ID) }
	row.Children(func() {
		// A disc change inside the work puts a label over the movement;
		// the number and the duration stay level with the movement.
		lead := float32(0)
		if it.disc != "" {
			lead = typeCaption.line() + space1
		}
		t.gutter(it, typeBody.line(), current).Style(s.MarginTop(lead))
		ui.Column().Style(s.Grow(1), s.Shrink(1), s.MinWidth(0)).Children(func() {
			if it.disc != "" {
				discName(it).Style(s.MarginBottom(space1))
			}
			typeBody.text(tr.Movement).Style(s.TextColor(textPrimary), s.When(current, s.TextColor(accent)), s.Pretty(true))
		})
		durationText(tr.Duration, typeBody.line()).Style(s.MarginTop(lead))
	})
}

// singleRow is a work in a single track, without a heading: its composer
// when the album has several, the work's name with the movement text
// after it when it adds something, and its performers when they differ
// from work to work. A track without a work tag shows its title.
func (t *trackList) singleRow(it progItem) {
	g := it.group
	tr := g.Tracks[0]
	name, movement := g.Work, tr.Movement
	if name == "" {
		name, movement = tr.Movement, ""
	}
	row := t.trackRow(ui.Row(), it, space1, space1+trackRowPaddingY, []string{tr.ID})
	current := func() bool { return t.current.Is(tr.ID) }
	row.Children(func() {
		// The number and the duration stand level with the name, below
		// the composer when it shows.
		lead := float32(0)
		if it.composer != "" {
			lead = typeSecondary.line() + space1/2
		}
		t.gutter(it, typeWorkHeading.line(), current).Style(s.MarginTop(lead))
		ui.Column().Style(s.Grow(1), s.Shrink(1), s.MinWidth(0)).Children(func() {
			if it.composer != "" {
				typeSecondary.text(it.composer).Style(s.TextColor(textSecondary), s.MarginBottom(space1/2))
			}
			singleTitle(typeWorkHeading.withWeight(weightRegular), name, movement).
				Style(s.TextColor(textPrimary), s.When(current, s.TextColor(accent)))
			if t.v.album.Peek().PerWorkCredits && len(g.Credits) > 0 {
				workCredits(g.Credits).Style(s.MarginTop(space1))
			}
		})
		durationText(tr.Duration, typeWorkHeading.line()).Style(s.MarginTop(lead))
	})
}

// trackRow makes e the row of a track, which a double click plays from
// and whose menu acts on the tracks ids.
func (t *trackList) trackRow(e ui.Element, it progItem, extra, bottom float32, ids []string) ui.Element {
	return t.rowBox(e, it, extra, bottom).Style(s.Align(s.Start), s.Gap(space3)).
		OnPointer(func(ev ui.PointerEvent) {
			if ev.Kind == ui.PointerPress && ev.Button == 0 && ev.Clicks == 2 {
				t.play(it.key())
			}
		}).
		ContextMenu(func(m *ui.Menu) { t.a.tracksMenu(m, ids) })
}

// singleTitle sets the name of a single piece in style, with its movement
// text, if any, after it in the secondary text. The name wraps as plain
// text would, and the movement text takes the next line, flush with the
// name, when it does not fit after it. A name alone does not end on a
// single word. Its colour is the caller's.
func singleTitle(style textStyle, name, movement string) ui.Element {
	if movement == "" {
		return style.text(title(name)).Style(s.Pretty(true))
	}
	// An en space ends the name rather than padding starting the movement
	// text, which would indent it on a line of its own. Pretty would pull
	// the name's last words down beside the movement text.
	return ui.RichText(func() {
		ui.Text(title(name) + "\u2002").Style(style.style(name))
		typeSecondary.text(movement).Style(s.TextColor(textSecondary))
	}).Style(s.LineHeight(style.lineHeight))
}

// workCredits lists a work's performers compactly, each name followed by
// its roles: "Karl Böhm conductor · Wiener Philharmoniker orchestra".
func workCredits(credits []library.Credit) ui.Element {
	var spans []ui.Span
	for i, cr := range credits {
		if i > 0 {
			// The dot stays at the end of a line, never starts one.
			spans = append(spans, ui.Span{Text: "  ·  ", Style: s.TextColor(textTertiary)})
		}
		// A name and its roles break between credits, not inside them.
		spans = append(spans, ui.Span{Text: unbroken(cr.Name), Style: s.TextColor(textSecondary)})
		if len(cr.Roles) > 0 {
			spans = append(spans, ui.Span{Text: unbroken(strings.Join(cr.Roles, ", ")),
				Style: s.Of(s.TextColor(textTertiary), s.PaddingLeft(space1+space1/2))})
		}
	}
	return ui.Spans(spans).Style(typeSecondary.look)
}

// durationText sets a duration in tabular figures and the secondary text
// colour at the right of a row, in a line as high as the text it stands
// beside, so that their baselines meet.
func durationText(d time.Duration, line float32) ui.Element {
	return typeSecondary.tabularFigures().text(clock(d)).
		Style(s.TextColor(textSecondary), s.FixedLineHeight(line), s.TextAlign(s.End), s.MinWidth(trackDurationWidth), s.NoShrink(true))
}

// gutter shows a track's number in the gutter, a line high: a play glyph
// in its place while the pointer is over the row or the keys have
// selected it, or in the accent for the current track. A click on it
// plays from the track.
func (t *trackList) gutter(it progItem, line float32, current func() bool) ui.Element {
	number := strconv.Itoa(it.group.Tracks[it.track].Number)
	selected := t.keys.selected(it.key())
	glyph := func() bool { return current() || selected() }
	return ui.Box().Label("Play from track "+number).Role(ui.RoleButton).
		Style(s.Width(trackGutterWidth), s.Height(line), s.NoShrink(true), s.Cursor(s.CursorPointer)).
		OnClick(func() { t.play(it.key()) }).
		Children(func() {
			// Centred in a line as high as the text beside it, the number
			// shares its baseline.
			typeSecondary.tabularFigures().text(number).
				Style(gutterNumberLook, s.FixedLineHeight(line), s.When(glyph, s.Opacity(0)))
			iconOf(iconPlay, trackGlyphSize).
				Style(gutterGlyphLook, s.Top((line-trackGlyphSize)/2), s.When(glyph, s.Opacity(1)), s.When(current, s.TextColor(accent)))
		})
}

var (
	gutterNumberLook = s.Of(s.Width(s.Fill), s.TextAlign(s.End), s.TextColor(textTertiary), s.GroupHover(s.Opacity(0)))
	gutterGlyphLook  = s.Of(s.Position(s.Absolute), s.Right(trackGlyphInset), s.TextColor(textPrimary),
		s.Opacity(0), s.GroupHover(s.Opacity(1)))
)
