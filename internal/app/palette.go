package app

import (
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/legibet/attacca/internal/library"
)

// The command palette searches the library as the user types: a panel
// near the top of the window, with the field over the results, grouped by
// kind. It is driven from the keyboard: Up and Down move the selection,
// Enter opens the result's page and Cmd+Enter plays it. The selected
// result shows buttons for Play, Play next and Add to queue, and the
// pointer selects what it moves over. Nothing in it animates.

// paletteState is the command palette's state, which outlasts its panel:
// the query stays for the next time it opens.
type paletteState struct {
	open  *ui.Signal[bool]
	query *ui.Signal[string]
	// results are what the query finds in the library shown.
	results *ui.Memo[[]library.SearchResult]
	// sel is the index of the result selected, which typing returns to
	// the first, and selected that index within the results.
	sel      *ui.Signal[int]
	selected *ui.Memo[int]
}

func newPalette(lib *ui.Signal[*library.Library]) paletteState {
	p := paletteState{open: ui.NewSignal(false), query: ui.NewSignal(""), sel: ui.NewSignal(0)}
	p.results = ui.NewMemoFunc(func() []library.SearchResult {
		if l := lib.Get(); l != nil {
			return l.Search(p.query.Get(), palettePerKind)
		}
		return nil
	}, slices.Equal)
	p.selected = ui.NewMemo(func() int { return max(0, min(p.sel.Get(), len(p.results.Get())-1)) })
	return p
}

// openPalette shows the palette, its field holding the last query, all of
// it selected, so that typing replaces it.
func (a *App) openPalette() { a.palette.open.Set(true) }

// paletteItem is a row of the results: the result i of the results, or
// the heading of the kind of the result i, which starts it.
type paletteItem struct {
	heading bool
	i       int
	r       library.SearchResult
}

// paletteItems lays out results as rows, a heading over each kind.
func paletteItems(results []library.SearchResult) []paletteItem {
	var items []paletteItem
	for i, r := range results {
		if i == 0 || r.Kind != results[i-1].Kind {
			items = append(items, paletteItem{heading: true, i: i, r: library.SearchResult{Kind: r.Kind}})
		}
		items = append(items, paletteItem{i: i, r: r})
	}
	return items
}

var (
	paletteLook = s.Of(s.Width(paletteWidth), s.Background(raised), s.Radius(radiusPanel),
		s.BorderWidth(1), s.BorderColor(hairline), s.Overflow(s.Clip),
		s.Shadow(s.BoxShadow{Y: panelShadowY, Blur: panelShadowBlur, Spread: panelShadowSpread, Color: panelShadow}))
	paletteRowLook = s.Of(s.Padding(paletteRowPadding, space2), s.Gap(space3), s.Align(s.Center), s.Radius(radiusControl))
	paletteTile    = s.Of(s.Width(paletteThumbSize), s.Height(paletteThumbSize), s.NoShrink(true), s.Radius(radiusThumb),
		s.Background(fillField), s.Justify(s.Center), s.Align(s.Center))
)

// commandPalette builds the palette while it is open: a raised panel near
// the top of the window, over the window without dimming it. A click
// outside or Escape closes it.
func (a *App) commandPalette() {
	c := ui.Current()
	p := &a.palette
	ui.DialogBase(p.open, func(back, panel ui.Element) {
		back.Style(s.Justify(s.Start), s.PaddingTop(paletteTop))
		a.spacePlays(panel).Label("Search").Style(paletteLook, s.MaxHeight(func() float32 {
			return c.Size().Get().Height - paletteTop - playerBarHeight - paletteBottom
		}))
		items := ui.NewMemoFunc(func() []paletteItem { return paletteItems(p.results.Get()) }, slices.Equal)
		// rows are the rows of the results, by index, as last made.
		rows := map[int]ui.Element{}
		// move selects the result i, and brings it into view.
		move := func(i int) {
			results := p.results.Peek()
			if len(results) == 0 {
				return
			}
			i = max(0, min(i, len(results)-1))
			p.sel.Set(i)
			rows[i].ScrollIntoView(ui.ScrollIntoViewOptions{})
		}
		panel.Children(func() {
			ui.Row().Style(s.Height(paletteFieldHeight), s.NoShrink(true), s.PaddingX(space4), s.Gap(space3), s.Align(s.Center)).
				Children(func() {
					iconOf(iconSearch, iconSize).Style(s.TextColor(textTertiary))
					in := ui.TextInputBase(p.query)
					in.Placeholder("Search albums, works, people and tracks").
						OnChange(func() { p.sel.Set(0) }).
						OnTextKey(func(k ui.TextKey) bool {
							switch {
							case k.Key == ui.KeyDown && k.Mods == 0:
								move(p.selected.Peek() + 1)
							case k.Key == ui.KeyUp && k.Mods == 0:
								move(p.selected.Peek() - 1)
							case k.Key == ui.KeyEnter && (k.Mods == 0 || k.Mods == ui.Cmd):
								if results := p.results.Peek(); len(results) > 0 {
									if r := results[p.selected.Peek()]; k.Mods == ui.Cmd {
										a.playResult(r)
									} else {
										a.openResult(r)
									}
								}
							default:
								return false
							}
							return true
						})
					in.Label("Search").Style(typeQuery.look, s.TextColor(textPrimary), s.PlaceholderColor(textTertiary),
						s.CaretColor(textPrimary), s.SelectionColor(textSelection), s.Grow(1), s.Shrink(1), s.MinWidth(0))
					in.Focus()
					in.SetTextSelection(0, utf8.RuneCountInString(p.query.Peek()))
				})
			// The field alone while it is empty.
			ui.Show(func() bool { return strings.TrimSpace(p.query.Get()) != "" }, func() {
				ui.Box().Style(s.Height(1), s.NoShrink(true)).Draw(rule(edgeTop))
				ui.Show(func() bool { return len(p.results.Get()) == 0 }, func() {
					typeBody.textOf(func() string { return "No results for “" + strings.TrimSpace(p.query.Get()) + "”" }).
						Style(s.TextColor(textSecondary), s.Padding(space4))
				}, func() {
					ui.ScrollView().Label("Results").Style(s.Shrink(1), s.MinHeight(0), s.Padding(space1, space2, space2, space2)).
						Children(func() {
							ui.For(items, func(it paletteItem) paletteItem { return it }, func(it paletteItem) {
								if it.heading {
									top := float32(space3)
									if it.i == 0 {
										top = space2
									}
									typeCaption.withWeight(weightSemibold).text(resultKinds[it.r.Kind]).
										Style(s.TextColor(textTertiary), s.Padding(top, space2, space1, space2))
									return
								}
								rows[it.i] = a.paletteRow(it)
							})
						})
					// What the keys do, at the foot.
					ui.Row().Style(s.NoShrink(true), s.Gap(space4), s.Padding(space2, space4)).Draw(rule(edgeTop)).
						Children(func() {
							typeCaption.text("↩ Open").Style(s.TextColor(textTertiary))
							typeCaption.text(keyText("↩") + " Play").Style(s.TextColor(textTertiary))
						})
				})
			})
		})
	})
}

// resultKinds name the groups of results.
var resultKinds = [...]string{
	library.SearchComposer:  "Composers",
	library.SearchPerformer: "Performers",
	library.SearchAlbum:     "Albums",
	library.SearchWork:      "Works",
	library.SearchLabel:     "Labels",
	library.SearchTrack:     "Tracks",
}

// resultButtons are the selected result's actions, as icon buttons
// resultButtonsGap apart.
var resultButtons = [...]struct {
	icon  *ui.SVG
	label string
}{
	{iconPlayResult, "Play"},
	{iconPlayNext, "Play next"},
	{iconAddToQueue, "Add to queue"},
}

const resultButtonsGap = space1 / 2

// paletteRow is a result: the cover of its album, or an icon for a person
// or a label, its name over a line that tells it apart, and while it is
// selected the buttons that play it. A click opens it. It returns the
// row's element.
func (a *App) paletteRow(it paletteItem) ui.Element {
	c := ui.Current()
	p := &a.palette
	r := it.r
	on := func() bool { return p.selected.Get() == it.i }
	// The text shortens at words and whole names to fit beside the thumb
	// and, on the selected row, the buttons.
	fits := func(t textStyle) func(string) bool {
		width := float32(paletteWidth - 2 - 4*space2 - paletteThumbSize - space3) // less the border and paddings
		if on() {
			width -= space3 + float32(len(resultButtons)*controlHeight+(len(resultButtons)-1)*resultButtonsGap)
		}
		return func(str string) bool { return c.ShapeText(str, t.style(str), 0).Width <= width }
	}
	full, _ := resultText(r, func(string) bool { return true })
	detail := func() string {
		_, d := resultText(r, fits(typeSecondary))
		return d
	}
	return ui.Row().Label(full).Style(paletteRowLook, s.When(on, s.Background(fillSelected))).AccessSelected(on).
		// The pointer selects what it moves over; a row scrolled under a
		// resting pointer stays as it is.
		OnPointerMove(func(_, _ float32) { p.sel.Set(it.i) }).
		OnClick(func() { a.openResult(r) }).
		Children(func() {
			if r.Album != nil {
				a.albumThumb(func() library.Cover { return r.Album.Cover }, paletteThumbSize).Style(s.NoShrink(true))
			} else {
				icon := iconComposers
				switch r.Kind {
				case library.SearchPerformer:
					icon = iconPerformers
				case library.SearchLabel:
					icon = iconLabels
				}
				ui.Box().Style(paletteTile).Children(func() {
					iconOf(icon, iconSize).Style(s.TextColor(textTertiary))
				})
			}
			ui.Column().Style(s.Grow(1), s.Shrink(1), s.MinWidth(0)).Children(func() {
				typeGridName.textOf(func() string { return shortenAtWord(full, fits(typeGridName)) }).
					Style(s.TextColor(textPrimary), s.SingleLine(true))
				typeSecondary.textOf(detail).Style(s.TextColor(textSecondary), s.SingleLine(true)).
					Hidden(func() bool { return detail() == "" })
			})
			ui.Show(on, func() {
				own, _, _ := resultTracks(r)
				actions := [len(resultButtons)]func(){
					func() { a.playResult(r) },
					func() { a.playNext(own) },
					func() { a.addToQueue(own) },
				}
				// Play next and Add to queue leave the focus in the field,
				// and the palette open.
				ui.Row().Style(s.NoShrink(true), s.Gap(resultButtonsGap)).Children(func() {
					for i, b := range resultButtons {
						iconButton(b.icon, iconSize, b.label).Style(s.TextColor(textSecondary)).Tooltip(b.label).
							KeepFocus().OnClick(actions[i])
					}
				})
			})
		})
}

// shortenAtWord returns s, or when it does not fit, as many of its first
// words as fit followed by an ellipsis. Text without spaces, as Chinese
// is, stays whole for the line to cut.
func shortenAtWord(s string, fits func(string) bool) string {
	if fits(s) {
		return s
	}
	for i := strings.LastIndexByte(s, ' '); i > 0; i = strings.LastIndexByte(s[:i], ' ') {
		if t := strings.TrimRight(s[:i], " ,;:–-") + "…"; fits(t) {
			return t
		}
	}
	return s
}

// resultText returns a result's name and the line under it, which tells
// apart results of the same name: an album's artists and year, a work's
// composers, performers and recording years, a person's roles and albums.
// The line's list of artists or roles names as many as fits, at least
// one, and counts the rest; when one does not fit, the line leaves out
// the composer of a work or the work of a track.
func resultText(r library.SearchResult, fits func(string) bool) (name, detail string) {
	var before, list, after []string
	add := func(parts *[]string, s string) {
		if s != "" {
			*parts = append(*parts, s)
		}
	}
	switch r.Kind {
	case library.SearchAlbum:
		name = r.Album.Name
		list = creditNames(r.Album.Credits)
		if r.Album.Year > 0 {
			add(&after, strconv.Itoa(r.Album.Year))
		}
	case library.SearchWork:
		g := r.Group
		name = g.Work
		add(&before, composersLine(g.Tracks[0].Composers))
		list = creditNames(g.Credits)
		add(&after, g.Recorded.String())
	case library.SearchTrack:
		t := r.Track
		name = t.Title
		if t.Work != "" && t.Movement != "" {
			name = t.Movement
			add(&before, t.Work)
		}
		list = creditNames(t.Credits)
		add(&after, t.Recorded.String())
	default:
		f := r.Facet
		name = f.Name
		list = f.Roles
		add(&after, plural(len(f.Albums), "album"))
	}
	line := func(lead []string, n int) string {
		parts := slices.Clone(lead)
		if len(list) > 0 {
			parts = append(parts, joinNames(list, n))
		}
		return strings.Join(append(parts, after...), " · ")
	}
	// Shorter lines name fewer of the list, then leave out what comes
	// before it, which recordings of one work share.
	for _, lead := range [][]string{before, nil} {
		for n := min(len(list), paletteNames); n >= min(len(list), 1); n-- {
			if detail = line(lead, n); fits(detail) {
				return name, detail
			}
		}
	}
	return name, detail
}

// resultTracks returns the tracks a result stands for, which Play next
// and Add to queue take, and the queue that Play gives, playing from
// start. A work and a track play their album from where they start, as on
// the album page; a person and a label play their albums, newest first,
// as their pages list them.
func resultTracks(r library.SearchResult) (own, queue []*library.Track, start int) {
	switch r.Kind {
	case library.SearchAlbum:
		return r.Album.Tracks, r.Album.Tracks, 0
	case library.SearchWork:
		return r.Group.Tracks, r.Album.Tracks, slices.Index(r.Album.Tracks, r.Group.Tracks[0])
	case library.SearchTrack:
		return []*library.Track{r.Track}, r.Album.Tracks, slices.Index(r.Album.Tracks, r.Track)
	}
	albums := slices.Clone(r.Facet.Albums)
	library.SortByYear(albums)
	var tracks []*library.Track
	for _, al := range albums {
		tracks = append(tracks, al.Tracks...)
	}
	return tracks, tracks, 0
}

// playResult replaces the queue with what a result stands for, and closes
// the palette.
func (a *App) playResult(r library.SearchResult) {
	_, queue, start := resultTracks(r)
	a.playTracks(queue, start)
	a.palette.open.Set(false)
}

// openResult opens a result's page, and closes the palette: the album of
// an album, a work or a track, there brought into view, and the page of a
// person or a label.
func (a *App) openResult(r library.SearchResult) {
	a.palette.open.Set(false)
	switch r.Kind {
	case library.SearchAlbum:
		a.showAlbum(r.Album.ID, "")
	case library.SearchWork:
		a.showAlbum(r.Album.ID, r.Group.Tracks[0].ID)
	case library.SearchTrack:
		a.showAlbum(r.Album.ID, r.Track.ID)
	case library.SearchComposer:
		a.showPage(entryPath(ixComposers, facetKey(r.Facet)))
	case library.SearchPerformer:
		a.showPage(entryPath(ixPerformers, facetKey(r.Facet)))
	case library.SearchLabel:
		a.showPage(entryPath(ixLabels, facetKey(r.Facet)))
	}
}
