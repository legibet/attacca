package library

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// loadReal loads the library snapshot that `go run ./tools/snapshot` writes
// to testdata/local, which is not committed. Tests skip without it.
func loadReal(t testing.TB) *Library {
	t.Helper()
	path := filepath.Join("..", "..", "testdata", "local", "library.cache")
	server, user, err := CacheSource(path)
	if errors.Is(err, os.ErrNotExist) {
		t.Skip("no library snapshot: run go run ./tools/snapshot")
	}
	if err != nil {
		t.Fatal(err)
	}
	l, err := Load(path, server, user)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestRealLibraryInvariants(t *testing.T) {
	l := loadReal(t)
	tracks := 0
	for _, a := range l.Albums {
		if l.Album(a.ID) != a {
			t.Errorf("%s: lookup by ID fails", a.Name)
		}
		var inGroups int
		var sum time.Duration
		for gi, g := range a.Groups {
			if len(g.Tracks) == 0 {
				t.Errorf("%s: empty group %d", a.Name, gi)
			}
			var d time.Duration
			for _, tr := range g.Tracks {
				if a.Tracks[inGroups] != tr {
					t.Errorf("%s: group %d does not follow album order", a.Name, gi)
				}
				inGroups++
				d += tr.Duration
				if !g.Single() && tr.Movement == "" {
					t.Errorf("%s: empty movement label for %q", a.Name, tr.Title)
				}
				if g.Single() && g.Work == "" && tr.Movement == "" {
					t.Errorf("%s: row without text for %q", a.Name, tr.Title)
				}
			}
			if d != g.Duration {
				t.Errorf("%s: group %q duration %v, tracks sum to %v", a.Name, g.Work, g.Duration, d)
			}
			if gi > 0 && g.Work != "" && g.Work == a.Groups[gi-1].Work && !g.Single() && !a.Groups[gi-1].Single() {
				t.Errorf("%s: adjacent multi-track groups share work %q", a.Name, g.Work)
			}
			sum += g.Duration
		}
		if inGroups != len(a.Tracks) {
			t.Errorf("%s: %d tracks in groups, album has %d", a.Name, inGroups, len(a.Tracks))
		}
		if sum != a.Duration {
			t.Errorf("%s: groups sum to %v, album duration %v", a.Name, sum, a.Duration)
		}
		if len(a.Tracks) == 0 {
			t.Errorf("%s: no tracks", a.Name)
		}
		if a.Cover.ID == "" || a.FormatSummary == "" {
			t.Errorf("%s: missing cover ID or format", a.Name)
		}
		tracks += len(a.Tracks)
	}
	for _, f := range l.Performers {
		if len(f.Albums) == 0 || f.ID == "" {
			t.Errorf("performer %q without ID or albums", f.Name)
		}
	}
	t.Logf("%d albums, %d tracks, %d composers, %d performers, %d genres, %d labels, %d periods, %d series",
		len(l.Albums), tracks, len(l.Composers), len(l.Performers), len(l.Genres), len(l.Labels), len(l.Periods), len(l.Series))
}
