package player

import (
	"cmp"
	"strings"
	"time"

	"github.com/legibet/attacca/internal/audio"
)

// This file holds the controller's side of the engine: loading entries,
// following the engine's events, and the position. Everything here runs on
// the controller goroutine.
//
// Each track given to the engine has the ID of its load. The controller
// keeps which entry the current load and the successor's stand for, and
// ignores the events of other loads, which an earlier command replaced.

// load gives the engine the queue's current entry, starting at pos, and its
// successor.
func (c *Controller) load(pos time.Duration, paused bool) {
	cur, ok := c.queue.Current()
	if !ok {
		c.stopPlayback()
		return
	}
	c.listenUpdate() // count the listening up to now before replacing
	c.cur, c.next = c.newLoad(cur), loaded{}
	c.ready, c.buffering, c.paused = false, false, paused
	c.engine.Play(c.track(c.cur), pos, paused)
	c.duration = c.libraryDuration(cur.TrackID)
	c.output = 0
	c.resume = 0
	c.setAnchor(pos)
	c.armStall()
	c.syncSuccessor()
}

func (c *Controller) newLoad(e Entry) loaded {
	c.loads++
	return loaded{id: c.loads, entry: e}
}

func (c *Controller) track(l loaded) audio.Track {
	return audio.Track{ID: l.id, URL: c.cfg.StreamURL(l.entry.TrackID)}
}

// stopAt leaves nothing loaded, with the current entry ready to start at
// pos. The engine has stopped.
func (c *Controller) stopAt(pos time.Duration) {
	c.listenUpdate()
	c.cur, c.next = loaded{}, loaded{}
	c.ready, c.buffering = false, false
	c.resume = pos
	c.duration = 0
	if cur, ok := c.queue.Current(); ok {
		c.duration = c.libraryDuration(cur.TrackID)
	}
	c.output = 0
	c.stallGen++
	c.listen.Start("", 0)
	c.setAnchor(pos)
}

// stopPlayback stops the engine and leaves the current entry ready to start
// from its beginning.
func (c *Controller) stopPlayback() {
	if c.cur.id != 0 {
		c.engine.Stop()
	}
	c.stopAt(0)
}

// setPause pauses or resumes the engine. A pause ends a wait for audio; the
// engine tells of it again on Resume if it still waits. A request that
// changes nothing does nothing: the engine sends no event for it, so a wait
// for audio must stand.
//
// The anchor stays where the clock has it, which the ticks keep within
// resyncDrift of the engine: read now, the engine's position would not have
// a seek sent just before, as the engine has yet to run it.
func (c *Controller) setPause(paused bool) {
	if paused == c.paused {
		return
	}
	pos := c.position()
	c.paused, c.buffering = paused, false
	if paused {
		c.engine.Pause()
	} else {
		c.engine.Resume()
	}
	if c.ready {
		c.setAnchor(pos)
	}
}

func (c *Controller) seek(pos time.Duration) {
	pos = max(pos, 0)
	if c.duration > 0 {
		pos = min(pos, c.duration)
	}
	if c.cur.id == 0 {
		c.resume = pos
		c.setAnchor(pos)
		return
	}
	c.engine.Seek(pos)
	c.setAnchor(pos)
	if !c.ready || c.buffering {
		c.armStall() // the wait starts again, for the audio at pos
	}
}

// syncSuccessor gives the engine the queue's successor when it has changed.
// The successor kept is not given again, so that the engine keeps the track
// it has opened.
func (c *Controller) syncSuccessor() {
	if c.cur.id == 0 {
		return
	}
	want, ok := c.queue.Peek()
	switch {
	case ok && c.next.id != 0 && c.next.entry.ID == want.ID, !ok && c.next.id == 0:
		return
	case !ok:
		c.next = loaded{}
		c.engine.SetNext(audio.Track{})
		return
	}
	c.next = c.newLoad(want)
	c.engine.SetNext(c.track(c.next))
}

func (c *Controller) handle(ev audio.Event) {
	switch e := ev.(type) {
	case audio.Started:
		switch {
		case e.ID == c.cur.id:
			c.started(e)
		case e.ID == c.next.id:
			c.advance(e)
		case c.overtook(e.ID):
			c.moveOn()
		}
	case audio.Buffering:
		c.setBuffering(e)
	case audio.Ended:
		if e.ID == c.cur.id {
			c.moveOn()
		}
	case audio.Failed:
		c.failed(e)
	case audio.OutputRate:
		if e.ID == c.cur.id {
			c.output = e.Rate
		}
	case audio.DeviceLost:
		// The listener took the device away: wait for Play. The loss holds
		// for whatever is loaded now, whatever its ID: a load or a Resume
		// the engine ran after it would play on another device.
		if c.cur.id != 0 {
			c.setPause(true)
		}
	}
}

// started follows the start of the current entry, the first after a load.
// The engine starts it where it was asked to, which the anchor holds
// already: a seek made since the engine sent Started has moved it, and
// reading the engine's position here would not have that seek yet.
func (c *Controller) started(e audio.Started) {
	c.ready = true
	c.stallGen++
	c.duration = cmp.Or(c.duration, e.Duration)
	c.output = e.Output
	c.listen.Start(c.cur.entry.TrackID, c.duration)
	c.setAnchor(c.anchor.Position)
}

// advance follows the engine's move to the successor, which it has made by
// itself, so nothing here may seek, stop or reload unless the queue now
// wants another entry.
func (c *Controller) advance(e audio.Started) {
	c.listenUpdate()
	c.queue.Advance(Auto)
	if cur, _ := c.queue.Current(); cur.ID != c.next.entry.ID {
		c.load(0, c.paused)
		return
	}
	c.cur, c.next = c.next, loaded{}
	c.buffering = false
	c.duration = cmp.Or(c.libraryDuration(c.cur.entry.TrackID), e.Duration)
	c.output = e.Output
	c.listen.Start(c.cur.entry.TrackID, c.duration)
	// Negative until the previous track's tail has played.
	c.setAnchor(c.engine.Position())
	c.syncSuccessor()
}

// overtook reports whether id is a successor given to the engine for the
// current entry and replaced since: every such load comes after the
// current entry's, and the live successor's is c.next. The replacement
// reached the engine after it had moved on to that load, or found it
// failed.
func (c *Controller) overtook(id uint64) bool {
	return c.cur.id != 0 && id > c.cur.id && id != c.next.id
}

// moveOn goes on from the end of the current entry to the entry the queue
// gives next, or stops at the first entry at the end of the queue. It
// follows an end the engine had no successor for, as one that came too late,
// and a move of the engine to a successor the queue no longer has next.
func (c *Controller) moveOn() {
	c.listenUpdate()
	if c.queue.Advance(Auto) {
		c.stopPlayback()
		return
	}
	c.load(0, c.paused)
}

// setBuffering follows the engine's wait for audio of the current entry,
// during which the position stands. A wait lasting the stall timeout stops
// playback. The engine ends a wait as it pauses, and an event it sent before
// the pause reached it says nothing then.
func (c *Controller) setBuffering(e audio.Buffering) {
	if e.ID != c.cur.id || !c.ready || c.paused || e.On == c.buffering {
		return
	}
	c.buffering = e.On
	if e.On {
		c.armStall()
	} else {
		c.stallGen++
	}
	c.setAnchor(c.engine.Position())
}

// failed stops playback at the failed track with the engine's reason. A
// successor fails when its turn comes, at its start.
func (c *Controller) failed(e audio.Failed) {
	switch {
	case e.ID == c.cur.id:
		c.stopAt(c.engine.Position())
	case e.ID == c.next.id:
		c.listenUpdate()
		c.queue.Advance(Auto)
		c.stopAt(0)
	case c.overtook(e.ID):
		c.moveOn()
		return
	default:
		return
	}
	c.errText = "Couldn’t play the track: " + strings.TrimSuffix(e.Err.Error(), ".") + "."
}

// applyVolume sets the engine's gain: the cube of the volume, so that equal
// steps sound like equal changes in loudness, and zero while muted.
func (c *Controller) applyVolume() {
	gain := 0.0
	if !c.muted {
		v := float64(c.volume) / 100
		gain = v * v * v
	}
	c.engine.SetVolume(gain)
}

func (c *Controller) advancing() bool {
	return c.ready && !c.paused && !c.buffering
}

// setAnchor anchors the position at pos now and feeds the listen tracker.
func (c *Controller) setAnchor(pos time.Duration) {
	c.anchor = Anchor{Time: time.Now(), Position: pos, Advancing: c.advancing()}
	c.tickGen++
	if c.anchor.Advancing {
		c.errText = ""
		c.armTick()
	}
	c.listenUpdate()
}

func (c *Controller) listenUpdate() {
	if !c.ready {
		return
	}
	c.report(c.listen.Update(time.Now(), c.position(), c.anchor.Advancing))
}

func (c *Controller) armTick() {
	gen := c.tickGen
	time.AfterFunc(c.cfg.TickInterval, func() {
		c.post(func() {
			if gen == c.tickGen && c.anchor.Advancing {
				c.tick()
			}
		})
	})
}

// tick feeds the listen tracker, and moves the anchor to the engine's
// position when the clock has drifted from it.
func (c *Controller) tick() {
	// Compared before PositionAt clamps it, the anchor may be negative.
	pos, now := c.engine.Position(), time.Now()
	if (pos - c.anchor.Position - now.Sub(c.anchor.Time)).Abs() > resyncDrift {
		c.anchor = Anchor{Time: now, Position: pos, Advancing: true}
	}
	c.listenUpdate()
	c.armTick()
}

// armStall starts the stall timer. Loading or waiting for audio for longer
// than the stall timeout stops playback where it stands: until then the
// stream reconnects by itself, and after it Play tries again.
func (c *Controller) armStall() {
	c.stallGen++
	gen := c.stallGen
	time.AfterFunc(c.cfg.StallTimeout, func() {
		c.post(func() {
			if gen == c.stallGen && c.cur.id != 0 && (!c.ready || c.buffering) {
				// The device has played out what it held, so the engine's
				// position is where the sound stopped.
				pos := c.engine.Position()
				c.engine.Stop()
				c.stopAt(pos)
				c.errText = "The server stopped sending the track."
			}
		})
	})
}

func (c *Controller) libraryDuration(trackID string) time.Duration {
	if c.cfg.Duration == nil {
		return 0
	}
	return c.cfg.Duration(trackID)
}
