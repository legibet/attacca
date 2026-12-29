package library

import (
	"cmp"
	"slices"
	"strings"

	"github.com/legibet/attacca/internal/navidrome"
)

func artists(ps []navidrome.Participant) []Artist {
	var out []Artist
	for _, p := range ps {
		out = append(out, Artist{ID: p.ID, Name: p.Name})
	}
	return out
}

// credits annotates people with the roles that p gives them: "conductor"
// for its conductors and the sub-role for its performers. People are
// matched by participant ID, and a person keeps every role they have.
func credits(people []navidrome.Participant, p navidrome.Participants) []Credit {
	roles := map[string][]string{}
	add := func(id, role string) {
		if role != "" && !slices.Contains(roles[id], role) {
			roles[id] = append(roles[id], role)
		}
	}
	for _, c := range p["conductor"] {
		add(c.ID, "conductor")
	}
	for _, c := range p["performer"] {
		add(c.ID, DisplayRole(c.SubRole))
	}
	var out []Credit
	for _, person := range people {
		if slices.ContainsFunc(out, func(c Credit) bool { return c.ID == person.ID }) {
			continue
		}
		out = append(out, Credit{ID: person.ID, Name: person.Name, Roles: roles[person.ID]})
	}
	return out
}

// performerCredits returns a track's conductors and performers with their
// roles: its artists in tagged order, followed by any conductor or
// performer who is not among them. The artists are included because an
// ensemble is often tagged as an artist without a performer entry.
func performerCredits(p navidrome.Participants) []Credit {
	people := slices.Concat(p["artist"], p["conductor"], p["performer"])
	return credits(people, p)
}

// orderLikeAlbum orders the credits of a track or a work, in place, as the
// album's credits order the people they share, and puts the people the
// album's credits lack after those, in the order they had.
func orderLikeAlbum(cs, album []Credit) {
	rank := func(c Credit) int {
		if i := slices.IndexFunc(album, func(a Credit) bool { return a.ID == c.ID }); i >= 0 {
			return i
		}
		return len(album)
	}
	slices.SortStableFunc(cs, func(x, y Credit) int { return cmp.Compare(rank(x), rank(y)) })
}

// mergeCredits appends to dst the credits of src, merging the roles of
// artists already in dst.
func mergeCredits(dst, src []Credit) []Credit {
	for _, c := range src {
		i := slices.IndexFunc(dst, func(d Credit) bool { return d.ID == c.ID })
		if i < 0 {
			dst = append(dst, Credit{Artist: c.Artist, Roles: slices.Clone(c.Roles)})
			continue
		}
		for _, r := range c.Roles {
			if !slices.Contains(dst[i].Roles, r) {
				dst[i].Roles = append(dst[i].Roles, r)
			}
		}
	}
	return dst
}

// creditsDiffer reports whether the work groups do not all share the same
// performers with the same roles.
func creditsDiffer(groups []*WorkGroup) bool {
	key := func(cs []Credit) string {
		parts := make([]string, len(cs))
		for i, c := range cs {
			roles := slices.Clone(c.Roles)
			slices.Sort(roles)
			parts[i] = c.ID + "=" + strings.Join(roles, ",")
		}
		slices.Sort(parts)
		return strings.Join(parts, ";")
	}
	for _, g := range groups[min(1, len(groups)):] {
		if key(g.Credits) != key(groups[0].Credits) {
			return true
		}
	}
	return false
}

// DisplayRole formats a performer's sub-role as the credits show it:
// lower case, with roman numerals up to XXXIX upper case ("Violin Ii"
// becomes "violin II").
func DisplayRole(role string) string {
	words := strings.Fields(strings.ToLower(role))
	for i, w := range words {
		if isRoman(w) {
			words[i] = strings.ToUpper(w)
		}
	}
	return strings.Join(words, " ")
}

// isRoman reports whether w is a roman numeral from i to xxxix. Larger
// numerals are left out because words such as "mix" or "di" would match.
func isRoman(w string) bool {
	if w == "" {
		return false
	}
	w = strings.TrimLeft(w, "x")
	if len(w) == 0 {
		return true
	}
	switch w {
	case "i", "ii", "iii", "iv", "v", "vi", "vii", "viii", "ix":
		return true
	}
	return false
}

// performerKind groups a performer sub-role by keyword. The keywords are
// matched case-insensitively anywhere in the sub-role:
//
//   - "chorus master", "chorusmaster": Conductor
//   - "orchestra", "ensemble", "choir", "chorus", "consort", "quartet",
//     "quintet", "trio", "band", "singers": Ensemble
//   - any other non-empty sub-role: Soloist
func performerKind(subRole string) Kind {
	r := strings.ToLower(subRole)
	switch {
	case r == "":
		return 0
	case strings.Contains(r, "chorus master"), strings.Contains(r, "chorusmaster"):
		return Conductor
	}
	for _, k := range []string{"orchestra", "ensemble", "choir", "chorus", "consort", "quartet", "quintet", "trio", "band", "singers"} {
		if strings.Contains(r, k) {
			return Ensemble
		}
	}
	return Soloist
}

// groupWorks partitions tracks, which are in album order, into work groups
// and sets each track's Group and Movement.
func groupWorks(tracks []*Track) []*WorkGroup {
	var groups []*WorkGroup
	multiDisc := len(tracks) > 0 && tracks[0].Disc != tracks[len(tracks)-1].Disc
	for i, t := range tracks {
		var g *WorkGroup
		if n := len(groups); n > 0 && t.Work != "" && groups[n-1].Work == t.Work && !wholeWork(t) && !wholeWork(tracks[i-1]) {
			g = groups[n-1]
		} else {
			g = &WorkGroup{Work: t.Work, NewDisc: i == 0 && multiDisc || i > 0 && t.Disc != tracks[i-1].Disc}
			groups = append(groups, g)
		}
		t.Group = g
		g.Tracks = append(g.Tracks, t)
		g.Duration += t.Duration
		g.Recorded = g.Recorded.add(t.Recorded.From).add(t.Recorded.To)
		g.Credits = mergeCredits(g.Credits, t.Credits)
	}
	for _, g := range groups {
		for _, t := range g.Tracks {
			t.Movement = movementText(t, g.Single())
		}
	}
	return groups
}

// wholeWork reports whether a track is a complete work by itself: its title
// only repeats the work name and no movementname names a part of the work.
// Such a track never joins its neighbours, even when they share its work
// tag, because consecutive complete works are separate recordings.
func wholeWork(t *Track) bool {
	if mn := t.Tags.First("movementname"); mn != "" && mn != t.Work {
		return false
	}
	return titleRepeatsWork(t)
}

// titleRepeatsWork reports whether a track's title is its work name or
// "Composer: Work", with nothing after the work.
func titleRepeatsWork(t *Track) bool {
	if t.Work == "" {
		return false
	}
	if _, ok := afterWork(t.Title, t.Work); ok {
		return false
	}
	return t.Title == t.Work || strings.HasSuffix(t.Title, ": "+t.Work)
}

// movementText returns the text of a track's row; see Track.Movement. It is
// the title after the work name, else the movementname tag, else the full
// title. In a single-track work it is secondary text after the work name,
// so it is empty when it would only repeat the work.
func movementText(t *Track, single bool) string {
	if t.Work == "" {
		return t.Title
	}
	label, ok := afterWork(t.Title, t.Work)
	if !ok {
		label = t.Tags.First("movementname")
	}
	if label == "" {
		label = t.Title
	}
	if single && (label == t.Work || label == t.Title && titleRepeatsWork(t)) {
		return ""
	}
	return label
}

// workSeparators are the separators recognised between a work name and the
// movement in a title.
var workSeparators = []string{":", " - ", " – ", " — "}

// afterWork returns the part of title that follows work and a separator.
// The work must start the title or follow a space or colon, and the
// remainder must not be empty.
func afterWork(title, work string) (string, bool) {
	for from := 0; from < len(title); {
		i := strings.Index(title[from:], work)
		if i < 0 {
			return "", false
		}
		i += from
		if i == 0 || title[i-1] == ' ' || title[i-1] == ':' {
			rest := title[i+len(work):]
			for _, sep := range workSeparators {
				if r, ok := strings.CutPrefix(rest, sep); ok {
					if r = strings.TrimSpace(r); r != "" {
						return r, true
					}
				}
			}
		}
		from = i + 1
	}
	return "", false
}
