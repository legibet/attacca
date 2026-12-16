package player_test

import (
	"slices"
	"testing"
	"time"

	"github.com/legibet/attacca/internal/player"
)

// listenSim drives a ListenTracker the way the controller does: an update
// every tick while playing, and one update for every pause, resume or seek.
type listenSim struct {
	tr         player.ListenTracker
	start      time.Time
	now        time.Time
	pos        time.Duration
	playing    bool
	nowPlaying []time.Duration // offsets from start at which now playing was due
	submits    []time.Duration // offsets at which a submit was due
	listens    []time.Duration // the ListenStart offsets of the submits
}

const tick = 250 * time.Millisecond

func newSim(track string, duration time.Duration) *listenSim {
	start := time.Date(2026, 11, 17, 20, 0, 0, 0, time.UTC)
	s := &listenSim{start: start, now: start, playing: true}
	s.tr.Start(track, duration)
	s.update()
	return s
}

func (s *listenSim) update() {
	due := s.tr.Update(s.now, s.pos, s.playing)
	if due.NowPlaying {
		s.nowPlaying = append(s.nowPlaying, s.now.Sub(s.start))
	}
	if due.Submit {
		s.submits = append(s.submits, s.now.Sub(s.start))
		s.listens = append(s.listens, due.ListenStart.Sub(s.start))
	}
}

// play plays for d, sending an update every tick.
func (s *listenSim) play(d time.Duration) {
	for end := s.now.Add(d); s.now.Before(end); {
		s.now = s.now.Add(tick)
		s.pos += tick
		s.update()
	}
}

// pause pauses, lets d pass with an update every second, and resumes.
func (s *listenSim) pause(d time.Duration) {
	s.playing = false
	s.update()
	for end := s.now.Add(d); s.now.Before(end); {
		s.now = s.now.Add(time.Second)
		s.update()
	}
	s.playing = true
	s.update()
}

func (s *listenSim) seek(pos time.Duration) {
	s.pos = pos
	s.update()
}

// sleep lets d pass without any update, as during system sleep.
func (s *listenSim) sleep(d time.Duration) {
	s.now = s.now.Add(d)
}

// restart starts the same or another track, as on a track change or a
// repeat-one loop.
func (s *listenSim) restart(track string, duration time.Duration) {
	s.tr.Start(track, duration)
	s.pos = 0
	s.update()
}

func secs(ss ...float64) []time.Duration {
	out := []time.Duration{}
	for _, x := range ss {
		out = append(out, time.Duration(x*float64(time.Second)))
	}
	return out
}

func TestListenTracker(t *testing.T) {
	const min = time.Minute
	const track = 200 * time.Second
	tests := []struct {
		name           string
		duration       time.Duration
		run            func(s *listenSim)
		wantNowPlaying []time.Duration
		wantSubmits    []time.Duration
		wantListens    []time.Duration
	}{
		{
			name:           "short track submits at 75 percent",
			duration:       track,
			run:            func(s *listenSim) { s.play(4 * min) },
			wantNowPlaying: secs(2),
			wantSubmits:    secs(150),
			wantListens:    secs(0),
		},
		{
			name:           "long track submits at 240 seconds",
			duration:       20 * min,
			run:            func(s *listenSim) { s.play(20 * min) },
			wantNowPlaying: secs(2),
			wantSubmits:    secs(240),
			wantListens:    secs(0),
		},
		{
			name:           "unknown duration submits at 240 seconds",
			run:            func(s *listenSim) { s.play(10 * min) },
			wantNowPlaying: secs(2),
			wantSubmits:    secs(240),
			wantListens:    secs(0),
		},
		{
			name:     "pause does not count",
			duration: track,
			run: func(s *listenSim) {
				s.play(100 * time.Second)
				s.pause(time.Hour)
				s.play(4 * min)
			},
			wantNowPlaying: secs(2),
			wantSubmits:    secs(3600 + 150),
			wantListens:    secs(0),
		},
		{
			name:     "a pause before 2 seconds delays now playing to the resume",
			duration: track,
			run: func(s *listenSim) {
				s.play(time.Second)
				s.pause(time.Minute)
				s.play(time.Second)
			},
			wantNowPlaying: secs(61),
		},
		{
			name:     "a track skipped within 2 seconds is not reported",
			duration: track,
			run: func(s *listenSim) {
				s.play(1500 * time.Millisecond)
				s.restart("u", track)
				s.play(time.Second)
			},
		},
		{
			name:     "seeking forward adds nothing",
			duration: track,
			run: func(s *listenSim) {
				s.play(10 * time.Second)
				s.seek(190 * time.Second)
				s.play(9 * time.Second)
			},
			wantNowPlaying: secs(2),
		},
		{
			name:     "seeking back keeps what was counted",
			duration: track,
			run: func(s *listenSim) {
				s.play(100 * time.Second)
				s.seek(30 * time.Second)
				s.play(60 * time.Second)
			},
			wantNowPlaying: secs(2),
			wantSubmits:    secs(150),
			wantListens:    secs(0),
		},
		{
			name:     "seeking to the start restarts the listen",
			duration: track,
			run: func(s *listenSim) {
				s.play(160 * time.Second)
				s.seek(0)
				s.play(200 * time.Second)
			},
			wantNowPlaying: secs(2),
			wantSubmits:    secs(150, 310),
			wantListens:    secs(0, 160),
		},
		{
			name:     "a restart before the threshold discards the count",
			duration: track,
			run: func(s *listenSim) {
				s.play(100 * time.Second)
				s.seek(2 * time.Second)
				s.play(149 * time.Second)
			},
			wantNowPlaying: secs(2),
		},
		{
			name:     "a seek within the first 5 seconds is not a restart",
			duration: 8 * time.Second,
			run: func(s *listenSim) {
				s.play(4 * time.Second)
				s.seek(0)
				s.play(2 * time.Second)
			},
			wantNowPlaying: secs(2),
			wantSubmits:    secs(6),
			wantListens:    secs(0),
		},
		{
			name:     "a restart while paused starts the listen on resume",
			duration: track,
			run: func(s *listenSim) {
				s.play(160 * time.Second)
				s.playing = false
				s.seek(0)
				s.sleep(10 * time.Second)
				s.playing = true
				s.update()
				s.play(150 * time.Second)
			},
			wantNowPlaying: secs(2),
			wantSubmits:    secs(150, 320),
			wantListens:    secs(0, 170),
		},
		{
			name:     "a gap without updates does not count",
			duration: track,
			run: func(s *listenSim) {
				s.play(100 * time.Second)
				s.sleep(8 * time.Hour)
				s.play(45 * time.Second)
			},
			wantNowPlaying: secs(2),
		},
		{
			name:     "short gaps between updates count",
			duration: track,
			run: func(s *listenSim) {
				for range 40 {
					s.sleep(4 * time.Second)
					s.pos += 4 * time.Second
					s.update()
				}
			},
			wantNowPlaying: secs(4),
			wantSubmits:    secs(152),
			wantListens:    secs(0),
		},
		{
			name:     "repeat one starts a new listen each loop",
			duration: track,
			run: func(s *listenSim) {
				s.play(200 * time.Second)
				s.restart("t", track)
				s.play(200 * time.Second)
			},
			wantNowPlaying: secs(2, 202),
			wantSubmits:    secs(150, 350),
			wantListens:    secs(0, 200),
		},
		{
			name:     "the listen starts when playback starts",
			duration: track,
			run: func(s *listenSim) {
				s.playing = false
				s.restart("t", track)
				s.pos = 30 * time.Second
				s.update()
				s.sleep(5 * time.Minute)
				s.playing = true
				s.update()
				s.play(150 * time.Second)
			},
			wantNowPlaying: secs(300 + 2),
			wantSubmits:    secs(300 + 150),
			wantListens:    secs(300),
		},
		{
			name:        "nothing is tracked without a track",
			run:         func(s *listenSim) { s.tr.Start("", 0); s.play(10 * min) },
			wantSubmits: nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newSim("t", tt.duration)
			tt.run(s)
			check := func(what string, got, want []time.Duration) {
				t.Helper()
				if !slices.Equal(got, want) {
					t.Errorf("%s at %v, want %v", what, got, want)
				}
			}
			check("now playing", s.nowPlaying, tt.wantNowPlaying)
			check("submit", s.submits, tt.wantSubmits)
			check("listen start", s.listens, tt.wantListens)
		})
	}
}

func TestListenTrackerSubmitCarriesTrack(t *testing.T) {
	var tr player.ListenTracker
	start := time.Unix(1_800_000_000, 0)
	tr.Start("track-1", 4*time.Second)
	tr.Update(start, 0, true)
	due := tr.Update(start.Add(3*time.Second), 3*time.Second, true)
	if !due.Submit || !due.NowPlaying || due.TrackID != "track-1" || !due.ListenStart.Equal(start) {
		t.Errorf("Update = %+v", due)
	}
}
