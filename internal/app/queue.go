package app

import (
	"slices"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/legibet/attacca/internal/library"
	"github.com/legibet/attacca/internal/player"
)

// The queue panel lists the play queue at the window's right edge, in its
// displayed order, set as the album page sets its track list: the
// movements of a work under its heading, and single pieces as rows, the
// first entry of each album with the album's cover. Each item of its list
// is one entry of the queue, the first of a work's entries carrying the
// heading, so that dragging an item moves its entry.

// queuePanel is the queue panel's state.
type queuePanel struct {
	open *ui.Signal[bool]
}

// queueItem is the list item of an entry of the queue: what its row
// shows, as the entry above it decides part of it. A row is made anew
// only when its item changes, as when the entry above it does or a new
// copy of the library changes its track.
type queueItem struct {
	id      player.EntryID
	trackID string
	missing bool // the library lacks the track, until the queue loses it too
	// cover is the album's cover, shown beside the first entry of a run
	// of the album's entries, or by its heading; zero for none.
	cover library.Cover
	// heading is the work over the first entry of a run of its entries,
	// "" for none.
	heading string
	// name is the movement under a heading, or a single piece's name,
	// with its movement text after it, if any.
	name, movement string
	single         bool
	// composer names the composers of a heading, of the first entry of an
	// album, or of a single piece under other composers than the entry
	// above; "" for none.
	composer string
	duration time.Duration
	gap      bool // stands apart from the entry above
}

// queueItems lays out rows as items, the tracks taken from lib.
func queueItems(lib *library.Library, rows []player.Entry) []queueItem {
	if lib == nil {
		return nil // the queue is restored with the first library
	}
	items := make([]queueItem, len(rows))
	var prev *library.Track
	for i, r := range rows {
		it := queueItem{id: r.ID, trackID: r.TrackID}
		t := lib.Track(r.TrackID)
		if t == nil {
			it.missing = true
			items[i] = it
			continue
		}
		albumStart := prev == nil || prev.Album != t.Album
		g, prevGroup := workGroup(t), workGroup(prev)
		// A heading and the first entry of an album name the composers; a
		// single piece otherwise names them when they differ from those of
		// the entry above.
		it.composer = composersLine(t.Composers)
		if g == nil && !albumStart && composersLine(prev.Composers) == it.composer {
			it.composer = ""
		}
		// A new album, a work, and a single piece after a work or under
		// new composers stand apart from the entry above.
		it.gap = i > 0 && (albumStart || g != nil && g != prevGroup || g == nil && (prevGroup != nil || it.composer != ""))
		if g != nil && g != prevGroup {
			it.heading = t.Work
		}
		if albumStart {
			it.cover = t.Album.Cover
		}
		it.single = g == nil
		it.name, it.movement = t.Work, t.Movement
		if !it.single || it.name == "" {
			it.name, it.movement = t.Movement, ""
		}
		if !it.single && it.heading == "" {
			it.composer = "" // its heading's
		}
		it.duration = t.Duration
		items[i] = it
		prev = t
	}
	return items
}

// workGroup returns the work of several tracks that t belongs to on its
// album, nil for a single piece, a track without a work, or no track.
func workGroup(t *library.Track) *library.WorkGroup {
	if t == nil {
		return nil
	}
	for _, g := range t.Album.Groups {
		if !g.Single() && slices.Contains(g.Tracks, t) {
			return g
		}
	}
	return nil
}

// queuePanel builds the panel while it is open: its header over the
// queue, or a line saying that the queue is empty.
func (a *App) queuePanel() {
	ui.Show(a.queue.open, func() {
		items := ui.NewMemoFunc(func() []queueItem { return queueItems(a.lib.Get(), a.play.rows.Get()) }, slices.Equal)
		panel := ui.Column().Style(s.Width(queueWidth), s.NoShrink(true), s.Background(chrome)).Draw(rule(edgeLeft))
		over := ui.NewSignal(false)
		panel.OnHover(over.Set)
		panel.Children(func() {
			a.queueHeader(items)
			ui.Show(func() bool { return len(items.Get()) == 0 }, func() {
				ui.Column().Style(s.Grow(1), s.Padding(space4), s.Justify(s.Center), s.Align(s.Center)).Children(func() {
					typeBody.text("The queue is empty").Style(s.TextColor(textSecondary)) // as a page's message
				})
			}, func() { a.queueList(items, over) })
		})
	})
}

// queueHeader is the panel's top band, as high as the top bar beside it:
// the queue's number of tracks and length, and Clear.
func (a *App) queueHeader(items *ui.Memo[[]queueItem]) {
	c := ui.Current()
	empty := func() bool { return len(items.Get()) == 0 }
	length := func() string {
		var d time.Duration
		for _, it := range items.Get() {
			d += it.duration
		}
		str := plural(len(items.Get()), "track")
		if d > 0 {
			str += " · " + longDuration(d)
		}
		return str
	}
	ui.Row().Style(s.Height(topBarHeight), s.NoShrink(true), s.PaddingStart(space4), s.Gap(space2), s.Align(s.Center),
		s.PaddingEnd(func() float32 { return topEnd(c, space2) })).
		DragWindow().Draw(rule(edgeBottom)).
		Children(func() {
			ui.Row().Style(s.Grow(1), s.Shrink(1), s.MinWidth(0), s.Gap(space2), s.Align(s.Baseline)).Children(func() {
				typePartHeading.text("Queue").Style(s.TextColor(textPrimary), s.NoShrink(true))
				typeSecondary.tabularFigures().textOf(length).
					Style(s.TextColor(textSecondary), s.SingleLine(true), s.Shrink(1), s.MinWidth(0)).Hidden(empty)
			})
			ui.ButtonBase().Label("Clear").Disabled(empty).
				Style(s.Height(controlHeight), s.PaddingX(space2), plate).
				OnClick(func() { a.player.Clear() }).
				Children(func() { typeBody.text("Clear").Style(s.TextColor(textSecondary)) })
		})
}

// queueList is the virtualized list of the queue's entries. It opens with
// the current entry in its middle, and brings the current entry there as
// it changes while the pointer is elsewhere: an entry played or removed
// in the panel moves nothing under the pointer. A row dragged to another
// place moves its entry there. The keys select an entry: Return plays it,
// and Delete removes it.
func (a *App) queueList(items *ui.Memo[[]queueItem], over *ui.Signal[bool]) {
	keys := ui.NewMemoFunc(func() []player.EntryID {
		ids := make([]player.EntryID, len(items.Get()))
		for i, it := range items.Get() {
			ids[i] = it.id
		}
		return ids
	}, slices.Equal)
	current := ui.NewMemo(func() player.EntryID { return a.play.current.Get().ID })
	q := &queueRows{a: a, current: ui.NewSelector(current)}
	list := ui.List(items, func(it queueItem) player.EntryID { return it.id }, func(it queueItem, r ui.ListRow) { q.item(it, r.Element()) }).
		Reorder(func(rows []int, to int) {
			// to counts the rows above the drop, the moved one among them.
			// The rows are as the drag began: a queue that lost entries
			// since may lack the one dragged.
			from, now := rows[0], items.Peek()
			if from >= len(now) {
				return
			}
			if to > from {
				to--
			}
			a.player.Move(now[from].id, to)
		})
	q.keys = newRowKeys(list.Element, rowList[player.EntryID]{
		keys:   keys.Get,
		start:  func() int { return max(0, slices.Index(keys.Get(), current.Get())) },
		reveal: func(i int) { list.ScrollTo(i, 0) },
		enter:  func(i int) { a.player.Jump(keys.Peek()[i]) },
		remove: func(i int) { a.player.Remove(keys.Peek()[i]) },
	})
	list.Label("Queue entries").Style(s.Grow(1), s.MinHeight(0), s.Padding(space2, space2, space4, space2))
	ui.Watch(current.Get, func(id, prev player.EntryID) {
		if prev != 0 && over.Peek() {
			return
		}
		if i := slices.Index(keys.Peek(), id); i >= 0 {
			list.ScrollTo(i, s.Center)
		}
	})
}

// queueRows makes the rows of the queue's list.
type queueRows struct {
	a       *App
	current *ui.Selector[player.EntryID]
	keys    *rowKeys[player.EntryID]
}

// item makes the list item of it in the element el: its row, under the
// heading of its work when it starts a run of that work's entries. A
// double click on it plays its entry. The item takes the pointer itself,
// as what inside it took it would keep it from being dragged.
func (q *queueRows) item(it queueItem, el ui.Element) {
	if it.missing {
		ui.Box()
		return
	}
	el.AccessSelected(q.keys.selected(it.id)).OnPointer(func(ev ui.PointerEvent) {
		if ev.Kind == ui.PointerPress && ev.Button == 0 && ev.Clicks == 2 {
			q.a.player.Jump(it.id)
		}
	})
	col := ui.Column()
	if it.gap {
		col.Style(s.PaddingTop(queueGroupGap))
	}
	col.Children(func() {
		if it.heading != "" {
			q.heading(it)
		}
		q.row(it)
	})
}

// heading heads a run of a work's entries: the work's name and its
// composers, beside the album's cover when the run starts the album's.
func (q *queueRows) heading(it queueItem) {
	ui.Row().Style(s.Align(s.Start), s.Padding(trackRowPaddingY, space2, space1+trackRowPaddingY, space2)).Children(func() {
		q.gutter(it.cover, 0, nil)
		ui.Column().Style(s.Grow(1), s.Shrink(1), s.MinWidth(0)).Children(func() {
			typeGridName.withWeight(weightMedium).text(title(it.heading)).Style(s.TextColor(textPrimary), s.Pretty(true))
			if it.composer != "" {
				typeSecondary.text(it.composer).Style(s.TextColor(textSecondary), s.Pretty(true))
			}
		})
	})
}

// row is the row of an entry: a movement under its work's heading, or a
// single piece with its composers when they show, then its duration and
// the button that removes it, which shows while the pointer is over the
// row or the keys have selected it. The current entry is marked as on the
// album page.
func (q *queueRows) row(it queueItem) {
	a := q.a
	current := func() bool { return q.current.Is(it.id) }
	selected := q.keys.selected(it.id)
	line := typeBody.line()
	if it.single {
		line = typeGridName.line()
	}
	cover := it.cover
	if it.heading != "" {
		cover = library.Cover{} // the heading shows it
	}
	ui.Row().Group().
		Style(s.Align(s.Start), s.Padding(trackRowPaddingY, space2, trackRowPaddingY, space2), plate,
			s.When(selected, s.Background(fillHover))).
		ContextMenu(func(m *ui.Menu) { a.queueMenu(m, it.id, it.trackID) }).
		Children(func() {
			q.gutter(cover, line, current)
			color := s.Of(s.TextColor(textPrimary), s.When(current, s.TextColor(accent)))
			// The duration's column keeps the text clear of it.
			ui.Column().Style(s.Grow(1), s.Shrink(1), s.MinWidth(0)).Children(func() {
				if !it.single {
					typeBody.text(title(it.name)).Style(color, s.Pretty(true))
					return
				}
				singleTitle(typeGridName, it.name, it.movement).Style(color)
				if it.composer != "" {
					typeSecondary.text(it.composer).Style(s.TextColor(textSecondary), s.Pretty(true))
				}
			})
			durationText(it.duration, line)
			// No stop of Tab: Delete removes the entry the keys selected.
			ui.ButtonBase().Label("Remove "+it.name).TabStop(false).
				Style(removeButtonLook, s.Height(line), s.When(selected, s.Opacity(1))).
				OnClick(func() { a.player.Remove(it.id) }).
				Children(func() { iconOf(iconClose, queueRemoveIconSize) })
		})
}

var removeButtonLook = s.Of(s.Width(queueRemoveWidth), s.NoShrink(true), s.MarginStart(space1),
	s.TextColor(textTertiary), s.Hover(s.TextColor(textPrimary)),
	s.Opacity(0), s.GroupHover(s.Opacity(1)), hoverFade)

// gutter is the column before an entry's text: the album's cover, unless
// cover is zero, or else, beside the current entry's first line, line
// high, the play glyph in the accent, placed as on the album page. Beside
// a cover the accent title alone marks the current entry.
func (q *queueRows) gutter(cover library.Cover, line float32, current func() bool) {
	ui.Box().Style(s.Width(queueIndent), s.MinHeight(line), s.NoShrink(true)).Children(func() {
		switch {
		case cover.ID != "":
			q.a.albumThumb(func() library.Cover { return cover }, queueThumbSize)
		case current != nil:
			iconOf(iconPlay, trackGlyphSize).
				Style(s.Position(s.Absolute), s.Left(queueThumbSize-trackGlyphSize-trackGlyphInset),
					s.Top((line-trackGlyphSize)/2), s.TextColor(accent)).
				Hidden(func() bool { return !current() })
		}
	})
}

// queueMenu is the menu of the entry id of the queue, of the track
// trackID: Play plays it where it stands, as a double click does, and
// the others act on its track as the library shown has it.
func (a *App) queueMenu(m *ui.Menu, id player.EntryID, trackID string) {
	track := func() *library.Track {
		if l := a.lib.Peek(); l != nil {
			return l.Track(trackID)
		}
		return nil
	}
	a.playItems(m, func() { a.player.Jump(id) }, func() []*library.Track {
		if t := track(); t != nil {
			return []*library.Track{t}
		}
		return nil
	})
	m.Separator()
	m.Item("Show Album").OnClick(func() {
		if t := track(); t != nil {
			a.showAlbum(t.Album.ID, t.ID)
		}
	})
	m.Item("Get Info").OnClick(func() { a.showInfo("", trackID) })
	m.Separator()
	m.Item("Remove from Queue").OnClick(func() { a.player.Remove(id) })
}
