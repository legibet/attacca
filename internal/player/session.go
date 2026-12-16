package player

import (
	"fmt"
	"math/rand/v2"
	"time"
)

// SessionVersion is the version of the Session format that Restore accepts.
// It changes whenever the format does; a session of another version is not
// restored.
const SessionVersion = 1

// Session is what the app saves to restore playback on the next launch.
type Session struct {
	Version  int      `json:"version"`
	Queue    Snapshot `json:"queue"`
	Position float64  `json:"position"` // seconds into the current entry
	Volume   int      `json:"volume"`
	Muted    bool     `json:"muted"`
}

// Session returns the current session. It does not wait for the controller
// goroutine.
func (c *Controller) Session() Session {
	c.mu.Lock()
	s, q := c.published, c.snapshot
	c.mu.Unlock()
	return Session{
		Version:  SessionVersion,
		Queue:    q,
		Position: s.PositionAt(time.Now()).Seconds(),
		Volume:   s.Volume,
		Muted:    s.Muted,
	}
}

// Restore stops playback and replaces the queue, position, volume and mute
// with s. Nothing is loaded and nothing plays: the next Toggle or Resume
// starts the current entry at the restored position. An invalid session
// changes nothing and returns an error.
func (c *Controller) Restore(s Session) error {
	if s.Version != SessionVersion {
		return fmt.Errorf("player: restore session: unsupported version %d", s.Version)
	}
	if err := New(rand.New(rand.NewPCG(0, 0))).Restore(s.Queue); err != nil {
		return err
	}
	c.post(func() {
		c.stopPlayback()
		_ = c.queue.Restore(s.Queue) // valid, as checked above
		c.volume = max(0, min(s.Volume, 100))
		c.muted = s.Muted
		c.applyVolume()
		c.errText = ""
		c.stopAt(time.Duration(max(s.Position, 0) * float64(time.Second)))
	})
	return nil
}
