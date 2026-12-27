package app

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"math/rand/v2"
	"os"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/legibet/attacca/internal/library"
	"github.com/legibet/attacca/internal/player"
)

// Playback runs through one player.Controller. Its states reach the main
// thread through post, and the views show the latest one, through the
// parts of it they show.

const (
	// sessionSaveDelay is how long after a change the session is saved, so
	// that a burst of changes is written once.
	sessionSaveDelay = 2 * time.Second
	// sessionCheckpoint is how often the session is saved while a track
	// plays, which changes the position without changing the state.
	sessionCheckpoint = 30 * time.Second
)

// playback is the player's state as the views show it: every state the
// player posts, and the parts of it each view binds, so that a change of
// the volume repaints the volume and nothing else.
type playback struct {
	state *ui.Signal[player.State]
	// playing is whether the views show the player as playing (setState).
	playing *ui.Signal[bool]

	status  *ui.Memo[player.Status]
	current *ui.Memo[player.Entry]
	// track is the library's track of the current entry, nil when the
	// queue is empty or the library does not have it.
	track *ui.Memo[*library.Track]
	rows  *ui.Memo[[]player.Row]
	// anchor is where the position stood, and when: the position shown
	// at a time is computed from it (player.State.PositionAt).
	anchor   *ui.Memo[player.Anchor]
	volume   *ui.Memo[int]
	muted    *ui.Memo[bool]
	shuffle  *ui.Memo[bool]
	repeat   *ui.Memo[player.Repeat]
	duration *ui.Memo[time.Duration]
	// format is the current track's audio format as the player bar and Now
	// playing show it (formatLabel).
	format *ui.Memo[string]
	err    *ui.Memo[string]
}

func newPlayback(lib *ui.Signal[*library.Library]) playback {
	p := playback{
		state:   ui.NewSignalFunc[player.State](player.State{}, nil),
		playing: ui.NewSignal(false),
	}
	p.status = ui.NewMemo(func() player.Status { return p.state.Get().Status })
	p.current = ui.NewMemo(func() player.Entry { return p.state.Get().Current })
	p.track = ui.NewMemo(func() *library.Track {
		l, cur := lib.Get(), p.current.Get()
		if l == nil || cur.ID == 0 {
			return nil
		}
		return l.Track(cur.TrackID)
	})
	p.rows = ui.NewMemoFunc(func() []player.Row { return p.state.Get().Rows }, slices.Equal)
	p.anchor = ui.NewMemo(func() player.Anchor { return p.state.Get().Anchor })
	p.volume = ui.NewMemo(func() int { return p.state.Get().Volume })
	p.muted = ui.NewMemo(func() bool { return p.state.Get().Muted })
	p.shuffle = ui.NewMemo(func() bool { return p.state.Get().Shuffle })
	p.repeat = ui.NewMemo(func() player.Repeat { return p.state.Get().Repeat })
	p.duration = ui.NewMemo(func() time.Duration { return p.state.Get().Duration })
	output := ui.NewMemo(func() int { return p.state.Get().Output })
	p.format = ui.NewMemo(func() string {
		if t := p.track.Get(); t != nil {
			return formatLabel(t.Format, output.Get())
		}
		return ""
	})
	p.err = ui.NewMemo(func() string { return p.state.Get().Error })
	return p
}

// startPlayer gives the app the controller that plays the streams of the
// app's client, as cfg sets it up beyond them, and reports plays to it.
func (a *App) startPlayer(cfg player.Config) {
	cfg.StreamURL = func(id string) string {
		client := a.client.Load()
		if client == nil {
			return ""
		}
		return client.StreamURL(id)
	}
	cfg.Duration = func(id string) time.Duration {
		if lib := a.playerLib.Load(); lib != nil {
			if t := lib.Track(id); t != nil {
				return t.Duration
			}
		}
		return 0
	}
	cfg.OnChange = func(s player.State) { a.post(func() { a.setState(s) }) }
	cfg.Reporter = reporter{a}
	a.player = player.NewController(cfg)
	a.play.state.Set(a.player.State())
}

// setState shows a new state of the player. Main thread.
func (a *App) setState(s player.State) {
	old := a.play.state.Peek()
	a.play.state.Set(s)
	// Loading keeps play or pause as shown: it lasts a moment at a
	// gapless change of track, and a track loaded while paused stays
	// paused. Loading from a stop is the start asked for.
	switch {
	case s.Status != player.Loading:
		a.play.playing.Set(s.Status == player.Playing)
	case old.Status == player.Stopped:
		a.play.playing.Set(true)
	}
	if a.sys != nil {
		a.sys.update(s)
	}
	if a.session == sessionReading && (len(s.Rows) > 0 || s.Status != player.Stopped) {
		a.session = sessionLive
	}
	if a.session == sessionRestoring && slices.EqualFunc(s.Rows, a.restoring, func(r player.Row, id player.EntryID) bool { return r.ID == id }) {
		// A library shown since the restore began may lack some of its
		// tracks: they go before the session is saved again.
		a.removeMissing(entriesOf(s.Rows))
		a.session, a.restoring = sessionLive, nil
	}
	a.saveSessionIn(sessionSaveDelay)
}

// Play reports.

// reporter sends the player's play reports to the app's server and logs
// what fails. A play the server took is also counted in the library shown.
type reporter struct{ a *App }

func (r reporter) NowPlaying(trackID string) {
	client := r.a.client.Load()
	if client == nil {
		return
	}
	if err := client.NowPlaying(context.Background(), trackID); err != nil {
		log.Printf("attacca: %v", err)
	}
}

func (r reporter) Submit(trackID string, listenStart time.Time) {
	client := r.a.client.Load()
	if client == nil {
		return
	}
	if err := client.Scrobble(context.Background(), trackID, listenStart); err != nil {
		log.Printf("attacca: %v", err)
		return
	}
	r.a.post(func() {
		if r.a.client.Load() == client { // not since replaced by another server
			r.a.recordPlay(trackID, listenStart)
		}
	})
}

// play is a play counted while a refresh of the library runs.
type play struct {
	trackID string
	at      time.Time
}

// recordPlay counts a play the server took in the library shown, and keeps
// it while a refresh runs, to count it again in the copy the refresh brings
// (refreshed). Main thread.
func (a *App) recordPlay(trackID string, at time.Time) {
	if lib := a.lib.Peek(); lib != nil {
		lib.RecordPlay(trackID, at)
		a.playsRev.Set(a.playsRev.Peek() + 1)
	}
	if a.libState.Peek().syncing {
		a.plays = append(a.plays, play{trackID, at})
	}
}

// Session.

// sessionStage is where saving the session stands.
type sessionStage uint8

const (
	// sessionUnread: the saved session waits for the first library.
	sessionUnread sessionStage = iota
	// sessionReading: the saved session is being read off the main thread.
	// Saving now would write the empty queue over it.
	sessionReading
	// sessionRestoring: the player has been given the saved session, and
	// its restored state has yet to come back. Saving now would write the
	// empty queue over it.
	sessionRestoring
	// sessionLive: the session is saved as it changes.
	sessionLive
	// sessionEnded: the app has quit, after a last save.
	sessionEnded
)

// saveSessionIn saves the session d from now, unless a save is due sooner.
// After a save it saves again every sessionCheckpoint while a track plays.
// Main thread.
func (a *App) saveSessionIn(d time.Duration) {
	if a.sessionPath == "" || a.session != sessionLive {
		return
	}
	at := time.Now().Add(d)
	if a.saveTimer != nil {
		if !a.saveAt.After(at) {
			return
		}
		a.saveTimer.Stop()
	}
	var timer *time.Timer
	timer = time.AfterFunc(d, func() {
		a.post(func() {
			if a.saveTimer != timer {
				return // replaced by a sooner one, or stopped at quit
			}
			a.saveTimer = nil
			a.saveSession()
			if a.play.state.Peek().Status == player.Playing {
				a.saveSessionIn(sessionCheckpoint)
			}
		})
	})
	a.saveTimer, a.saveAt = timer, at
}

// saveSession snapshots the player's session and enqueues it for
// background persistence, once the session has been restored and until
// the app quits. Main thread.
func (a *App) saveSession() {
	if a.sessionPath == "" || a.session != sessionLive {
		return
	}
	a.persist.writeSession(a.sessionPath, a.player.Session())
}

// endSession saves the session a last time as the app quits and flushes
// pending persistence work synchronously before returning. No save waiting
// runs after it. Main thread.
func (a *App) endSession() {
	if a.saveTimer != nil {
		a.saveTimer.Stop()
		a.saveTimer = nil
	}
	a.saveSession()
	a.session = sessionEnded
	a.persist.close()
}

// restoreSession reads the saved session off the main thread and gives it
// to the player, paused, without the entries whose tracks have left the
// library. Saving starts once the player's state shows the restored queue.
// Main thread.
func (a *App) restoreSession() {
	if a.sessionPath == "" {
		a.session = sessionLive
		return
	}
	a.session = sessionReading
	path := a.sessionPath
	go func() {
		data, err := os.ReadFile(path)
		var s player.Session
		if err == nil {
			err = json.Unmarshal(data, &s)
		}
		a.post(func() { a.applyRestoredSession(s, err) })
	}()
}

// applyRestoredSession finishes restoreSession on the main thread if the
// app did not leave the server, start playback, or quit while the file was
// being read. Main thread.
func (a *App) applyRestoredSession(s player.Session, err error) {
	if a.session != sessionReading {
		return
	}
	lib := a.lib.Peek()
	if cur := a.play.state.Peek(); lib == nil || len(cur.Rows) > 0 || cur.Status != player.Stopped {
		a.session = sessionLive
		return
	}
	a.session = sessionLive
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err == nil {
		err = a.player.Restore(s)
	}
	if err != nil {
		log.Printf("attacca: restore session: %v", err)
		return
	}
	a.removeMissing(s.Queue.Entries)
	for _, e := range s.Queue.Entries {
		if lib.Track(e.TrackID) != nil {
			a.restoring = append(a.restoring, e.ID)
		}
	}
	if len(a.restoring) > 0 {
		a.session = sessionRestoring
	}
}

// removeMissing removes the entries whose tracks the library shown does
// not have.
func (a *App) removeMissing(entries []player.Entry) {
	lib := a.lib.Peek()
	var gone []player.EntryID
	for _, e := range entries {
		if lib.Track(e.TrackID) == nil {
			gone = append(gone, e.ID)
		}
	}
	if len(gone) > 0 {
		a.player.Remove(gone...)
	}
}

// trackIDs returns the IDs of tracks.
func trackIDs(tracks []*library.Track) []string {
	ids := make([]string, len(tracks))
	for i, t := range tracks {
		ids[i] = t.ID
	}
	return ids
}

// playTracks replaces the queue with tracks and plays from tracks[start].
// Shuffle keeps its setting. No tracks, as of an album a refresh removed,
// leave the queue as it is.
func (a *App) playTracks(tracks []*library.Track, start int) {
	if len(tracks) > 0 {
		if a.session == sessionReading {
			a.session = sessionLive
		}
		a.player.Play(trackIDs(tracks), start)
	}
}

// shuffleTracks turns shuffle on and plays tracks from a random one. No
// tracks leave the queue and shuffle as they are.
func (a *App) shuffleTracks(tracks []*library.Track) {
	if len(tracks) == 0 {
		return
	}
	if a.session == sessionReading {
		a.session = sessionLive
	}
	a.player.SetShuffle(true)
	a.player.Play(trackIDs(tracks), rand.IntN(len(tracks)))
}

// playNext puts tracks after the current entry of the queue.
func (a *App) playNext(tracks []*library.Track) {
	if len(tracks) > 0 && a.session == sessionReading {
		a.session = sessionLive
	}
	a.player.PlayNext(trackIDs(tracks))
}

// addToQueue puts tracks at the end of the queue.
func (a *App) addToQueue(tracks []*library.Track) {
	if len(tracks) > 0 && a.session == sessionReading {
		a.session = sessionLive
	}
	a.player.Add(trackIDs(tracks))
}
