package app

import (
	"cmp"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"golang.org/x/text/unicode/norm"

	"github.com/legibet/attacca/internal/library"
)

// The indexes of composers, performers, genres and labels are set like the
// index of a book: names in the serif, in as many columns as fit, each
// with its number of albums at the column's right edge. Read down one
// column and then the next, a long index is set in blocks no taller than
// the page area, as the pages of a book. A name opens the entry's page.

// indexSort is an order of an index.
type indexSort uint8

const (
	indexByName indexSort = iota
	indexByAlbums
)

func (o indexSort) String() string { return [...]string{"Name", "Number of albums"}[o] }

// performerKinds are the kinds of performer the Performers index filters
// by, those the library has.
var performerKinds = [...]struct {
	kind  library.Kind
	label string
	noun  string // one of the kind, to count them
}{
	{library.Conductor, "Conductors", "conductor"},
	{library.Ensemble, "Ensembles", "ensemble"},
	{library.Soloist, "Soloists", "soloist"},
}

// indexQuery is what an index lists: its order, the kind of performer
// shown, 0 for all, and the text of its filter field.
type indexQuery struct {
	sort indexSort
	kind library.Kind
	text string
}

// indexPage is an index's state, which every visit of the page shares:
// its order, the kind of performer it shows, the text of its filter field,
// and where it was last left.
type indexPage struct {
	sort *ui.Signal[indexSort]
	kind *ui.Signal[library.Kind]
	text *ui.Signal[string]
	// all are the index's entries in the library shown, kinds the kinds of
	// performer they offer to filter by (offeredKinds), and shown the
	// entries listed, in the order chosen.
	all, shown *ui.Memo[[]*library.Facet]
	kinds      *ui.Memo[[]int]
	// top is where the visit shown leaves the index, where a fresh visit
	// starts.
	top indexPlace
}

// indexPlace is where an index is scrolled: the first entry of the block
// at its top, and how far down into the block.
type indexPlace struct {
	key string
	off float32
}

func newIndexPage(lib *ui.Signal[*library.Library], ix *browseIndex) indexPage {
	p := indexPage{
		sort: ui.NewSignal(indexByName),
		kind: ui.NewSignal(library.Kind(0)),
		text: ui.NewSignal(""),
	}
	p.all = ui.NewMemoFunc(func() []*library.Facet {
		if l := lib.Get(); l != nil {
			return ix.facets(l)
		}
		return nil
	}, slices.Equal)
	p.kinds = ui.NewMemoFunc(func() []int { return offeredKinds(p.all.Get()) }, slices.Equal)
	p.shown = ui.NewMemoFunc(func() []*library.Facet {
		all, kind, q := p.all.Get(), p.kind.Get(), library.NewFilter(p.text.Get())
		shown := all
		if kind != 0 || !q.Empty() {
			shown = slices.DeleteFunc(slices.Clone(all), func(f *library.Facet) bool {
				return kind != 0 && !f.Kinds.Has(kind) || !q.MatchesFacet(f)
			})
		}
		if p.sort.Get() == indexByAlbums {
			// The library sorts the entries by name, which stays the order
			// of entries with as many albums.
			shown = slices.Clone(shown)
			slices.SortStableFunc(shown, func(x, y *library.Facet) int { return cmp.Compare(len(y.Albums), len(x.Albums)) })
		}
		return shown
	}, slices.Equal)
	return p
}

// dropKind shows all the performers when lib does not offer the kind
// shown. Main thread.
func (p *indexPage) dropKind(lib *library.Library) {
	kind := p.kind.Peek()
	if !slices.ContainsFunc(offeredKinds(lib.Performers), func(i int) bool { return performerKinds[i].kind == kind }) {
		p.kind.Set(0)
	}
}

// offeredKinds returns the kinds of performer that facets have, as indexes
// of performerKinds, when they have two or more: the kinds the Performers
// page filters by.
func offeredKinds(facets []*library.Facet) []int {
	var has library.Kind
	for _, f := range facets {
		has |= f.Kinds
	}
	var kinds []int
	for i, k := range performerKinds {
		if has.Has(k.kind) {
			kinds = append(kinds, i)
		}
	}
	if len(kinds) < 2 {
		return nil
	}
	return kinds
}

// indexItem is a line of an index's column: an entry, or the letter its
// entries start with.
type indexItem struct {
	key    string // the entry's (facetKey), "" for a letter
	letter string
	// A name longer than a line is set as its first line, and the rest
	// indented under it, as a book's index sets runover lines.
	first, rest string
	albums      int
	at          int  // an entry's place among the entries, in reading order
	lines       int  // the lines it takes
	gap         bool // a blank line comes before it, as before a letter
}

// indexGeometry is the column layout derived from an index's available
// width and the width of its largest album count.
type indexGeometry struct {
	cols                int
	colW, nameW, countW float32
}

// indexMeasure is the entries of an index measured for its width: its
// columns and the items they hold, in reading order.
type indexMeasure struct {
	indexGeometry
	query indexQuery // what it lists
	shown []*library.Facet
	items []indexItem
	keys  []string // the entries, in reading order
}

// indexLayout is an index set in blocks of lines lines at most.
type indexLayout struct {
	*indexMeasure
	lines  int
	blocks []indexBlock
	// blockOf is the block of each entry, by its place among them.
	blockOf []int
}

// indexBlock is a block of an index: its columns, left to right.
type indexBlock [][]indexItem

// blockHeight is the height of a block but the last, which is as high as
// its longest column.
func (l *indexLayout) blockHeight() float32 { return float32(l.lines) * indexLine }

// indexCountWidth returns the width in DIPs of the widest album count in shown.
func indexCountWidth(c *ui.Context, shown []*library.Facet) float32 {
	most := 0
	for _, f := range shown {
		most = max(most, len(f.Albums))
	}
	return c.ShapeText(strconv.Itoa(most), typeSecondary.tabularFigures().style(""), 0).Width
}

// indexGeometryFor computes column count and widths for an index area
// width DIPs wide with countW DIPs reserved for album counts.
func indexGeometryFor(width, countW float32) indexGeometry {
	cols := max(1, int((width+indexColumnGap)/(indexColumnMin+indexColumnGap)))
	colW := min(indexColumnMax, (width-float32(cols-1)*indexColumnGap)/float32(cols))
	return indexGeometry{
		cols:   cols,
		colW:   colW,
		countW: countW,
		nameW:  colW - indexCountGap - countW,
	}
}

// sameIndexMeasure reports whether x and y were measured from the same
// geometry, query, and shown slice.
func sameIndexMeasure(x, y *indexMeasure) bool {
	if x == y {
		return true
	}
	if x == nil || y == nil {
		return false
	}
	return x.indexGeometry == y.indexGeometry &&
		x.query == y.query &&
		len(x.shown) == len(y.shown) &&
		(len(x.shown) == 0 || &x.shown[0] == &y.shown[0])
}

// sameIndexLayout reports whether x and y share the same line budget and
// measurement inputs.
func sameIndexLayout(x, y *indexLayout) bool {
	if x == y {
		return true
	}
	if x == nil || y == nil {
		return false
	}
	return x.lines == y.lines && sameIndexMeasure(x.indexMeasure, y.indexMeasure)
}

// measureIndex measures the entries shown of an index, as q lists them, for
// the derived column geometry geom. widths caches each name's intrinsic
// unwrapped width so names that fit on one line skip shaping on resize.
func measureIndex(c *ui.Context, shown []*library.Facet, q indexQuery, geom indexGeometry, widths map[string]float32) *indexMeasure {
	m := &indexMeasure{
		indexGeometry: geom,
		query:         q,
		shown:         shown,
		items:         make([]indexItem, 0, len(shown)),
		keys:          make([]string, 0, len(shown)),
	}

	letter := ""
	for _, f := range shown {
		if q.sort == indexByName {
			if l := initial(f.SortName); l != letter {
				letter = l
				m.items = append(m.items, indexItem{letter: l, lines: 1})
			}
		}
		key := facetKey(f)
		it := indexItem{key: key, first: f.Name, albums: len(f.Albums), at: len(m.keys), lines: 1}
		w, ok := widths[f.Name]
		if !ok {
			lay := c.ShapeText(f.Name, typeIndexName.style(f.Name), 0)
			if len(lay.Lines) > 1 {
				w = float32(math.Inf(1))
			} else {
				w = lay.Width
			}
			if widths != nil {
				widths[f.Name] = w
			}
		}
		if w > geom.nameW {
			lay := c.ShapeText(f.Name, typeIndexName.style(f.Name), geom.nameW)
			if len(lay.Lines) > 1 {
				l0 := lay.Lines[0]
				first := strings.TrimSpace(string(lay.Runes[l0.Start:l0.End]))
				rest := strings.TrimSpace(string(lay.Runes[l0.End:]))
				if first != "" {
					it.first, it.rest = first, rest
					if it.rest != "" {
						it.lines += textLines(c, it.rest, geom.nameW-indexRunoverIndent)
					}
				}
			}
		}
		m.items = append(m.items, it)
		m.keys = append(m.keys, key)
	}
	return m
}

// textLines returns how many lines a name takes width DIPs wide.
func textLines(c *ui.Context, name string, width float32) int {
	return max(1, len(c.ShapeText(name, typeIndexName.style(name), width).Lines))
}

// initial returns the letter an index files a name under: its first
// letter without accents, in upper case, or "#" for a name that starts
// with anything else, as a figure or a character of a script without
// capitals.
func initial(name string) string {
	r, _ := utf8.DecodeRuneInString(norm.NFD.String(name))
	if unicode.IsLetter(r) && unicode.ToUpper(r) != unicode.ToLower(r) {
		return string(unicode.ToUpper(r))
	}
	return "#"
}

// layoutIndex sets m in blocks of at most lines lines.
func layoutIndex(m *indexMeasure, lines int) *indexLayout {
	l := &indexLayout{indexMeasure: m, lines: lines, blocks: flowIndex(m.items, m.cols, lines)}
	for i, b := range l.blocks {
		for _, col := range b {
			for _, it := range col {
				if it.key != "" {
					l.blockOf = append(l.blockOf, i)
				}
			}
		}
	}
	return l
}

// flowIndex sets items in blocks of cols columns, each at most lines lines
// long, read down one column and then the next. The last block is
// balanced: its columns are as short as hold what is left.
func flowIndex(items []indexItem, cols, lines int) []indexBlock {
	var blocks []indexBlock
	for len(items) > 0 {
		total := 0
		for _, it := range items {
			total += it.lines
			if it.key == "" {
				total++
			}
		}
		n := lines
		if total < cols*lines {
			n = max(1, (total+cols-1)/cols)
		}
		block, used := fillColumns(items, cols, n)
		for used < len(items) && n < lines {
			n++
			block, used = fillColumns(items, cols, n)
		}
		blocks = append(blocks, block)
		items = items[used:]
	}
	return blocks
}

// fillColumns fills up to cols columns of n lines with items, in order,
// and returns them and how many items they hold. A letter has a blank line
// before it, except at the top of a column, and stays in the column of its
// first entry. An item longer than a column takes one of its own.
func fillColumns(items []indexItem, cols, n int) (indexBlock, int) {
	var block indexBlock
	i := 0
	for len(block) < cols && i < len(items) {
		var col []indexItem
		used := 0
		for i < len(items) {
			it := items[i]
			it.gap = it.key == "" && len(col) > 0
			need := it.lines
			if it.gap {
				need++
			}
			if it.key == "" && i+1 < len(items) {
				need += items[i+1].lines
			}
			if len(col) > 0 && used+need > n {
				break
			}
			col = append(col, it)
			used += it.lines
			if it.gap {
				used++
			}
			i++
		}
		block = append(block, col)
	}
	return block, i
}

// firstEntry returns the key of the first entry of a block.
func (b indexBlock) firstEntry() string {
	for _, col := range b {
		for _, it := range col {
			if it.key != "" {
				return it.key
			}
		}
	}
	return ""
}

// indexView is the page of index ix, in a page area width DIPs wide.
func (a *App) indexView(ix int, width *ui.Memo[float32]) {
	p := &a.indexes[ix]
	noun := func() string {
		for _, k := range performerKinds {
			if k.kind == p.kind.Get() {
				return k.noun
			}
		}
		return browseIndexes[ix].noun
	}
	bar := pageBar{
		title: func() string { return browseIndexes[ix].title },
		detail: func() string {
			if a.lib.Get() == nil {
				return ""
			}
			return plural(len(p.shown.Get()), noun())
		},
		filter:      p.text,
		filterShown: func() bool { return a.hasFilterField(browseIndexes[ix].path) },
	}
	if ix == ixPerformers {
		bar.menus = append(bar.menus, p.kindMenu())
	}
	bar.menus = append(bar.menus, a.indexSortMenu(p))
	a.page(bar, func() {
		// What the page shows: the index, or why not, and for no match
		// the noun of the entries.
		type showing struct {
			st   int
			noun string
		}
		const (
			indexShown = iota
			noEntries
			noMatch
		)
		state := ui.NewMemo(func() showing {
			switch {
			case len(p.shown.Get()) > 0:
				return showing{st: indexShown}
			case len(p.all.Get()) == 0:
				return showing{st: noEntries}
			}
			return showing{noMatch, noun()}
		})
		a.indexList(ix, width).Style(s.Grow(1), s.MinHeight(0)).Hidden(func() bool { return state.Get().st != indexShown })
		ui.DynamicOn(state.Get, func(sh showing) {
			switch sh.st {
			case noEntries:
				n := browseIndexes[ix].noun
				message("No "+n+"s", "No album in the library names a "+n+".")
			case noMatch:
				noMatchMessage(sh.noun+"s", p.text.Get)
			}
		})
	})
}

// indexBlockRef is a block of an index's list: the layout it is of and
// its place there. A layout set anew makes the blocks anew.
type indexBlockRef struct {
	layout *indexLayout
	i      int
}

// indexList shows the entries of index ix, width DIPs wide less the page's
// padding, in blocks as high as the window leaves the page area. A visit
// of the page starts where the index was last left, and writes there
// where it is as it scrolls. The index is one stop of Tab; Up and Down
// move the focus through the entries in the order they are read, and Home
// and End to the first and the last entry, built or not.
func (a *App) indexList(ix int, width *ui.Memo[float32]) *ui.ListElement[indexBlockRef, int] {
	c := ui.Current()
	p := &a.indexes[ix]
	countW := ui.NewMemo(func() float32 {
		return indexCountWidth(c, p.shown.Get())
	})
	geom := ui.NewMemo(func() indexGeometry {
		return indexGeometryFor(width.Get()-2*pagePadding, countW.Get())
	})
	// widths caches each facet name's unwrapped width for the current library
	// snapshot of this index; replacing p.all drops stale entries.
	widths := ui.NewMemoFunc(func() map[string]float32 {
		return make(map[string]float32, len(p.all.Get()))
	}, func(_, _ map[string]float32) bool { return false })
	measure := ui.NewMemoFunc(func() *indexMeasure {
		q := indexQuery{p.sort.Get(), p.kind.Get(), p.text.Get()}
		return measureIndex(c, p.shown.Get(), q, geom.Get(), widths.Get())
	}, sameIndexMeasure)
	lines := ui.NewMemo(func() int {
		area := c.Size().Get().Height - topBarHeight - playerBarHeight - 2*pagePadding
		return max(indexMinLines, int(area/indexLine))
	})
	layout := ui.NewMemoFunc(func() *indexLayout {
		return layoutIndex(measure.Get(), lines.Get())
	}, sameIndexLayout)
	blocks := ui.NewMemoFunc(func() []indexBlockRef {
		l := layout.Get()
		refs := make([]indexBlockRef, len(l.blocks))
		for i := range refs {
			refs[i] = indexBlockRef{l, i}
		}
		return refs
	}, slices.Equal)

	// The blocks and the entries built, by place and by key, and the
	// entry that is to take the focus as it is built.
	rows := map[int]ui.Element{}
	entries := map[string]ui.Element{}
	pending := ""
	var list *ui.ListElement[indexBlockRef, int]
	focus := func(k int) {
		l := layout.Peek()
		k = max(0, min(k, len(l.keys)-1))
		list.ScrollTo(l.blockOf[k], 0)
		key := l.keys[k]
		if e, ok := entries[key]; ok {
			e.Focus()
		} else {
			pending = key
		}
	}
	keys := func(k int) func(ui.KeyEvent) bool {
		return func(ev ui.KeyEvent) bool {
			if ev.Mods != 0 {
				return false
			}
			switch ev.Key {
			case ui.KeyUp:
				focus(k - 1)
			case ui.KeyDown:
				focus(k + 1)
			case ui.KeyHome:
				focus(0)
			case ui.KeyEnd:
				focus(len(layout.Peek().keys) - 1)
			default:
				return false
			}
			return true
		}
	}
	list = ui.List(blocks, func(r indexBlockRef) int { return r.i }, func(r indexBlockRef, _ ui.ListRow) {
		l := r.layout
		row := ui.Row().Style(indexBlockLook)
		if r.i < len(l.blocks)-1 {
			row.Style(s.Height(l.blockHeight()))
		}
		rows[r.i] = row
		ui.OnCleanup(func() {
			if rows[r.i].ID() == row.ID() {
				delete(rows, r.i)
			}
		})
		row.Children(func() {
			for _, col := range l.blocks[r.i] {
				ui.Column().Style(s.Width(l.colW), s.NoShrink(true)).Children(func() {
					for _, it := range col {
						if it.key == "" {
							letter := typeIndexLetter.text(it.letter).Style(indexLetterLook)
							if it.gap {
								letter.Style(indexGapLook)
							}
							continue
						}
						e := a.indexEntry(ix, it, l).OnKey(keys(it.at))
						entries[it.key] = e
						ui.OnCleanup(func() {
							if entries[it.key].ID() == e.ID() {
								delete(entries, it.key)
							}
						})
						if pending == it.key {
							pending = ""
							e.AutoFocus()
						}
					}
				})
			}
		})
	})
	list.Style(indexListLook).FocusGroup(ui.Vertical)
	// The blocks but the last are as high, which the list takes the blocks
	// it has not measured to be: a block's place is known before it is
	// built. The last ends where its longest column does.
	ui.Watch(func() float32 { return layout.Get().blockHeight() }, func(h, _ float32) { list.EstimatedRowHeight(h) })

	// The first layout starts where the index was last left; a new order,
	// kind or text shows it from its top, and a layout of other columns
	// or blocks keeps the entry at the top in view, and the focus on the
	// entry that had it.
	start := p.top
	scroll := ui.NewScrollState()
	list.TrackScroll(scroll)
	ui.WatchFunc(layout.Get, func(l, was *indexLayout) {
		switch {
		case was == nil:
			if k := slices.Index(l.keys, start.key); k >= 0 {
				// Nothing is measured yet: the blocks above are as high as
				// the list takes them to be.
				scroll.ScrollTo(0, float32(l.blockOf[k])*(l.blockHeight()+indexBlockGap)+start.off)
			}
		case l.query != was.query:
			list.ScrollTo(0, s.Start)
		default:
			if first, _ := list.Visible(); first > 0 && first < len(was.blocks) {
				if k := slices.Index(l.keys, was.blocks[first].firstEntry()); k >= 0 {
					list.ScrollTo(l.blockOf[k], s.Start)
				}
			}
			for key, e := range entries {
				if e.Focused() && slices.Contains(l.keys, key) {
					pending = key
				}
			}
		}
	}, sameIndexLayout)
	// The place is read from the block at the top as it shows, as the
	// scroll offset counts the blocks above it as the list estimates them.
	ui.Watch(scroll.Y, func(_, _ float32) {
		l := layout.Peek()
		first, _ := list.Visible()
		if row, ok := rows[first]; ok && first < len(l.blocks) {
			off := list.LayoutBounds().Y + pagePadding - row.LayoutBounds().Y
			p.top = indexPlace{l.blocks[first].firstEntry(), max(off, 0)}
		}
	})
	return list
}

// indexEntry is an entry of index ix laid out in l: its name, and its
// number of albums at the column's right edge. It opens the entry's page;
// under the pointer, its name is underlined.
func (a *App) indexEntry(ix int, it indexItem, l *indexLayout) ui.Element {
	line := ui.NewAnimatedColor(textPrimary.Alpha(0), ui.Animation{Duration: motionHoverReveal, Ease: motionHoverRevealEase})
	name := func(str string) ui.Element {
		return typeIndexName.text(str).Style(indexNameLook, s.DecorationColor(line.Get))
	}
	path := entryPath(ix, it.key)
	b := ui.ButtonBase()
	if it.gap {
		b.Style(indexGapLook)
	}
	return b.Label(strings.TrimSpace(it.first + " " + it.rest)).Style(indexEntryLook).
		OnHover(func(in bool) {
			if in {
				line.Set(textPrimary)
			} else {
				line.Set(textPrimary.Alpha(0))
			}
		}).
		OnClick(func() { a.showPage(path) }).
		Children(func() {
			ui.Column().Style(s.Width(l.nameW), s.NoShrink(true)).Children(func() {
				name(it.first)
				if it.rest != "" {
					name(it.rest).Style(s.MarginStart(indexRunoverIndent))
				}
			})
			typeSecondary.tabularFigures().text(strconv.Itoa(it.albums)).
				Style(indexCountLook, s.Width(l.countW))
		})
}

var (
	typeIndexLetter = typeCaption.withWeight(weightSemibold)

	indexListLook   = s.Of(s.Padding(pagePadding), s.Gap(indexBlockGap))
	indexBlockLook  = s.Of(s.Gap(indexColumnGap), s.Align(s.Start))
	indexGapLook    = s.MarginTop(indexLine)
	indexLetterLook = s.Of(s.TextColor(textTertiary), s.FixedLineHeight(indexLine))
	indexEntryLook  = s.Of(s.Direction(s.Horizontal), s.Align(s.Baseline), s.Gap(indexCountGap),
		s.Cursor(s.CursorPointer), s.Radius(radiusControl))
	indexNameLook  = s.Of(s.TextColor(textPrimary), s.FixedLineHeight(indexLine), s.Underline(true))
	indexCountLook = s.Of(s.TextColor(textTertiary), s.FixedLineHeight(indexLine), s.TextAlign(s.End))
)

// kindMenu is the Performers page's menu choosing the kind of performer
// shown, from those the library offers, shown while it offers two or
// more. Where room is short, "All" follows the page's title.
func (p *indexPage) kindMenu() barMenu {
	const all = "All performers"
	value := func() string {
		for _, k := range performerKinds {
			if k.kind == p.kind.Get() {
				return k.label
			}
		}
		return all
	}
	return barMenu{
		label: value, value: value, icon: iconFilter, shortAt: barShortFilters, short: "All",
		on:      func() bool { return p.kind.Get() != 0 },
		visible: func() bool { return len(p.kinds.Get()) > 0 },
		build: func(m *ui.Menu) {
			m.Item(all).Checked(p.kind.Peek() == 0).OnClick(func() { p.kind.Set(0) })
			m.Separator()
			for _, i := range p.kinds.Peek() {
				k := performerKinds[i]
				m.Item(k.label).Checked(p.kind.Peek() == k.kind).OnClick(func() { p.kind.Set(k.kind) })
			}
		},
	}
}

// indexSortMenu is the menu choosing the order of an index, showing the
// order chosen.
func (a *App) indexSortMenu(p *indexPage) barMenu {
	return barMenu{
		label:  func() string { return "Sort by " + p.sort.Get().String() },
		prefix: "Sort by", value: func() string { return p.sort.Get().String() },
		icon: iconSort, shortAt: barSortIcon,
		visible: func() bool { return a.lib.Get() != nil },
		build: func(m *ui.Menu) {
			for _, o := range []indexSort{indexByName, indexByAlbums} {
				m.Item(o.String()).Checked(o == p.sort.Peek()).OnClick(func() { p.sort.Set(o) })
			}
		},
	}
}
