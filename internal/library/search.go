package library

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// SearchKind is the kind of thing a search result names. The kinds are
// in the order the command palette groups them.
type SearchKind uint8

const (
	SearchComposer SearchKind = iota
	SearchPerformer
	SearchAlbum
	SearchWork
	SearchLabel
	SearchTrack
	searchKinds
)

// SearchResult is one match of Search.
type SearchResult struct {
	Kind SearchKind
	// Album is the album of an album, a work or a track.
	Album *Album
	// Group is a work's first group on Album.
	Group *WorkGroup
	Track *Track
	// Facet is a composer, a performer or a label.
	Facet *Facet
}

// searchIndex holds the names Search matches, folded once per library.
type searchIndex [searchKinds][]searchEntry

type searchEntry struct {
	// name is the folded name: its words in lower case without accents,
	// one space apart. sortName is a person's folded sort name, when it
	// differs.
	name, sortName string
	// work is a track's folded work name: a track whose work matches is
	// left to the work's result.
	work string
	// length counts the runes of the name as shown, for ranking.
	length int
	// initials has a bit for the first byte of each word of the names,
	// which rules most names out before they are searched.
	initials uint64
	result   SearchResult
}

// buildSearch folds the names of everything Search finds: albums, the
// works of each album (once per album), composers, performers, labels and
// tracks.
func (l *Library) buildSearch() {
	ix := &l.search
	add := func(kind SearchKind, name string, r SearchResult) *searchEntry {
		r.Kind = kind
		folded := foldName(name)
		ix[kind] = append(ix[kind], searchEntry{name: folded, length: utf8.RuneCountInString(name), initials: initials(folded), result: r})
		return &ix[kind][len(ix[kind])-1]
	}
	for _, a := range l.Albums {
		add(SearchAlbum, a.Name, SearchResult{Album: a})
		works := map[string]string{} // work name to its folded name
		for _, g := range a.Groups {
			if _, seen := works[g.Work]; seen || g.Work == "" {
				continue
			}
			works[g.Work] = add(SearchWork, g.Work, SearchResult{Album: a, Group: g}).name
		}
		for _, t := range a.Tracks {
			// A track of a work is found by the work and its movement,
			// rather than by a title that may name the composer too.
			name := t.Title
			if t.Work != "" {
				name = t.Work + " " + t.Movement
			}
			add(SearchTrack, name, SearchResult{Album: a, Track: t}).work = works[t.Work]
		}
	}
	for kind, facets := range map[SearchKind][]*Facet{SearchComposer: l.Composers, SearchPerformer: l.Performers, SearchLabel: l.Labels} {
		for _, f := range facets {
			folded, init := f.filterName, f.filterInitials
			if !f.filterFolded {
				folded = foldName(f.Name)
				init = initials(folded)
			}
			e := searchEntry{
				name:     folded,
				length:   utf8.RuneCountInString(f.Name),
				initials: init,
				result:   SearchResult{Kind: kind, Facet: f},
			}
			if f.SortName != f.Name {
				if s := foldName(f.SortName); s != e.name {
					e.sortName = s
					e.initials |= initials(s)
				}
			}
			ix[kind] = append(ix[kind], e)
		}
	}
}

// Search finds what the query names in the library, at most perKind
// results of each kind, grouped by kind in the order of SearchKind.
//
// Case and accents are ignored. Every word of the query must match the
// start of a word of the name, except that a word in a script written
// without spaces, as Chinese or Japanese, matches anywhere in it. A
// person's sort name matches as the name does. A track's name is its work
// and its movement, or its title when it has no work; a track is left out
// when its work matches, as the work stands for it.
//
// Within a kind, a name that starts with the query comes before one where
// it starts a later word, then shorter names before longer, then the
// library's order: albums by name, and an album's works and tracks in
// album order.
func (l *Library) Search(query string, perKind int) []SearchResult {
	q := newSearchQuery(query)
	if len(q.words) == 0 || perKind <= 0 {
		return nil
	}
	var out []SearchResult
	for kind := range searchKinds {
		var best []ranked // the best so far, best first
		for i := range l.search[kind] {
			e := &l.search[kind][i]
			if e.initials&q.initials != q.initials {
				continue
			}
			if !q.matches(e.name) && (e.sortName == "" || !q.matches(e.sortName)) {
				continue
			}
			if e.work != "" && q.matches(e.work) {
				continue
			}
			r := ranked{entry: e, later: !q.starts(e.name) && (e.sortName == "" || !q.starts(e.sortName))}
			if len(best) == perKind && !r.before(best[perKind-1]) {
				continue
			}
			// After the matches that rank as high, which came first.
			at, _ := slices.BinarySearchFunc(best, r, func(x, y ranked) int {
				if y.before(x) {
					return 1
				}
				return -1
			})
			if len(best) == perKind {
				best = best[:perKind-1]
			}
			best = slices.Insert(best, at, r)
		}
		for _, r := range best {
			out = append(out, r.entry.result)
		}
	}
	return out
}

// ranked is a match with what ranks it. Matches are found in the library's
// order, so that an equal rank keeps them in it.
type ranked struct {
	entry *searchEntry
	// later reports that the query starts a later word of the name, not
	// the name itself.
	later bool
}

func (x ranked) before(y ranked) bool {
	if x.later != y.later {
		return !x.later
	}
	return x.entry.length < y.entry.length
}

// searchQuery is a query folded as names are.
type searchQuery struct {
	words []string
	// spaced holds each word but those matched anywhere with a space
	// before it, to find it at the start of a later word.
	spaced []string
	// joined is the folded query, to find a name that starts with it.
	joined string
	// initials are those a name must have: the first bytes of the words
	// matched at the start of a word.
	initials uint64
}

func newSearchQuery(s string) searchQuery {
	q := searchQuery{joined: foldName(s)}
	if q.joined == "" {
		return q
	}
	q.words = strings.Split(q.joined, " ")
	q.spaced = make([]string, len(q.words))
	for i, w := range q.words {
		if !anywhere(w) {
			q.spaced[i] = " " + w
			q.initials |= initials(w)
		}
	}
	return q
}

// matches reports whether every word of the query matches the folded
// name.
func (q *searchQuery) matches(name string) bool {
	for i, w := range q.words {
		if q.spaced[i] == "" {
			if !strings.Contains(name, w) {
				return false
			}
		} else if !strings.HasPrefix(name, w) && !strings.Contains(name, q.spaced[i]) {
			return false
		}
	}
	return true
}

// starts reports whether the folded name starts with the query.
func (q *searchQuery) starts(name string) bool { return strings.HasPrefix(name, q.joined) }

// Filter is a query that narrows a list, as a page's filter field does,
// with Search's matching.
type Filter struct{ q searchQuery }

// NewFilter returns the filter of a query. A query without letters or
// figures matches everything.
func NewFilter(query string) Filter { return Filter{newSearchQuery(query)} }

// Empty reports whether the filter matches everything.
func (f Filter) Empty() bool { return len(f.q.words) == 0 }

// Matches reports whether every word of the query matches one of names,
// as Search matches a name: at the start of a word, or anywhere for a word
// in a script written without spaces.
func (f Filter) Matches(names ...string) bool {
	if f.Empty() {
		return true
	}
	folded := foldName(strings.Join(names, " "))
	return initials(folded)&f.q.initials == f.q.initials && f.q.matches(folded)
}

// MatchesAlbum reports whether every word of the query matches a's name,
// album artists or composers, using the pre-folded key built by New.
func (f Filter) MatchesAlbum(a *Album) bool {
	if f.Empty() {
		return true
	}
	if a == nil {
		return false
	}
	folded, init := a.filterName, a.filterInitials
	if !a.filterFolded {
		folded, init = albumFilterKey(a)
	}
	return init&f.q.initials == f.q.initials && f.q.matches(folded)
}

// MatchesFacet reports whether every word of the query matches fa's name,
// using the pre-folded key built by New.
func (f Filter) MatchesFacet(fa *Facet) bool {
	if f.Empty() {
		return true
	}
	if fa == nil {
		return false
	}
	folded, init := fa.filterName, fa.filterInitials
	if !fa.filterFolded {
		folded = foldName(fa.Name)
		init = initials(folded)
	}
	return init&f.q.initials == f.q.initials && f.q.matches(folded)
}

// albumFilterKey builds the folded filter string and initials bitmask for a,
// combining its name, album artist credits and composers separated by spaces.
func albumFilterKey(a *Album) (string, uint64) {
	var b strings.Builder
	b.WriteString(a.Name)
	for _, c := range a.Credits {
		b.WriteByte(' ')
		b.WriteString(c.Name)
	}
	for _, c := range a.Composers {
		b.WriteByte(' ')
		b.WriteString(c.Name)
	}
	folded := foldName(b.String())
	return folded, initials(folded)
}

// initials returns a set of the first bytes of the words of a folded
// name, each as a bit of 64, so that a name without some of the initials
// of a query is ruled out at once.
func initials(name string) uint64 {
	var set uint64
	for i := range len(name) {
		if i == 0 || name[i-1] == ' ' {
			set |= 1 << (name[i] % 64)
		}
	}
	return set
}

// anywhere reports whether a word is in a script written without spaces
// between words, so that it may match inside a word of a name.
func anywhere(w string) bool {
	for _, r := range w {
		if unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul) {
			return true
		}
	}
	return false
}

// foldName returns s as Search compares it: its words of letters and
// figures, in lower case, without accents, one space apart.
func foldName(s string) string {
	ascii := true
	for i := range len(s) {
		if s[i] >= utf8.RuneSelf {
			ascii = false
			break
		}
	}
	if !ascii {
		s = norm.NFKD.String(s)
	}
	var b strings.Builder
	b.Grow(len(s))
	space := false // a word ended, and another may follow
	for _, r := range s {
		switch {
		case unicode.Is(unicode.Mn, r):
			continue // an accent, taken apart from its letter by NFKD
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			if space && b.Len() > 0 {
				b.WriteByte(' ')
			}
			space = false
			// Case folds first, so that ẞ meets ß and ς meets σ.
			r = unicode.ToLower(unicode.ToUpper(r))
			if f, ok := unaccented[r]; ok {
				b.WriteString(f)
			} else {
				b.WriteRune(r)
			}
		default:
			space = true
		}
	}
	return b.String()
}

// unaccented spells the lower-case letters that NFKD does not take apart
// as they are typed without accents.
var unaccented = map[rune]string{
	'ø': "o", 'ł': "l", 'đ': "d", 'æ': "ae", 'œ': "oe", 'ß': "ss",
}
