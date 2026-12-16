package app

import (
	"cmp"
	"image"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/legibet/attacca/internal/library"
	"github.com/legibet/attacca/internal/player"
)

func init() {
	addFrames(
		// The player bar, over the page of the album it plays.
		frameScreen{name: "player-empty", width: windowWidth, height: windowHeight, setup: playerScreen(albumConcerto, nil)},
		frameScreen{name: "player-playing", width: windowWidth, height: windowHeight, setup: playerScreen(albumConcerto, func(s *player.State) {
			s.Shuffle, s.Repeat = true, player.RepeatAll
		})},
		frameScreen{name: "player-paused", width: windowWidth, height: windowHeight, setup: playerScreen(albumConcerto, func(s *player.State) {
			s.Status, s.Repeat, s.Volume = player.Paused, player.RepeatOne, 35
		})},
		// The track with the longest work and movement text in the library.
		frameScreen{name: "player-long", width: windowWidth, height: windowHeight, setup: playerScreen(snapshotAlbum{}, nil)},
		frameScreen{name: "player-long-min", width: windowMinWidth, height: windowMinHeight, setup: playerScreen(snapshotAlbum{}, nil)},
		frameScreen{name: "player-min", width: windowMinWidth, height: windowMinHeight, setup: playerScreen(albumConcerto, nil)},
		// The device plays the 44.1 kHz track at 48 kHz, in a window wide
		// enough for the format beside the track's long line of names.
		frameScreen{name: "player-resampled", width: 1440, height: windowHeight, setup: playerScreen(albumConcerto, func(s *player.State) {
			s.Output = 48000
		})},
		frameScreen{name: "player-error", width: windowWidth, height: windowHeight, setup: playerScreen(albumConcerto, func(s *player.State) {
			s.Status, s.Muted = player.Stopped, true
			s.Error = "The server stopped sending the track."
		})},
		frameScreen{name: "player-error-min", width: windowMinWidth, height: windowMinHeight, setup: playerScreen(albumConcerto, func(s *player.State) {
			s.Status = player.Stopped
			s.Error = "Couldn’t play the track: the server answered 404 Not Found."
		})},
		// The line of names: two composers, six, which are counted, and none.
		frameScreen{name: "player-composers-two", width: windowWidth, height: windowHeight, setup: playerComposers(2)},
		frameScreen{name: "player-composers-many", width: windowWidth, height: windowHeight, setup: playerComposers(6)},
		frameScreen{name: "player-composers-none", width: windowWidth, height: windowHeight, setup: playerComposers(0)},
		frameScreen{name: "player-composers-two-min", width: windowMinWidth, height: windowMinHeight, setup: playerComposers(2)},
		// The work in the bar under the pointer, and the conductor's name.
		frameScreen{name: "player-work-hover", width: windowWidth, height: windowHeight, setup: playerScreen(albumConcerto, func(*player.State) {}),
			act: func(t *testing.T, a *testApp, tt *ui.Tester) {
				d := describeTrack(albumConcerto.find(t, a.lib.Peek()).Tracks[1])
				r := barName(t, tt, d.work+", "+d.movement+", "+d.names)
				tt.MoveTo(r.Center())
			}},
		frameScreen{name: "player-link", width: windowWidth, height: windowHeight, setup: playerScreen(albumConcerto, func(*player.State) {}),
			act: func(t *testing.T, a *testApp, tt *ui.Tester) {
				r := barName(t, tt, albumConcerto.find(t, a.lib.Peek()).Credits[1].Name)
				tt.MoveTo(r.Center())
			}},
		// The volume under the pointer, which shows its value over the knob:
		// in the middle, at both ends, muted, and at the top in the narrowest
		// window beside the open queue, after a short track's long format.
		frameScreen{name: "player-volume", width: windowWidth, height: windowHeight, setup: playerScreen(albumConcerto, func(*player.State) {}), act: hoverVolume},
		frameScreen{name: "player-volume-0", width: windowWidth, height: windowHeight, setup: playerScreen(albumConcerto, func(s *player.State) { s.Volume = 0 }), act: hoverVolume},
		frameScreen{name: "player-volume-100", width: windowWidth, height: windowHeight, setup: playerScreen(albumConcerto, func(s *player.State) { s.Volume = 100 }), act: hoverVolume},
		frameScreen{name: "player-volume-muted", width: windowWidth, height: windowHeight, setup: playerScreen(albumConcerto, func(s *player.State) { s.Muted = true }), act: hoverVolume},
		frameScreen{name: "player-volume-min", width: windowMinWidth, height: windowMinHeight,
			setup: queueScreen(snapshotAlbum{}, func(t *testing.T, lib *library.Library) ([]*library.Track, int) {
				tracks := albumRecital.find(t, lib).Tracks
				tracks[1].Format = library.Format{Codec: "FLAC", SampleRate: 352800, BitDepth: 24}
				return tracks, 1
			}),
			act: func(t *testing.T, a *testApp, tt *ui.Tester) {
				st := a.play.state.Peek()
				st.Volume = 100
				a.setState(st)
				hoverVolume(t, a, tt)
			}},
	)
}

// playerScreen is the window showing the page of the snapshot's album s
// with the player on its second track, playing, and its state changed by
// change if given. A nil change leaves the queue empty. A zero s takes the
// track with the longest work and movement text in the library.
func playerScreen(s snapshotAlbum, change func(s *player.State)) func(t *testing.T) (*testApp, func()) {
	return func(t *testing.T) (*testApp, func()) {
		a := newLibraryTestApp(t)
		lib := a.lib.Peek()
		al, i := longestTrack(lib)
		if s != (snapshotAlbum{}) {
			al, i = s.find(t, lib), 1
		}
		a.nav.Peek().Replace("/album/" + al.ID)
		if change != nil || s == (snapshotAlbum{}) {
			st := queueState(al.Tracks, i)
			if change != nil {
				change(&st)
			}
			a.setState(st)
		}
		return a, withTrafficLights(a.view)
	}
}

// playerComposers is the window showing the album grid with the player on
// the first track of the snapshot with n composers.
func playerComposers(n int) func(t *testing.T) (*testApp, func()) {
	return func(t *testing.T) (*testApp, func()) {
		a := newLibraryTestApp(t)
		a.nav.Peek().Replace("/albums")
		for _, al := range a.lib.Peek().Albums {
			if i := slices.IndexFunc(al.Tracks, func(tr *library.Track) bool { return len(tr.Composers) == n }); i >= 0 {
				a.setState(queueState(al.Tracks, i))
				return a, withTrafficLights(a.view)
			}
		}
		t.Skipf("no track with %d composers in the snapshot", n)
		return nil, nil
	}
}

// longestTrack returns the track of lib whose work and movement text are
// longest together, by its album and its index there.
func longestTrack(lib *library.Library) (*library.Album, int) {
	var album *library.Album
	index, longest := 0, 0
	for _, al := range lib.Albums {
		for i, t := range al.Tracks {
			if n := len([]rune(t.Work + t.Movement)); n > longest {
				album, index, longest = al, i, n
			}
		}
	}
	return album, index
}

// hoverVolume moves the pointer onto the volume slider.
func hoverVolume(t *testing.T, a *testApp, tt *ui.Tester) { pointAt(t, tt, "Volume") }

// barName returns the box of the name in the player bar of a window as
// high as windowHeight.
func barName(t *testing.T, tt *ui.Tester, name string) ui.Rect {
	t.Helper()
	for _, n := range tt.AccessAll() {
		if b := n.Bounds; n.Name == name && b.Y > windowHeight-playerBarHeight {
			return b
		}
	}
	t.Fatalf("no %q in the player bar", name)
	return ui.Rect{}
}

func TestPlayerLayout(t *testing.T) {
	const formatW = 120
	const controls = 2*controlHeight + volumeSliderWidth + 2*space1
	// centreAt returns where the centre's middle is in the window.
	centreAt := func(z playerZones) float32 { return space5 + z.track + space6 + z.centre/2 }

	// A track that fits left of the middle leaves the centre in the
	// middle of the window.
	for _, winW := range []float32{windowWidth, 1728} {
		if z := playerLayout(winW, 240, formatW); !near(centreAt(z), winW/2) || !z.format {
			t.Errorf("at %v a short track gives %+v, centre at %v", winW, z, centreAt(z))
		}
	}
	if z := playerLayout(windowMinWidth, 240, formatW); !near(centreAt(z), windowMinWidth/2) {
		t.Errorf("in the narrowest window a short track gives %+v", z)
	}

	// A longer track moves the centre right as far as it needs.
	z := playerLayout(windowWidth, 480, formatW)
	if z.track != 480 || centreAt(z) <= windowWidth/2 || !z.format {
		t.Errorf("a longer track gives %+v", z)
	}

	// The format gives way before the track is cut.
	z = playerLayout(windowWidth, 560, 300)
	if z.format || z.track != playerTrackMax {
		t.Errorf("a long track and a wide format give %+v", z)
	}

	// A very long track takes at most playerTrackMax, and in a narrow
	// window what is left beside the centre and the controls.
	if z := playerLayout(windowWidth, 900, formatW); z.track != playerTrackMax {
		t.Errorf("a very long track gives %+v", z)
	}
	z = playerLayout(windowMinWidth, 900, formatW)
	if z.format || z.track >= playerTrackMax || z.track+z.centre+2*space5+2*space6+controls > windowMinWidth+0.01 {
		t.Errorf("in the narrowest window a very long track gives %+v", z)
	}
}

// A name in the player bar opens its page, a composer's or a performer's,
// and the work still opens the album.
func TestBarNamesOpenTheirPages(t *testing.T) {
	a := newLibraryTestApp(t)
	al := albumConcerto.find(t, a.lib.Peek())
	a.nav.Peek().Replace("/genres")
	a.setState(queueState(al.Tracks, 1))
	tt := a.window(t)
	a.settle(tt)
	path := func() string { return a.nav.Peek().Path() }
	composer, conductor := al.Tracks[1].Composers[0], al.Tracks[1].Credits[1]
	for _, tc := range []struct{ name, path string }{
		{composer.Name, entryPath(ixComposers, cmp.Or(composer.ID, composer.Name))},
		{conductor.Name, entryPath(ixPerformers, cmp.Or(conductor.ID, conductor.Name))},
	} {
		tt.ClickAt(barName(t, tt, tc.name).Center())
		if got := path(); got != tc.path {
			t.Errorf("a click on %s opens %s, want %s", tc.name, got, tc.path)
		}
	}
	d := describeTrack(al.Tracks[1])
	if err := tt.Click(d.work + ", " + d.movement + ", " + d.names); err != nil {
		t.Fatal(err)
	}
	if got := path(); got != "/album/"+al.ID {
		t.Errorf("a click on the work opens %s", got)
	}
}

// The bar follows the track: another track current shows its text, and
// an empty queue shows none, with the transport disabled and the volume
// usable.
func TestBarFollowsTrack(t *testing.T) {
	a := newLibraryTestApp(t)
	al := albumConcerto.find(t, a.lib.Peek())
	a.setState(queueState(al.Tracks, 1))
	tt := a.window(t)
	a.settle(tt)
	a.setState(queueState(al.Tracks, 4))
	tt.Frame()
	if d := describeTrack(al.Tracks[4]); !tt.HasText(d.movement) || tt.HasText(al.Tracks[1].Movement) {
		t.Errorf("the bar does not show %q in place of the movement before", d.movement)
	}
	a.setState(player.State{Volume: 70})
	tt.Frame()
	if tt.HasText(al.Tracks[4].Movement) {
		t.Error("the bar shows a track with an empty queue")
	}
	for name, disabled := range map[string]bool{"Next": true, "Play": true, "Position": true, "Volume": false, "Mute": false} {
		if n, ok := tt.AccessNamed(name); !ok || n.Disabled != disabled {
			t.Errorf("%s: found %v, disabled %v, want %v", name, ok, n.Disabled, disabled)
		}
	}
}

// While a track plays, the seek bar and its times advance by repainting,
// making nothing; a change of the volume or of the position repaints its
// control and makes nothing either.
func TestPlayerBarRepaintsAlone(t *testing.T) {
	a := newLibraryTestApp(t)
	al := albumConcerto.find(t, a.lib.Peek())
	st := queueState(al.Tracks, 1)
	st.Anchor = player.Anchor{Time: testEpoch, Position: 10 * time.Second, Advancing: true}
	a.setState(st)
	tt := a.tester(t, a.playerBar, windowWidth, playerBarHeight, ui.TesterOptions{})
	a.settleCovers(t, tt)
	snapshot := func() []byte { return slices.Clone(tt.Image().Pix) }

	before, stats := snapshot(), tt.Stats()
	tt.Advance(3 * time.Second)
	after := tt.Stats()
	if made, bound := after.Made-stats.Made, after.Bindings-stats.Bindings; made != 0 || bound != 0 {
		t.Errorf("3 s of playback made %d nodes and ran %d bindings", made, bound)
	}
	if after.Frames == stats.Frames || slices.Equal(snapshot(), before) {
		t.Error("the player bar did not change in 3 s of playback")
	}

	for what, change := range map[string]func(s *player.State){
		"volume":   func(s *player.State) { s.Volume = 60 },
		"position": func(s *player.State) { s.Anchor = player.Anchor{Time: testEpoch, Position: time.Minute} },
	} {
		st := a.play.state.Peek()
		change(&st)
		stats := tt.Stats()
		a.setState(st)
		tt.Frame()
		if made := tt.Stats().Made - stats.Made; made != 0 {
			t.Errorf("a change of the %s made %d nodes", what, made)
		}
	}
}

// A drag of the seek bar seeks where it is released, and belongs to the
// track it started on: when another track becomes current before the
// release, the release moves nothing.
func TestSeekDragEndsWithTrack(t *testing.T) {
	a := newTestApp(t)
	a.setLibrary(fakeLibrary(2))
	a.player.Add([]string{"soal000", "soal001"})
	a.flush(t)
	tt := a.window(t)
	a.settle(tt)
	r, ok := tt.Find("Position")
	if !ok {
		t.Fatal("no seek bar")
	}
	at := r.Center()
	position := func() time.Duration { return a.play.state.Peek().PositionAt(testEpoch) }

	tt.Press(at, 0)
	tt.Release(at)
	a.flush(t)
	if pos := position(); pos < 20*time.Second || pos > 40*time.Second {
		t.Fatalf("a drag to the middle of a 60 s track seeked to %v", pos)
	}

	tt.Press(at, 0)
	a.player.Next()
	a.waitState(t, func(s player.State) bool { return s.Current.TrackID == "soal001" })
	tt.Release(at)
	a.flush(t)
	if pos := position(); pos != 0 {
		t.Errorf("a drag over a change of track seeked the next one to %v", pos)
	}
}

// The volume shows its value over the slider while the pointer is on it,
// and nothing there at rest.
func TestVolumeValueShowsUnderPointer(t *testing.T) {
	a := newTestApp(t)
	tt := a.window(t)
	a.settle(tt)
	r := barName(t, tt, "Volume")
	scale := tt.Image().Bounds().Dx() / windowWidth
	above := image.Rect(int(r.X)*scale, (int(r.Y)-space4)*scale, int(r.X+r.W)*scale, int(r.Y)*scale)
	blank := func() bool {
		img := tt.Image()
		bg := img.RGBAAt(above.Min.X, above.Min.Y)
		for y := above.Min.Y; y < above.Max.Y; y++ {
			for x := above.Min.X; x < above.Max.X; x++ {
				if img.RGBAAt(x, y) != bg {
					return false
				}
			}
		}
		return true
	}
	if !blank() {
		t.Error("the volume shows a value at rest")
	}
	tt.MoveTo(r.Center())
	a.settle(tt)
	if blank() {
		t.Error("the volume shows no value under the pointer")
	}
	tt.MoveTo(ui.Point{X: 1, Y: 1})
	a.settle(tt)
	if !blank() {
		t.Error("the volume still shows a value after the pointer left")
	}
}

// Closing the error strip dismisses the failure shown, and the next one
// shows again, even when its message is the same.
func TestErrorStripShowsNextFailure(t *testing.T) {
	a := newTestApp(t)
	a.setLibrary(fakeLibrary(1))
	a.player.Add([]string{"soal000"})
	tt := a.window(t)
	fail := func() string {
		t.Helper()
		a.player.Toggle()
		a.waitState(t, func(s player.State) bool { return s.Error != "" })
		return a.play.err.Peek()
	}

	msg := fail()
	if !tt.HasText(msg) {
		t.Fatalf("the failure %q is not shown", msg)
	}
	if err := tt.Click("Close"); err != nil {
		t.Fatal(err)
	}
	a.waitState(t, func(s player.State) bool { return s.Error == "" })
	if tt.HasText(msg) {
		t.Fatal("the closed strip is still shown")
	}
	if fail() != msg || !tt.HasText(msg) {
		t.Errorf("the next failure, %q, is not shown", a.play.err.Peek())
	}
}

// A click at the slider's quiet end turns the volume down to nothing,
// from the volume the player has.
func TestVolumeSliderSetsFromPlayerVolume(t *testing.T) {
	a := newTestApp(t)
	tt := a.window(t)
	a.settle(tt)
	r := barName(t, tt, "Volume")
	tt.ClickAt(ui.Point{X: r.X + 1, Y: r.Y + r.H/2})
	a.waitState(t, func(s player.State) bool { return s.Volume == 0 })
}
