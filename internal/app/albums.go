package app

import (
	"cmp"
	"log"
	"math/rand/v2"
	"net/url"
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/legibet/attacca/internal/library"
)

// albumSort is an order of the album grid.
type albumSort uint8

const (
	sortName albumSort = iota
	sortRecentlyAdded
	sortYear
	sortRecentlyPlayed
	sortRandom
)

var albumSorts = []albumSort{sortName, sortRecentlyAdded, sortYear, sortRecentlyPlayed, sortRandom}

func (o albumSort) String() string {
	return [...]string{"Name", "Recently added", "Year", "Recently played", "Random"}[o]
}

// albumOrder is the order an album grid shows its albums in, as its sort
// control chooses it.
type albumOrder struct {
	sort *ui.Signal[albumSort]
	// places are where a random order puts the albums, by ID, drawn as
	// Random is chosen: a refresh keeps the albums in their places and
	// puts the new ones after them.
	places *ui.Signal[map[string]int]
}

func newAlbumOrder(o albumSort) albumOrder {
	return albumOrder{sort: ui.NewSignal(o), places: ui.NewSignalFunc[map[string]int](nil, nil)}
}

// arrange sorts albums in the order chosen, following the choice.
func (o albumOrder) arrange(albums []*library.Album) {
	switch o.sort.Get() {
	case sortName:
		library.SortByName(albums)
	case sortRecentlyAdded:
		library.SortByRecentlyAdded(albums)
	case sortYear:
		library.SortByYear(albums)
	case sortRecentlyPlayed:
		library.SortByRecentlyPlayed(albums)
	case sortRandom:
		places := o.places.Get()
		place := func(al *library.Album) int {
			if i, ok := places[al.ID]; ok {
				return i
			}
			return len(places)
		}
		slices.SortStableFunc(albums, func(x, y *library.Album) int { return cmp.Compare(place(x), place(y)) })
	}
}

// set shows albums in order s. Choosing Random again shuffles them anew.
func (o albumOrder) set(s albumSort, albums []*library.Album) {
	if s == sortRandom {
		places := make(map[string]int, len(albums))
		for i, j := range rand.Perm(len(albums)) {
			places[albums[j].ID] = i
		}
		o.places.Set(places)
	}
	o.sort.Set(s)
}

// albumsPage is the Albums page's state, which every visit of the page
// shares: its order, its filters, the text of its filter field, and the
// album at the top of the grid as it was last left.
type albumsPage struct {
	albumOrder
	// period and series filter the albums to those with that value of the
	// tag, "" for all; text is the filter field's.
	period, series, text *ui.Signal[string]
	// order is the library's albums the period and the series let through,
	// in the order chosen, and shown those of them the text matches. The
	// order does not follow plays, it reads no playsRev, but a link that
	// opens the grid anew sorts it again: opened counts them (showSeries).
	order, shown *ui.Memo[[]*library.Album]
	opened       *ui.Signal[int]
	// top is where the visit shown leaves the grid, where a fresh visit
	// starts.
	top gridPlace
}

func newAlbumsPage(lib *ui.Signal[*library.Library]) albumsPage {
	p := albumsPage{
		albumOrder: newAlbumOrder(sortName),
		period:     ui.NewSignal(""),
		series:     ui.NewSignal(""),
		text:       ui.NewSignal(""),
		opened:     ui.NewSignal(0),
	}
	p.order = ui.NewMemoFunc(func() []*library.Album {
		l := lib.Get()
		if l == nil {
			return nil
		}
		p.opened.Get()
		period, series := p.period.Get(), p.series.Get()
		albums := make([]*library.Album, 0, len(l.Albums))
		for _, al := range l.Albums {
			if (period == "" || slices.Contains(al.Periods, period)) && (series == "" || slices.Contains(al.Series, series)) {
				albums = append(albums, al)
			}
		}
		p.arrange(albums)
		return albums
	}, slices.Equal)
	p.shown = ui.NewMemoFunc(func() []*library.Album { return matching(p.order.Get(), p.text.Get()) }, slices.Equal)
	return p
}

// matching returns the albums whose name, album artists or composers text
// matches, in their order.
func matching(albums []*library.Album, text string) []*library.Album {
	q := library.NewFilter(text)
	if q.Empty() {
		return albums
	}
	var out []*library.Album
	for _, al := range albums {
		names := append([]string{al.Name}, creditNames(al.Credits)...)
		for _, cm := range al.Composers {
			names = append(names, cm.Name)
		}
		if q.Matches(names...) {
			out = append(out, al)
		}
	}
	return out
}

// dropFilters turns off a filter on a value lib does not have. Main
// thread.
func (p *albumsPage) dropFilters(lib *library.Library) {
	if !hasFacet(lib.Periods, p.period.Peek()) {
		p.period.Set("")
	}
	if !hasFacet(lib.Series, p.series.Peek()) {
		p.series.Set("")
	}
}

// hasFacet reports whether facets have an entry named name.
func hasFacet(facets []*library.Facet, name string) bool {
	return slices.ContainsFunc(facets, func(f *library.Facet) bool { return f.Name == name })
}

// showSeries opens the album grid filtered by a series, "" for all, from
// the top and with its other filters and its filter field cleared, its
// albums sorted as they stand.
func (a *App) showSeries(series string) {
	p := &a.albums
	p.opened.Set(p.opened.Peek() + 1)
	p.period.Set("")
	p.series.Set(series)
	p.text.Set("")
	p.top = gridPlace{}
	a.showPage("/albums")
}

// albumsView is the Albums page: the grid of the library's albums,
// filtered by period and series when the library has those tags, and by
// the text of its filter field.
func (a *App) albumsView() {
	p := &a.albums
	hasLib := func() bool { return a.lib.Get() != nil }
	bar := pageBar{
		title: func() string { return "Albums" },
		detail: func() string {
			if !hasLib() {
				return ""
			}
			d := plural(len(p.shown.Get()), "album")
			if a.libState.Get().err != nil {
				// The library shown is the copy from the last launch.
				d += " · Couldn’t refresh"
			}
			return d
		},
		detailTip: func() string {
			if err := a.libState.Get().err; err != nil {
				return err.Error()
			}
			return ""
		},
		menus: []barMenu{
			a.filterMenu(),
			sortMenu(p.albumOrder, func() []*library.Album { return a.lib.Peek().Albums }, hasLib),
			a.coverSizeMenu(),
		},
		filter:      p.text,
		filterShown: func() bool { return a.hasFilterField("/albums") },
	}
	a.page(bar, func() {
		const (
			gridShown = iota
			noneChosen
			noAlbums
			noMatch
		)
		state := ui.NewMemo(func() int {
			switch {
			case len(p.shown.Get()) > 0:
				return gridShown
			case len(p.order.Get()) > 0:
				return noMatch
			case a.lib.Get() != nil && len(a.lib.Get().Albums) > 0:
				return noneChosen
			}
			return noAlbums
		})
		grid := a.albumGrid(p.shown, &p.top)
		grid.Style(s.Grow(1), s.MinHeight(0)).Hidden(func() bool { return state.Get() != gridShown })
		// A new order or filter shows the grid from its top; the grid made
		// starts where the page was last left.
		made := false
		ui.WatchFunc(func() struct{} {
			p.sort.Get()
			p.places.Get()
			p.period.Get()
			p.series.Get()
			p.text.Get()
			return struct{}{}
		}, func(struct{}, struct{}) {
			if made {
				grid.ScrollTo(0, s.Start)
			}
			made = true
		}, nil)
		ui.DynamicOn(state.Get, func(st int) {
			switch st {
			case noneChosen:
				message("No albums match", "No album has both the period and the series chosen.")
			case noAlbums:
				message("No albums", "The library has no albums.")
			case noMatch:
				noMatchMessage("albums", p.text.Get)
			}
		})
	})
}

// noMatchMessage says that nothing a page lists matches the text of its
// filter field: one quiet line.
func noMatchMessage(nouns string, text func() string) {
	ui.Column().Style(messageLook).Children(func() {
		typeBody.textOf(func() string { return "No " + nouns + " match “" + strings.TrimSpace(text()) + "”" }).
			Style(s.TextColor(textSecondary))
	})
}

// filterMenu is the Albums page's menu narrowing the grid by the tags the
// library has, period and series, one value of each at a time, shown
// while the library has either. It names the values chosen, or all the
// albums.
func (a *App) filterMenu() barMenu {
	p := &a.albums
	value := func() string {
		chosen := slices.DeleteFunc([]string{p.period.Get(), p.series.Get()}, func(v string) bool { return v == "" })
		if len(chosen) == 0 {
			return "All albums"
		}
		return strings.Join(chosen, " · ")
	}
	on := func() bool { return p.period.Get() != "" || p.series.Get() != "" }
	return barMenu{
		label: value, value: value, icon: iconFilter, shortAt: barShortFilters, on: on,
		visible: func() bool {
			l := a.lib.Get()
			return l != nil && (len(l.Periods) > 0 || len(l.Series) > 0)
		},
		build: func(m *ui.Menu) {
			lib := a.lib.Peek()
			for _, t := range []struct {
				name   string
				facets []*library.Facet
				value  *ui.Signal[string]
			}{{"Period", lib.Periods, p.period}, {"Series", lib.Series, p.series}} {
				if len(t.facets) == 0 {
					continue
				}
				m.Submenu(t.name, func(sub *ui.Menu) {
					sub.Item("All").Checked(t.value.Peek() == "").OnClick(func() { t.value.Set("") })
					sub.Separator()
					for _, f := range t.facets {
						sub.Item(f.Name).Checked(t.value.Peek() == f.Name).OnClick(func() { t.value.Set(f.Name) })
					}
				})
			}
			m.Separator()
			m.Item("Clear Filters").Disabled(p.period.Peek() == "" && p.series.Peek() == "").OnClick(func() {
				p.period.Set("")
				p.series.Set("")
			})
		},
	}
}

// sortMenu is the menu choosing order o of a grid of albums, showing the
// order chosen, while visible says.
func sortMenu(o albumOrder, albums func() []*library.Album, visible func() bool) barMenu {
	return barMenu{
		label:  func() string { return "Sort by " + o.sort.Get().String() },
		prefix: "Sort by", value: func() string { return o.sort.Get().String() },
		icon: iconSort, shortAt: barSortIcon, visible: visible,
		build: func(m *ui.Menu) {
			for _, s := range albumSorts {
				m.Item(s.String()).Checked(s == o.sort.Peek()).OnClick(func() { o.set(s, albums()) })
			}
		},
	}
}

// coverSizes are the sizes of the album grids' covers: the least width of
// a card, and the name the settings file keeps.
var coverSizes = [...]struct {
	label, saved string
	width        float32
}{
	{"Small", "small", cardWidthSmall},
	{"Medium", "", cardWidthMedium},
	{"Large", "large", cardWidthLarge},
}

// coverSize returns the index in coverSizes of the size chosen, Medium
// for a size the settings file does not know.
func coverSize(saved string) int {
	for i, cs := range coverSizes {
		if cs.saved == saved {
			return i
		}
	}
	return 1
}

// coverSizeMenu is the menu choosing the size of the covers of every album
// grid, which the settings file keeps.
func (a *App) coverSizeMenu() barMenu {
	return barMenu{
		label: func() string { return "Cover size" }, value: func() string { return "" }, icon: iconCovers,
		visible: func() bool { return a.lib.Get() != nil },
		build: func(m *ui.Menu) {
			current := coverSize(a.settings.current.Peek().CoverSize)
			for i, cs := range coverSizes {
				m.Item(cs.label).Checked(i == current).OnClick(func() {
					if err := a.saveSettings(func(st *settings) { st.CoverSize = cs.saved }); err != nil {
						log.Printf("attacca: save settings: %v", err)
					}
				})
			}
		},
	}
}

// gridColumns returns how many cards fit across width DIPs, at least
// minWidth wide and gridGapX apart, and at least gridMinColumns of them,
// and the width that fills the row.
func gridColumns(width, minWidth float32) (cols int, cardWidth float32) {
	cols = max(gridMinColumns, int((width+gridGapX)/(minWidth+gridGapX)))
	return cols, (width - float32(cols-1)*gridGapX) / float32(cols)
}

// gridRow is a row of an album grid: the place of its first album, and the
// IDs of its albums, joined by newlines. A row is made anew only when the
// albums it holds change.
type gridRow struct {
	start int
	ids   string
}

// gridLayout is how an album grid lays out: its columns, 0 until its width
// is known, and the width of a card.
type gridLayout struct {
	cols int
	card float32
}

// cardTextHeight is the height of a card's text: two lines of its name, a
// line of artists and one of the year, whatever it shows.
var cardTextHeight = cardNameLines*typeGridName.line() + cardLineGap + 2*typeSecondary.line()

// gridPlace is where an album grid is scrolled: the album at the start of
// the row at its top, and how far down into the row, which a grid of other
// columns finds as well.
type gridPlace struct {
	id  string
	off float32
}

// albumGrid shows albums in cards of the cover size chosen, a list of rows
// of cards as many across as fit. A visit of a page starts at *place, and
// writes there where it is as it scrolls. The
// grid is one stop of Tab; the arrows move the focus from card to card,
// Up and Down a row at a time, and Home and End to the first and the last
// card, built or not.
func (a *App) albumGrid(albums *ui.Memo[[]*library.Album], place *gridPlace) *ui.ListElement[gridRow, int] {
	width := ui.NewSignal(float32(0))
	layout := ui.NewMemo(func() gridLayout {
		w := width.Get()
		if w == 0 {
			return gridLayout{}
		}
		cols, card := gridColumns(w, coverSizes[coverSize(a.settings.current.Get().CoverSize)].width)
		return gridLayout{cols, card}
	})
	cardW := func() float32 { return layout.Get().card }
	rows := ui.NewMemoFunc(func() []gridRow {
		all, n := albums.Get(), layout.Get().cols
		if n == 0 {
			return nil
		}
		rows := make([]gridRow, 0, (len(all)+n-1)/n)
		for i := 0; i < len(all); i += n {
			ids := make([]string, 0, n)
			for _, al := range all[i:min(i+n, len(all))] {
				ids = append(ids, al.ID)
			}
			rows = append(rows, gridRow{i, strings.Join(ids, "\n")})
		}
		return rows
	}, slices.Equal)

	// The cards built, by album, and the album whose card is to take the
	// focus as it is built.
	cards := map[string]ui.Element{}
	pending := ""
	var list *ui.ListElement[gridRow, int]
	focus := func(k int) {
		all := albums.Peek()
		k = max(0, min(k, len(all)-1))
		list.ScrollTo(k/layout.Peek().cols, 0)
		id := all[k].ID
		if c, ok := cards[id]; ok {
			c.Focus()
		} else {
			pending = id
		}
	}
	list = ui.List(rows, func(r gridRow) int { return r.start }, func(r gridRow, _ ui.ListRow) {
		ui.Row().Style(gridRowLook).Children(func() {
			for j, id := range strings.Split(r.ids, "\n") {
				k := r.start + j
				card := a.albumCard(albums.Peek()[k], cardW)
				card.OnKey(func(ev ui.KeyEvent) bool {
					n, cols := len(albums.Peek()), layout.Peek().cols
					if ev.Mods != 0 {
						return false
					}
					switch ev.Key {
					case ui.KeyLeft:
						focus(max(k-1, 0))
					case ui.KeyRight:
						focus(k + 1)
					case ui.KeyUp:
						if k >= cols {
							focus(k - cols)
						}
					case ui.KeyDown:
						// The card below, or the last from the row above it.
						if k/cols < (n-1)/cols {
							focus(k + cols)
						}
					case ui.KeyHome:
						focus(0)
					case ui.KeyEnd:
						focus(n - 1)
					default:
						return false
					}
					return true
				})
				cards[id] = card
				ui.OnCleanup(func() {
					if cards[id].ID() == card.ID() {
						delete(cards, id)
					}
				})
				if pending == id {
					pending = ""
					card.AutoFocus()
				}
			}
		})
	})
	list.OnWidth(func(w float32) { width.Set(w) })
	list.Style(gridLook).FocusGroup(ui.Horizontal)
	// The rows are as high as a card, and pitch apart.
	pitch := func() float32 { return layout.Peek().card + cardTextGap + cardTextHeight + gridGapY }
	ui.Watch(cardW, func(w, _ float32) { list.RowHeight(w + cardTextGap + cardTextHeight) })

	// The first layout starts where the page was last left; a change of
	// the columns keeps the albums at the top in view.
	start := *place
	scroll := ui.NewScrollState()
	list.TrackScroll(scroll)
	ui.Watch(func() int { return layout.Get().cols }, func(cols, was int) {
		switch {
		case cols == 0:
		case was == 0:
			if i := slices.IndexFunc(albums.Peek(), func(al *library.Album) bool { return al.ID == start.id }); i >= 0 {
				scroll.ScrollTo(0, pagePadding+float32(i/cols)*pitch()+start.off)
			}
		default:
			if first, _ := list.Visible(); first > 0 {
				list.ScrollTo(first*was/cols, s.Start)
			}
			// The rows are made anew: the card with the focus takes it
			// again.
			for id, card := range cards {
				if card.Focused() {
					pending = id
				}
			}
		}
	})
	ui.Watch(scroll.Y, func(y, _ float32) {
		all, cols := albums.Peek(), layout.Peek().cols
		if cols == 0 || len(all) == 0 {
			return
		}
		row := min(int(max(y-pagePadding, 0)/pitch()), (len(all)-1)/cols)
		*place = gridPlace{all[row*cols].ID, y - pagePadding - float32(row)*pitch()}
	})
	return list
}

var (
	gridLook    = s.Of(s.Padding(pagePadding), s.Gap(gridGapY))
	gridRowLook = s.Of(s.Gap(gridGapX), s.Align(s.Start))
)

// albumCoverMatch is the match of a card's cover, which flies to the album
// page as a click opens it: the card's token, unique to its mount.
type albumCoverMatch struct{ token uint64 }

// albumCard shows al in a grid or a row of Home, width DIPs wide: its
// cover, its name on at most two lines, its album artists on one and its
// release year, each cut short where it does not fit and whole in its
// tooltip. Every card is as high as one whose name takes two lines, and
// shows the record of the library shown. A click opens the album, its
// cover flying there from the card; Return opens it at once.
func (a *App) albumCard(al *library.Album, width func() float32) ui.Element {
	id := al.ID
	// The record of the library shown, or al while a refresh that removed
	// it leaves the card in place.
	album := ui.NewMemo(func() *library.Album {
		if l := a.lib.Get(); l != nil {
			if x := l.Album(id); x != nil {
				return x
			}
		}
		return al
	})
	artists := func() string { return strings.Join(creditNames(album.Get().Credits), ", ") }
	year := func() int { return album.Get().Year }
	card := ui.ButtonBase()
	token := card.ID()
	return card.Group().Label(func() string { return album.Get().Name }).
		Style(cardLook, s.Width(width)).
		OnClick(func() { a.openAlbumFrom(token, id) }).
		OnKey(func(ev ui.KeyEvent) bool {
			if ev.Key != ui.KeyEnter || ev.Mods != 0 {
				return false
			}
			a.openAlbum(id)
			return true
		}).
		ContextMenu(func(m *ui.Menu) { a.albumMenu(m, id) }).
		Children(func() {
			ui.Box().Style(cardPlateLook)
			a.albumCell(func() library.Cover { return album.Get().Cover }, width).
				Style(ui.Animate(&ui.Transition{Match: albumCoverMatch{token}, Fly: true, Animation: openAlbumMotion}))
			ui.Column().Style(cardTextLook).Children(func() {
				typeGridName.textOf(func() string { return title(album.Get().Name) }).
					Style(s.TextColor(textPrimary), s.Pretty(true), s.MaxLines(cardNameLines)).
					TooltipTruncated()
				ui.Column().Children(func() {
					typeSecondary.textOf(artists).Style(s.TextColor(textSecondary), s.SingleLine(true)).
						TooltipTruncated().Hidden(func() bool { return artists() == "" })
					typeSecondary.tabularFigures().textOf(func() string { return strconv.Itoa(year()) }).
						Style(s.TextColor(textTertiary)).Hidden(func() bool { return year() == 0 })
				})
			})
		})
}

var (
	cardLook = s.Of(s.Direction(s.Vertical), s.Align(s.Stretch), s.Justify(s.Start),
		s.Radius(radiusCover), s.Cursor(s.CursorPointer))
	// cardPlateLook is the plate behind a card under the pointer, a little
	// larger than it: a hover that shows whatever the cover's colours.
	cardPlateLook = s.Of(s.Position(s.Absolute), s.Insets(-cardHoverInset), s.Radius(radiusPanel),
		s.GroupHover(s.Background(fillHover)), s.GroupPressed(s.Background(s.Transparent)), hoverFade)
	cardTextLook = s.Of(s.Height(cardTextHeight), s.MarginTop(cardTextGap), s.Gap(cardLineGap))

	openAlbumMotion = ui.Animation{Duration: motionOpenAlbum, Ease: motionOpenAlbumEase}
)

// openAlbum shows the album page at once, as the keyboard and links do.
func (a *App) openAlbum(id string) {
	a.showPage("/album/" + url.PathEscape(id))
}

// openAlbumFrom shows the album page, its cover flying there from the card
// whose token is card, as a click on the card does. The card's cover
// showed its match in the frame before; the album page's takes it as the
// page is made (albumPage).
//
// The router reads its Transition on each frame of a page transition and
// ends the transition once it is PageNone, so the grid fades out under the
// album page only while the router keeps PageMatch: until the cover lands.
func (a *App) openAlbumFrom(card uint64, id string) {
	c := ui.Current()
	r := a.nav.Peek()
	if a.cancelLanding != nil {
		a.cancelLanding()
	}
	a.opening = card
	r.Transition, r.Animation = ui.PageMatch, &openAlbumMotion
	a.openAlbum(id)
	ui.Flush()
	a.opening = 0
	a.cancelLanding = c.After(motionOpenAlbum, func() {
		r.Transition, r.Animation = ui.PageNone, nil
		a.cancelLanding = nil
	})
}
