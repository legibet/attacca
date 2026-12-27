package app

import (
	"encoding/json"
	"errors"
	"log"
	"os"
	"sync"

	"github.com/legibet/attacca/internal/player"
)

// sessionOp is the pending disk operation for session.json.
type sessionOp uint8

const (
	sessionOpNone sessionOp = iota
	sessionOpWrite
	sessionOpDelete
)

// persistenceWorker runs all disk writes and deletes for settings.json and
// session.json on a single background goroutine. Pending updates coalesce
// per file so rapid bursts write only the latest state. The worker starts
// lazily on the first enqueue and shuts down idempotently on close.
type persistenceWorker struct {
	mu   sync.Mutex
	cond *sync.Cond

	started bool
	closed  bool
	busy    bool
	done    chan struct{}

	settingsPending bool
	settingsPath    string
	settingsData    settings
	settingsErrs    []func(error)

	sessionOp   sessionOp
	sessionPath string
	sessionData player.Session
}

func (w *persistenceWorker) ensureStartedLocked() {
	if w.started {
		return
	}
	if w.cond == nil {
		w.cond = sync.NewCond(&w.mu)
	}
	w.started = true
	w.done = make(chan struct{})
	go w.run()
}

// writeSettings enqueues st to be written to path. Multiple pending writes
// coalesce to the latest snapshot. If onErr is non-nil and the write fails,
// onErr is called from the worker goroutine after logging the error.
func (w *persistenceWorker) writeSettings(path string, st settings, onErr func(error)) {
	if path == "" {
		return
	}
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	w.ensureStartedLocked()
	w.settingsPending = true
	w.settingsPath = path
	w.settingsData = st
	if onErr != nil {
		w.settingsErrs = append(w.settingsErrs, onErr)
	}
	w.cond.Signal()
	w.mu.Unlock()
}

// writeSession enqueues s to be written to path, coalescing with any
// pending session write or delete.
func (w *persistenceWorker) writeSession(path string, s player.Session) {
	if path == "" {
		return
	}
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	w.ensureStartedLocked()
	w.sessionOp = sessionOpWrite
	w.sessionPath = path
	w.sessionData = s
	w.cond.Signal()
	w.mu.Unlock()
}

// deleteSession enqueues removal of path, superseding any pending session
// write so an earlier save never resurrects a deleted session.
func (w *persistenceWorker) deleteSession(path string) {
	if path == "" {
		return
	}
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	w.ensureStartedLocked()
	w.sessionOp = sessionOpDelete
	w.sessionPath = path
	w.sessionData = player.Session{}
	w.cond.Signal()
	w.mu.Unlock()
}

// flush waits until all currently queued and in-flight persistence
// operations have completed. It is a no-op if the worker was never started.
func (w *persistenceWorker) flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.started {
		return
	}
	for w.busy || w.settingsPending || w.sessionOp != sessionOpNone {
		w.cond.Wait()
	}
}

// close flushes all pending persistence operations and stops the worker
// goroutine. It is safe to call on a never-started worker or multiple times.
func (w *persistenceWorker) close() {
	w.mu.Lock()
	if w.closed {
		done := w.done
		w.mu.Unlock()
		if done != nil {
			<-done
		}
		return
	}
	w.closed = true
	if !w.started {
		w.mu.Unlock()
		return
	}
	done := w.done
	w.cond.Broadcast()
	w.mu.Unlock()
	<-done
}

func (w *persistenceWorker) run() {
	defer close(w.done)
	for {
		w.mu.Lock()
		for !w.settingsPending && w.sessionOp == sessionOpNone && !w.closed {
			w.cond.Wait()
		}
		if !w.settingsPending && w.sessionOp == sessionOpNone && w.closed {
			w.mu.Unlock()
			return
		}

		var (
			doSettings   bool
			settingsPath string
			settingsData settings
			settingsErrs []func(error)

			sessOp   sessionOp
			sessPath string
			sessData player.Session
		)
		if w.settingsPending {
			doSettings = true
			settingsPath = w.settingsPath
			settingsData = w.settingsData
			settingsErrs = w.settingsErrs
			w.settingsPending = false
			w.settingsErrs = nil
		}
		if w.sessionOp != sessionOpNone {
			sessOp = w.sessionOp
			sessPath = w.sessionPath
			sessData = w.sessionData
			w.sessionOp = sessionOpNone
			w.sessionData = player.Session{}
		}
		w.busy = true
		w.mu.Unlock()

		if doSettings {
			execWriteSettings(settingsPath, settingsData, settingsErrs)
		}
		switch sessOp {
		case sessionOpWrite:
			execWriteSession(sessPath, sessData)
		case sessionOpDelete:
			execDeleteSession(sessPath)
		}

		w.mu.Lock()
		w.busy = false
		if !w.settingsPending && w.sessionOp == sessionOpNone {
			w.cond.Broadcast()
		}
		w.mu.Unlock()
	}
}

func execWriteSettings(path string, st settings, onErrs []func(error)) {
	data, err := json.MarshalIndent(st, "", "\t")
	if err == nil {
		err = writeFileAtomic(path, data)
	}
	if err != nil {
		log.Printf("attacca: save settings: %v", err)
		for _, fn := range onErrs {
			fn(err)
		}
	}
}

func execWriteSession(path string, s player.Session) {
	data, err := json.Marshal(s)
	if err == nil {
		err = writeFileAtomic(path, data)
	}
	if err != nil {
		log.Printf("attacca: save session: %v", err)
	}
}

func execDeleteSession(path string) {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("attacca: %v", err)
	}
}
