package player

import "time"

const (
	// nowPlayingDelay is how long a track plays before it is reported as now
	// playing, so that tracks skipped quickly are not reported.
	nowPlayingDelay = 2 * time.Second
	// submitFraction and submitAfter set when a play is submitted: after
	// listening to this fraction of the track or this long, whichever comes
	// first.
	submitFraction = 0.75
	submitAfter    = 240 * time.Second
	// maxListenGap is the longest time between two updates that counts as
	// listening. A longer gap, such as system sleep, counts as nothing.
	maxListenGap = 5 * time.Second
	// restartBelow is the start of a track: a position that jumps back below
	// it from at least this far in restarts the listen.
	restartBelow = 5 * time.Second
)

// Due lists the reports that became due with an update.
type Due struct {
	// NowPlaying asks to report TrackID as now playing.
	NowPlaying bool
	// Submit asks to submit a play of TrackID that started at ListenStart.
	Submit      bool
	TrackID     string
	ListenStart time.Time
}

// ListenTracker decides when the current track is reported as now playing and
// when a play is submitted. It does no I/O and reads no clock: the controller
// calls Start when a track starts and Update with the time and playback state,
// and sends the reports that Update returns.
//
// The rules:
//
//   - Now playing is due once the track has been playing for 2 seconds of wall
//     time since it first played. A track replaced sooner is never reported. A
//     track paused before then is reported when it plays again.
//   - Listened time grows only between two updates while playing, by the wall
//     time between them; a gap longer than 5 seconds counts as nothing. A seek
//     therefore adds nothing and keeps what was counted.
//   - A play is submitted once listened time reaches 75% of the duration or
//     240 seconds, whichever is less, at most once per listen. Without a known
//     duration only the 240 seconds apply.
//   - A listen starts at the first update in which the track plays. A position
//     that jumps back below 5 seconds from at least 5 seconds in restarts the
//     track: a new listen begins, with nothing counted and a new submission
//     possible. A restart does not report now playing again.
//
// The zero value tracks nothing until Start is called.
type ListenTracker struct {
	trackID  string
	duration time.Duration

	firstPlayed time.Time // first playing update of the track
	reported    bool      // now playing was due

	listenStart time.Time // first playing update of the listen
	listened    time.Duration
	submitted   bool

	hasLast     bool
	last        time.Time
	lastPos     time.Duration
	lastPlaying bool
}

// Start begins tracking a track that has just started, from its beginning or
// from a restored position. The controller calls it for every start of a
// track, including each loop under repeat one, which starts a new listen and a
// new now-playing report. A duration of zero or less means unknown. An empty
// trackID stops tracking.
func (t *ListenTracker) Start(trackID string, duration time.Duration) {
	*t = ListenTracker{trackID: trackID, duration: duration}
}

// Update records the playback state at time now: the position in the track
// and whether it is playing. The controller calls it on every position change
// and every play or pause, for the track last passed to Start only.
func (t *ListenTracker) Update(now time.Time, position time.Duration, playing bool) Due {
	if t.trackID == "" {
		return Due{}
	}
	due := Due{TrackID: t.trackID}

	if t.hasLast {
		if gap := now.Sub(t.last); t.lastPlaying && gap > 0 && gap <= maxListenGap {
			t.listened += gap
		}
		// Submit for the time counted up to now before a restart resets it.
		t.checkSubmit(&due)
		if position < restartBelow && t.lastPos >= restartBelow {
			t.listenStart = time.Time{}
			t.listened = 0
			t.submitted = false
		}
	}
	t.hasLast, t.last, t.lastPos, t.lastPlaying = true, now, position, playing

	if playing {
		if t.firstPlayed.IsZero() {
			t.firstPlayed = now
		}
		if t.listenStart.IsZero() {
			t.listenStart = now
		}
		if !t.reported && now.Sub(t.firstPlayed) >= nowPlayingDelay {
			t.reported = true
			due.NowPlaying = true
		}
	}
	return due
}

func (t *ListenTracker) checkSubmit(due *Due) {
	if t.submitted || t.listenStart.IsZero() {
		return
	}
	threshold := submitAfter
	if t.duration > 0 {
		threshold = min(threshold, time.Duration(float64(t.duration)*submitFraction))
	}
	if t.listened >= threshold {
		t.submitted = true
		due.Submit = true
		due.ListenStart = t.listenStart
	}
}
