package app

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/legibet/attacca/internal/library"
)

func init() {
	addFrames(
		frameScreen{name: "info-album", width: windowWidth, height: windowHeight, setup: albumScreen(albumBox),
			act: func(t *testing.T, a *testApp, tt *ui.Tester) {
				a.showInfo(albumBox.find(t, a.lib.Peek()).ID, "")
				tt.Frame()
			}},
		// The track with the most participants and tags, at each part.
		frameScreen{name: "info-track", width: windowWidth, height: windowHeight, setup: albumsScreen, act: infoOf(richestTrack, "")},
		frameScreen{name: "info-track-credits", width: windowWidth, height: windowHeight, setup: albumsScreen, act: infoOf(richestTrack, "Credits")},
		frameScreen{name: "info-track-tags", width: windowWidth, height: windowHeight, setup: albumsScreen, act: infoOf(richestTrack, "Tags")},
		// The longest value a track's tags hold, wrapped.
		frameScreen{name: "info-long", width: windowWidth, height: windowHeight, setup: albumsScreen,
			act: func(t *testing.T, a *testApp, tt *ui.Tester) {
				tr, value := longestTag(a.lib.Peek())
				infoOf(func(*library.Library) *library.Track { return tr }, value)(t, a, tt)
			}},
		frameScreen{name: "info-min", width: windowMinWidth, height: windowMinHeight, setup: albumsScreen, act: infoOf(richestTrack, "")},
	)
}

// infoOf opens Get info for the track that pick returns, and scrolls its
// panel until the text at, if given, stands where the first field stood.
func infoOf(pick func(*library.Library) *library.Track, at string) func(t *testing.T, a *testApp, tt *ui.Tester) {
	return func(t *testing.T, a *testApp, tt *ui.Tester) {
		t.Helper()
		a.showInfo("", pick(a.lib.Peek()).ID)
		tt.Frame()
		if at == "" {
			return
		}
		panel, _ := tt.Find("Info")
		first, _ := tt.Find("Title") // a track's first field, at the top
		top := first.Y
		p := ui.Point{X: panel.X + panel.W/2, Y: panel.Y + panel.H - space8}
		for range 400 {
			r, ok := tt.Find(at)
			if !ok {
				t.Fatalf("no %q in Get info", at)
			}
			if r.H > 0 && r.Y <= top {
				break
			}
			tt.Scroll(p, 0, space2)
		}
		tt.MoveTo(ui.Point{X: 1, Y: 1})
	}
}

// richestTrack returns the track with the most participants and tags.
func richestTrack(lib *library.Library) *library.Track {
	var best *library.Track
	most := 0
	for _, al := range lib.Albums {
		for _, t := range al.Tracks {
			n := len(t.Tags)
			for _, ps := range t.Participants {
				n += len(ps)
			}
			if n > most {
				best, most = t, n
			}
		}
	}
	return best
}

// longestTag returns the track with the longest tag value, and the value.
func longestTag(lib *library.Library) (*library.Track, string) {
	var best *library.Track
	value := ""
	for _, al := range lib.Albums {
		for _, t := range al.Tracks {
			for _, vs := range t.Tags {
				for _, v := range vs {
					if len(v) > len(value) && !strings.Contains(v, "\n") {
						best, value = t, v
					}
				}
			}
		}
	}
	return best, value
}

// An album's Get Info shows the tags that browsing does not use, and
// Escape closes it.
func TestAlbumGetInfo(t *testing.T) {
	a, tt := menuApp(t, "/albums")
	choose(t, tt, "Soirées musicales", "Get Info")
	tt.Frame()
	if !tt.HasText("barcode") || !tt.HasText("0034571281234") {
		t.Error("Get info does not show the barcode tag")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.info.open.Peek() || tt.HasText("0034571281234") {
		t.Error("Escape leaves Get info open")
	}
}

// A movement's Get Info shows its title and its performer's instrument;
// the close button closes it.
func TestTrackGetInfo(t *testing.T) {
	a, tt := menuApp(t, "/album/al1")
	a.player.Add([]string{"al1-0"})
	a.flush(t)
	choose(t, tt, "II. Allegretto", "Get Info")
	tt.Frame()
	if !tt.HasText("Three Romances, Op. 22: II. Allegretto") || !tt.HasText("piano") {
		t.Error("Get info does not show the track's title and its performer's instrument")
	}
	tt.Key(0, ui.KeySpace)
	if played := a.triedToPlay(t); !a.info.open.Peek() || !played {
		t.Errorf("Space in Get info: open %v, played %v", a.info.open.Peek(), played)
	}
	if err := tt.Click("Close"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.info.open.Peek() {
		t.Error("the close button leaves Get info open")
	}
}

// Cmd+I shows the album shown, and elsewhere the track playing.
func TestGetInfoShown(t *testing.T) {
	a, tt := menuApp(t, "/album/al2")
	a.player.Add([]string{"al1-0"})
	a.flush(t)
	a.showInfoShown()
	tt.Frame()
	if a.info.target.Peek().albumID != "al2" || !tt.HasText("0034571281234") {
		t.Errorf("Get info on the album page shows %+v", a.info.target.Peek())
	}
	tt.Key(0, ui.KeyEscape)
	a.nav.Peek().Replace("/albums")
	tt.Frame()
	a.showInfoShown()
	tt.Frame()
	if a.info.target.Peek().trackID != "al1-0" || !tt.HasText("Piano Trio in G minor, Op. 17: I. Allegro moderato") {
		t.Errorf("Get info elsewhere shows %+v", a.info.target.Peek())
	}
}

// Get info shows a new copy of the library's record in place, and its
// plays as they are counted. The card it opened from gone, the window
// takes the focus as it closes, and Space plays.
func TestGetInfoFollowsLibrary(t *testing.T) {
	a, tt := menuApp(t, "/albums")
	a.player.Add([]string{"al1-0"})
	a.flush(t)
	if err := tt.Focus("Soirées musicales"); err != nil {
		t.Fatal(err)
	}
	a.showInfo("", "al2-5")
	tt.Frame()
	albums, songs := paletteEntries()
	songs[5].Comment = "Recorded in one take"
	a.setLibrary(library.New(albums, songs, nil))
	tt.Frame()
	if !tt.HasText("Recorded in one take") {
		t.Error("Get info does not show the new copy of the track")
	}
	a.recordPlay("al2-5", testEpoch.Add(-time.Hour))
	tt.Frame()
	if !tt.HasText("Plays") {
		t.Error("Get info does not count the play")
	}
	a.albums.text.Set("trio") // the card it opened from goes
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	a.settle(tt)
	tt.Key(0, ui.KeySpace)
	if !a.triedToPlay(t) {
		t.Error("Space after Get info closed does not play")
	}
}

// Get info closes when a new copy of the library lacks its record.
func TestGetInfoClosesWithoutRecord(t *testing.T) {
	a, tt := menuApp(t, "/albums")
	a.showInfo("al2", "")
	tt.Frame()
	albums, songs := paletteEntries()
	a.setLibrary(library.New(albums[:1], songs[:4], nil))
	a.settle(tt)
	if a.info.open.Peek() || tt.HasText("0034571281234") {
		t.Error("Get info stays open without its album")
	}
}

// The palette opens over Get info, and Escape closes the one on top
// first.
func TestEscapeClosesTopmost(t *testing.T) {
	a, tt := menuApp(t, "/album/al1")
	a.showInfoShown()
	tt.Frame()
	a.openPalette()
	tt.Frame()
	if !tt.Focused("Search") {
		t.Fatal("the palette over Get info does not have the focus")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.palette.open.Peek() || !a.info.open.Peek() {
		t.Fatalf("Escape left palette %v, info %v", a.palette.open.Peek(), a.info.open.Peek())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.info.open.Peek() {
		t.Error("the second Escape leaves Get info open")
	}
}
