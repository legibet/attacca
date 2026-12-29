package app

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
)

// fileOp is a queued write or removal for one path in a fileWriter.
type fileOp struct {
	path   string
	remove bool
	data   []byte
	onErr  []func(error)
}

// fileWriter serializes background writes and removals for state files
// (settings.json and session.json). Rapid updates to the same path coalesce so
// only the latest snapshot is written, and a removal supersedes any pending
// write for that path.
type fileWriter struct {
	mu      sync.Mutex
	cond    *sync.Cond
	pending map[string]*fileOp
	order   []string
	running bool
}

func newFileWriter() *fileWriter {
	w := &fileWriter{pending: map[string]*fileOp{}}
	w.cond = sync.NewCond(&w.mu)
	return w
}

// write enqueues a durable atomic write of data to path. If an error occurs,
// onErr (if non-nil) is called on the writer goroutine.
func (w *fileWriter) write(path string, data []byte, onErr func(error)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	op, ok := w.pending[path]
	if ok && !op.remove {
		op.data = data
		if onErr != nil {
			op.onErr = append(op.onErr, onErr)
		}
	} else {
		op = &fileOp{path: path, data: data}
		if onErr != nil {
			op.onErr = []func(error){onErr}
		}
		w.pending[path] = op
		if !ok {
			w.order = append(w.order, path)
		}
	}
	w.startLocked()
}

// remove enqueues removing path, cancelling any pending write for that path.
// If an error occurs, onErr (if non-nil) is called on the writer goroutine.
func (w *fileWriter) remove(path string, onErr func(error)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	op := &fileOp{path: path, remove: true}
	if onErr != nil {
		op.onErr = []func(error){onErr}
	}
	if _, ok := w.pending[path]; !ok {
		w.order = append(w.order, path)
	}
	w.pending[path] = op
	w.startLocked()
}

// flush blocks until all operations enqueued so far have completed.
func (w *fileWriter) flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	for w.running || len(w.order) > 0 {
		w.cond.Wait()
	}
}

func (w *fileWriter) startLocked() {
	if w.running {
		return
	}
	w.running = true
	go w.run()
}

func (w *fileWriter) run() {
	for {
		w.mu.Lock()
		if len(w.order) == 0 {
			w.order = w.order[:0]
			w.running = false
			w.cond.Broadcast()
			w.mu.Unlock()
			return
		}
		path := w.order[0]
		w.order[0] = ""
		w.order = w.order[1:]
		op := w.pending[path]
		delete(w.pending, path)
		w.mu.Unlock()

		var err error
		if op.remove {
			err = os.Remove(op.path)
			if err == nil {
				syncDir(filepath.Dir(op.path))
			}
		} else {
			err = writeFileDurable(op.path, op.data)
		}
		if err != nil {
			for _, fn := range op.onErr {
				fn(err)
			}
		}
	}
}

// writeFileDurable writes data to path through a temporary file beside it,
// syncing the temporary file before closing and renaming it, and performing a
// best-effort parent directory sync on Unix.
func writeFileDurable(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Sync()
	}
	err = errors.Join(err, tmp.Close())
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	syncDir(dir)
	return nil
}

// syncDir performs a best-effort fsync on dir on Unix platforms so directory
// entry updates survive sudden power loss.
func syncDir(dir string) {
	if onWindows {
		return
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}
