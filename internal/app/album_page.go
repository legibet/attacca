package app

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/legibet/attacca/internal/library"
)

// The album page is a printed concert programme: a sleeve column with the
// cover and the release facts, which stays in place, and a programme
// column with the title, the credits and the track list, which scrolls.
// When the page is too narrow for both, the sleeve goes above the
// programme and they scroll together.

// albumVisit is a visit of an album page: the album it shows, as the
// library shown has it, and what the listener opened on it, which the
// router keeps with the page while it is in the history, whatever record
// a refresh brings.
type albumVisit struct {
	id    string
	album *ui.Memo[*library.Album] // nil while the library lacks it
	// creditsOpen shows every album artist; composersOpen every composer
	// of an album with more than composersShown.
	creditsOpen, composersOpen *ui.Signal[bool]
	// match is the token of the card whose cover flies to this page's as
	// it opens, until the sleeve's first cover takes it; 0 for none.
	match uint64
}

// albumPage shows the album id on the page of rt: its sleeve and its
// programme, or that the library lacks it. width is the page area's, which
// decides whether the sleeve stacks over the programme. A page opened from
// a card (openAlbumFrom) comes in with its cover flying from the card.
func (a *App) albumPage(rt *ui.Route, id string, width *ui.Memo[float32]) {
	c := ui.Current()
	v := &albumVisit{
		id: id,
		album: ui.NewMemo(func() *library.Album {
			if l := a.lib.Get(); l != nil {
				return l.Album(id)
			}
			return nil
		}),
		creditsOpen:   ui.NewSignal(false),
		composersOpen: ui.NewSignal(false),
		match:         a.opening,
	}
	rt.Title(func() string {
		if al := v.album.Get(); al != nil {
			return al.Name
		}
		return ""
	})
	if v.match != 0 {
		// The grid fades out under the page while the cover flies to it.
		// Once it has landed, going back from the page and forward to it
		// are at once, as between any other pages.
		rt.Transition(ui.PageMatch)
		rt.Animation(openAlbumMotion)
		c.After(motionOpenAlbum, func() { rt.Transition(ui.PageNone) })
	}
	a.page(pageBar{title: func() string { return "" }}, func() {
		ui.Show(func() bool { return v.album.Get() != nil }, func() {
			stacked := ui.NewMemo(func() bool {
				return width.Get()-2*pagePadding-sleeveWidth-albumColumnGap < programmeMinWidth
			})
			ui.Row().Style(s.Grow(1), s.MinHeight(0), s.Align(s.Stretch)).Children(func() {
				ui.Show(func() bool { return !stacked.Get() }, func() {
					ui.ScrollView().Style(sleeveColumnLook).Children(func() {
						ui.DynamicOn(v.album.Get, func(al *library.Album) { a.sleeve(v, al) })
					})
				})
				a.programme(v, stacked, rt.Active)
			})
		}, func() { message("Not in the library", "This album is not in the library.") })
	})
}

var sleeveColumnLook = s.Of(s.Width(pagePadding+sleeveWidth), s.NoShrink(true),
	s.Padding(pagePadding, 0, pagePadding, pagePadding))

// Sleeve.

// sleeve is the sleeve column: the cover over the release facts.
func (a *App) sleeve(v *albumVisit, al *library.Album) {
	ui.Column().Style(s.Gap(space6), s.Align(s.Start)).Children(func() {
		a.sleeveCover(v, al, sleeveWidth)
		a.releaseFacts(al).Style(s.Width(sleeveWidth))
	})
}

// stackedSleeve is the sleeve above the programme: the cover with the
// facts beside it, or under it where they do not fit.
func (a *App) stackedSleeve(v *albumVisit, al *library.Album) {
	ui.Row().Style(s.Wrap(true), s.Gap(space6), s.Align(s.Start), s.PaddingBottom(space8)).Children(func() {
		a.sleeveCover(v, al, stackedCoverWidth)
		a.releaseFacts(al).Style(s.Grow(1), s.Basis(0), s.MinWidth(sleeveWidth-factLabelWidth))
	})
}

// sleeveCover shows the whole cover up to width DIPs wide, which opens
// enlarged on a click. The first the page makes takes the match of the
// card the page was opened from, if any.
func (a *App) sleeveCover(v *albumVisit, al *library.Album, width float32) {
	cover := a.albumWhole(func() library.Cover { return al.Cover },
		func() ui.Size { return ui.Size{Width: width, Height: sleeveCoverMaxHeight * width / sleeveWidth} })
	cover.Label("Enlarge cover").Role(ui.RoleButton).Style(s.Cursor(s.CursorPointer)).
		OnClick(func() { a.enlargeCover(v.id) })
	if v.match != 0 {
		cover.Style(ui.Animate(&ui.Transition{Match: albumCoverMatch{v.match}, Fly: true, Animation: openAlbumMotion}))
		v.match = 0
	}
}

// enlargedState is the enlarged cover's: whether it is open, and the
// album whose cover it shows.
type enlargedState struct {
	open  *ui.Signal[bool]
	album *ui.Signal[string]
}

// enlargeCover shows the cover of the album id enlarged.
func (a *App) enlargeCover(id string) {
	a.enlarged.album.Set(id)
	a.enlarged.open.Set(true)
}

// enlargedCover shows the cover enlarged while it is open, as large as the
// window allows, until a click or Escape closes it, or another page shows
// under it.
func (a *App) enlargedCover() {
	c := ui.Current()
	e := &a.enlarged
	ui.Watch(a.nav.Location, func(_, _ string) { e.open.Set(false) })
	ui.DialogBase(e.open, func(bg, panel ui.Element) {
		bg.Style(s.Background(backdrop))
		a.layerKeys(panel)
		panel.Label("Cover").OnClick(func() { e.open.Set(false) }).Children(func() {
			a.albumWhole(func() library.Cover {
				if l := a.lib.Get(); l != nil {
					if al := l.Album(e.album.Get()); al != nil {
						return al.Cover
					}
				}
				return library.Cover{}
			}, func() ui.Size {
				w := c.Size().Get()
				return ui.Size{Width: w.Width - 2*enlargedCoverMargin, Height: w.Height - 2*enlargedCoverMargin}
			})
		})
	})
}

// fact is one of the release facts: a label and its value. The value of
// a fact that names labels, a series or genres is its names, each a link
// that open follows.
type fact struct {
	label, value string
	names        []string
	open         func(name string)
}

// albumFacts returns the release facts the album has, in order. A fact
// whose tag is absent is left out.
func (a *App) albumFacts(al *library.Album) []fact {
	var fs []fact
	add := func(label, value string) {
		if value != "" {
			fs = append(fs, fact{label: label, value: value})
		}
	}
	addNames := func(label string, names []string, open func(string)) {
		if len(names) > 0 {
			fs = append(fs, fact{label: label, names: names, open: open})
		}
	}
	add("Recorded", al.Recorded.String())
	if al.ReleaseYear > 0 {
		add("Released", strconv.Itoa(al.ReleaseYear))
	}
	addNames("Label", al.Labels, func(name string) { a.showPage(entryPath(ixLabels, name)) })
	add("Catalogue no.", al.CatalogNum)
	add("Edition", al.Edition)
	addNames("Series", al.Series, a.showSeries)
	genre := "Genre"
	if len(al.Genres) > 1 {
		genre = "Genres"
	}
	addNames(genre, al.Genres, func(name string) { a.showPage(entryPath(ixGenres, name)) })
	add("Length", albumLength(al))
	add("Format", al.FormatSummary)
	return fs
}

// albumLength describes an album's extent: "7 tracks · 59 min", or for a
// box "155 tracks · 12 discs · 12 h 46 min".
func albumLength(al *library.Album) string {
	parts := []string{plural(al.TrackCount(), "track")}
	if al.DiscCount > 1 {
		parts = append(parts, plural(al.DiscCount, "disc"))
	}
	if al.Duration > 0 {
		parts = append(parts, longDuration(al.Duration))
	}
	return strings.Join(parts, " · ")
}

// releaseFacts lists the facts as quiet label and value pairs.
func (a *App) releaseFacts(al *library.Album) ui.Element {
	return ui.Column().Style(s.Gap(space2)).Children(func() {
		for _, f := range a.albumFacts(al) {
			ui.Row().Style(s.Align(s.Baseline)).Children(func() {
				typeCaption.text(f.label).Style(s.TextColor(textTertiary), s.Width(factLabelWidth), s.NoShrink(true))
				var value ui.Element
				if f.names == nil {
					value = typeBodyTabular.text(f.value)
				} else {
					value = ui.RichText(func() {
						for i, name := range f.names {
							if i > 0 {
								ui.Text(", ")
							}
							runLink(name, textPrimary).OnClick(func() { f.open(name) })
						}
					}).Style(typeBodyTabular.look)
				}
				value.Style(s.TextColor(textPrimary), s.Pretty(true), s.Grow(1), s.Shrink(1), s.MinWidth(0))
			})
		}
	})
}

// runLink is a link run of a RichText that looks like the text around it,
// in color, its underline showing under the pointer: a run does not
// animate (textLink).
func runLink(label string, color s.Color) ui.Element {
	return ui.Link(label, "").Style(s.TextColor(color), s.Underline(true),
		s.DecorationColor(color.Alpha(0)), s.Hover(s.DecorationColor(color)))
}

// Header.

// programmeHeader is the top of the programme: the title, the composers,
// the credits and the actions.
func (a *App) programmeHeader(v *albumVisit, al *library.Album) {
	ui.Column().Style(s.PaddingBottom(space8)).Children(func() {
		typeAlbumTitle.text(title(al.Name)).Style(s.TextColor(textPrimary), s.Balance(true))
		if len(al.Composers) > 0 {
			a.albumComposers(v, al)
		}
		if len(al.Credits) > 0 {
			albumCredits(v, al)
		}
		a.albumActions(v)
	})
}

// albumComposers names the composers, each a link to their page: up to
// composersShown of them, and for more their number, which reveals them.
func (a *App) albumComposers(v *albumVisit, al *library.Album) {
	cs := al.Composers
	ui.Box().Style(s.MarginTop(space2)).Children(func() {
		ui.Show(func() bool { return len(cs) <= composersShown || v.composersOpen.Get() }, func() {
			ui.RichText(func() {
				for i, cm := range cs {
					if i > 0 {
						ui.Text(", ")
					}
					runLink(cm.Name, textSecondary).OnClick(func() {
						a.showPage(entryPath(ixComposers, cmp.Or(cm.ID, cm.Name)))
					})
				}
			}).Style(typeBody.look, s.TextColor(textSecondary))
		}, func() {
			textLink(plural(len(cs), "composer"), "", textSecondary).Style(typeBody.look).
				OnClick(func() { v.composersOpen.Set(true) })
		})
	})
}

// albumCredits lists the album artists, a name and its roles to a line,
// as a programme does, each name a link to the performer's page; past
// creditsShown, a control reveals the rest.
func albumCredits(v *albumVisit, al *library.Album) {
	credits := al.Credits
	more := len(credits) > creditsShown
	ui.Column().Style(s.MarginTop(space4), s.Gap(space1/2), s.Align(s.Start)).Children(func() {
		for i, cr := range credits {
			ui.Row().Style(s.Wrap(true), s.GapX(space2), s.Align(s.Baseline)).
				Hidden(func() bool { return i >= creditsShown && !v.creditsOpen.Get() }).
				Children(func() {
					textLink(cr.Name, entryPath(ixPerformers, cmp.Or(cr.ID, cr.Name)), textPrimary).Style(typeBody.look)
					if len(cr.Roles) > 0 {
						typeSecondary.text(strings.Join(cr.Roles, ", ")).Style(s.TextColor(textSecondary))
					}
				})
		}
		if more {
			textLink("Show all "+strconv.Itoa(len(credits)), "", textSecondary).
				Style(typeSecondary.look, s.MarginTop(space1)).
				Hidden(v.creditsOpen.Get).
				OnClick(func() { v.creditsOpen.Set(true) })
		}
	})
}

// albumActions holds Play, Shuffle, the favorite toggle and the menu of
// other actions, which act on the album as the library shown has it.
func (a *App) albumActions(v *albumVisit) {
	starred := func() bool {
		a.favoritesRev.Get()
		return v.album.Get().Starred
	}
	heartLabel := func() string {
		if starred() {
			return "Remove from favorites"
		}
		return "Add to favorites"
	}
	ui.Row().Style(s.MarginTop(space5), s.Gap(space2)).Children(func() {
		ui.ButtonBase().Label("Play").Style(playButtonLook).
			OnClick(func() { a.playTracks(v.album.Peek().Tracks, 0) }).
			Children(func() {
				iconOf(iconPlay, actionIconSize).Style(s.TextColor(primaryText))
				typeBody.withWeight(weightSemibold).text("Play").Style(s.TextColor(primaryText))
			})
		secondaryButton(iconShuffle, "Shuffle").OnClick(func() { a.shuffleTracks(v.album.Peek().Tracks) })
		ui.ButtonBase().Label(heartLabel).Tooltip(heartLabel).
			Style(iconButtonLook, s.MarginStart(space1), s.TextColor(textSecondary), s.When(starred, s.TextColor(accent))).
			OnClick(func() { a.toggleFavorite(v.album.Peek()) }).
			Children(func() {
				iconOf(iconFavorites, iconSize).Hidden(starred)
				iconOf(iconFavorited, iconSize).Hidden(func() bool { return !starred() })
			})
		iconButton(iconMore, iconSize, "More").Style(s.TextColor(textSecondary)).
			Menu(func(m *ui.Menu) { a.albumMenu(m, v.id) })
	})
}

var playButtonLook = s.Of(s.Height(controlHeight), s.PaddingX(space4), s.Gap(space2), s.Radius(radiusControl),
	s.Background(primary), s.Hover(s.Background(primaryHover)), s.Pressed(s.Background(primaryPressed)), hoverFade)

// Programme.

// programme is the virtualized list of the programme column: the sleeve
// first when stacked, the header, then the track list. The keys select its
// work headings and tracks; Return plays from the one selected. The
// current track of the queue is marked, playing or not. While the page
// shows, it brings into view the track a.reveal asks for.
func (a *App) programme(v *albumVisit, stacked *ui.Memo[bool], shown func() bool) {
	items := ui.NewMemoFunc(func() []progItem { return programmeItems(v.album.Get(), stacked.Get()) }, slices.Equal)
	keys := ui.NewMemoFunc(func() []progKey {
		var keys []progKey
		for _, it := range items.Get() {
			if it.kind == progWork || it.kind == progTrack || it.kind == progSingle {
				keys = append(keys, it.key())
			}
		}
		return keys
	}, slices.Equal)
	current := ui.NewMemo(func() string {
		if t := a.play.track.Get(); t != nil {
			return t.ID
		}
		return ""
	})
	t := &trackList{a: a, v: v, current: ui.NewSelector(current)}
	var list *ui.ListElement[progItem, progKey]
	// at returns the place in items of the row with key k.
	at := func(k progKey) int {
		return slices.IndexFunc(items.Peek(), func(it progItem) bool { return it.key() == k })
	}
	playFrom := func(k progKey) { a.playTracks(v.album.Peek().Tracks, items.Peek()[at(k)].pos) }
	list = ui.List(items, progItem.key, func(it progItem, _ ui.ListRow) {
		ui.Column().Style(s.MaxWidth(programmeMeasure)).Children(func() {
			switch it.kind {
			case progSleeve:
				a.stackedSleeve(v, it.album)
			case progHeader:
				a.programmeHeader(v, it.album)
			default:
				t.row(it)
			}
		})
	})
	t.keys = newRowKeys(list.Element, rowList[progKey]{
		keys: keys.Get,
		start: func() int {
			return max(0, slices.Index(keys.Get(), progKey{progTrack, current.Get()}))
		},
		reveal: func(i int) { list.ScrollTo(at(keys.Peek()[i]), 0) },
		enter:  func(i int) { playFrom(keys.Peek()[i]) },
	})
	t.play = playFrom
	list.Label("Programme").Style(s.Grow(1), s.MinWidth(0), s.Padding(pagePadding, pagePadding, pagePadding, albumColumnGap),
		s.When(stacked.Get, s.PaddingLeft(pagePadding)))
	// A page at its top that stacks stays there, the sleeve over the header.
	ui.Watch(stacked.Get, func(st, _ bool) {
		if first, _ := list.Visible(); st && first == 0 {
			list.ScrollTo(0, s.Start)
		}
	})

	// A track asked for: its work's heading at the top for the first track
	// of a work, else its row in the middle.
	ui.Watch(func() string {
		if !shown() {
			return ""
		}
		return a.reveal.Get()
	}, func(id, _ string) {
		for i, it := range items.Peek() {
			switch {
			case it.kind == progWork && it.group.Tracks[0].ID == id:
				list.ScrollTo(i, s.Start)
			case (it.kind == progTrack || it.kind == progSingle) && it.group.Tracks[it.track].ID == id:
				list.ScrollTo(i, s.Center)
			default:
				continue
			}
			a.reveal.Set("")
			return
		}
	})
}
