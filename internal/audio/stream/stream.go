// Package stream reads a file from an HTTP server as an io.ReadSeeker. It
// keeps a bounded window of the file in memory around the read offset, fills
// it with one ranged GET at a time, and makes the request again from where it
// broke when the connection fails.
package stream

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// ahead is how far past the read offset the window fills. The body is
	// read only while the window has room, so the connection throttles
	// itself.
	ahead = 32 << 20
	// behind is what the window keeps before the read offset at least, for
	// decoders that step back a little.
	behind = 8 << 20
	// readThrough is the longest gap after the window that a Read waits to
	// be filled from the open request instead of starting another.
	readThrough = 256 << 10

	backoffMin = 500 * time.Millisecond
	backoffMax = 8 * time.Second
)

// backoff is how long a request waits after n requests in a row failed.
// Tests shorten it.
var backoff = func(n int) time.Duration {
	return min(backoffMin<<min(n-1, 5), backoffMax)
}

// An Error is a permanent failure of a stream: the URL is not one to fetch,
// the server refused the file or sent something that is not the file, or the
// file changed while it was read.
// Message is meant for the listener; it is the server's own when it gave one.
type Error struct {
	Message string
}

func (e *Error) Error() string { return "stream: " + e.Message }

// A Reader reads one file over HTTP. Read, Seek and Size are for one
// goroutine; Close may come from any, and unblocks a Read in progress.
type Reader struct {
	client *http.Client
	req    *http.Request // the GET without a context or a Range
	ctx    context.Context
	cancel context.CancelCauseFunc
	done   chan struct{} // closed when run returns

	mu   sync.Mutex
	cond *sync.Cond // broadcast on every change below and when ctx ends

	// size, validator and ring are set by the first response, before Open
	// returns, and never change after.
	size      int64  // -1 until the first response
	validator string // ETag, else Last-Modified; "" when the server sends neither
	ring      []byte // the window; byte x of the file lives at ring[x%len(ring)]

	pos        int64 // the read offset
	start, end int64 // the window holds the bytes [start, end)
	// gen counts the times a Read moved the window elsewhere. The request
	// of an older generation stops and its bytes are dropped.
	gen  int
	stop context.CancelFunc // cancels the request in flight
	err  error              // the permanent error that ended run
}

// Open starts reading rawURL, an http or https URL. It returns once the
// response headers are in, and retries until then like a request that broke.
// ctx bounds the life of the Reader: once it ends, Read returns its cause.
// client must have no overall timeout; dial, TLS and response-header timeouts
// are fine.
func Open(ctx context.Context, client *http.Client, rawURL string) (*Reader, error) {
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil || req.URL.Scheme != "http" && req.URL.Scheme != "https" || req.URL.Host == "" {
		// Messages never quote the URL: it may carry credentials.
		return nil, &Error{"the address is not an http or https URL"}
	}
	r := &Reader{client: client, req: req, size: -1, done: make(chan struct{})}
	r.cond = sync.NewCond(&r.mu)
	r.ctx, r.cancel = context.WithCancelCause(ctx)
	context.AfterFunc(r.ctx, func() {
		r.mu.Lock()
		r.cond.Broadcast()
		r.mu.Unlock()
	})
	go r.run()

	r.mu.Lock()
	for r.size < 0 && r.err == nil && r.ctx.Err() == nil {
		r.cond.Wait()
	}
	opened := r.size >= 0
	err = r.err
	if err == nil {
		err = context.Cause(r.ctx)
	}
	r.mu.Unlock()
	if !opened {
		_ = r.Close()
		return nil, err
	}
	return r, nil
}

// Size returns the length of the file in bytes.
func (r *Reader) Size() int64 { return r.size }

// Read reads from the read offset. It blocks until there are bytes, the end
// of the file, a permanent error (an *Error) or the end of the Reader. Bytes
// in the window are served from memory; an offset outside it, after a Seek,
// starts a request there.
func (r *Reader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for {
		if err := context.Cause(r.ctx); err != nil {
			return 0, err
		}
		if r.pos >= r.size {
			return 0, io.EOF
		}
		if r.pos >= r.start && r.pos < r.end {
			c := int64(len(r.ring))
			at := r.pos % c
			n := copy(p, r.ring[at:min(c, at+r.end-r.pos)])
			r.pos += int64(n)
			r.cond.Broadcast()
			return n, nil
		}
		if r.err != nil {
			return 0, r.err
		}
		if r.pos < r.start || r.pos > r.end+readThrough {
			r.start, r.end = r.pos, r.pos
			r.gen++
			if r.stop != nil {
				r.stop()
			}
			r.cond.Broadcast()
		}
		r.cond.Wait()
	}
}

// Seek sets the read offset. It does no I/O: only a Read at a far offset
// costs a request.
func (r *Reader) Seek(offset int64, whence int) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch whence {
	case io.SeekStart:
	case io.SeekCurrent:
		offset += r.pos
	case io.SeekEnd:
		offset += r.size
	default:
		return r.pos, errors.New("stream: invalid whence")
	}
	if offset < 0 {
		return r.pos, errors.New("stream: negative position")
	}
	r.pos = offset
	r.cond.Broadcast()
	return offset, nil
}

// Close stops the request in flight and waits for it to end. A Read blocked
// in another goroutine returns os.ErrClosed.
func (r *Reader) Close() error {
	r.cancel(os.ErrClosed)
	<-r.done
	return nil
}

// room is how many bytes the window takes at its end now. It is zero while
// the read offset lies outside the window's reach, until a Read moves the
// window there.
func (r *Reader) room() int64 {
	if r.size < 0 {
		return 1 // the first request, which learns the size
	}
	if r.pos < r.start || r.pos > r.end+readThrough {
		return 0
	}
	return max(0, min(r.size, r.pos+ahead)-r.end)
}

// run makes the requests that fill the window, one at a time, for the life
// of the Reader.
func (r *Reader) run() {
	defer close(r.done)
	failures := 0 // requests in a row that failed
	for {
		r.mu.Lock()
		for r.ctx.Err() == nil && r.room() == 0 {
			r.cond.Wait()
		}
		if r.ctx.Err() != nil {
			r.mu.Unlock()
			return
		}
		off, gen := r.end, r.gen
		ctx, stop := context.WithCancel(r.ctx)
		r.stop = stop
		r.mu.Unlock()

		if failures > 0 && !sleep(ctx, backoff(failures)) {
			stop()
			failures = 0 // a Read moved the window: try there at once
			continue
		}
		got, err := r.fetch(ctx, off, gen)
		stop()

		r.mu.Lock()
		moved := r.gen != gen || r.ctx.Err() != nil
		if _, ok := errors.AsType[*Error](err); ok && !moved {
			r.err = err
			r.cond.Broadcast()
			r.mu.Unlock()
			return
		}
		r.mu.Unlock()
		switch {
		case err == nil || moved:
			failures = 0
		case got > 0:
			failures = 1
		default:
			failures++
		}
	}
}

// fetch requests the file from off and copies the body into the window as
// the window takes it. It returns the bytes it added and nil once the window
// holds the file to its end, or was moved by a Read. A body that ends before
// the end of the file is a request that broke.
func (r *Reader) fetch(ctx context.Context, off int64, gen int) (int64, error) {
	req := r.req.Clone(ctx)
	req.Header.Set("Range", "bytes="+strconv.FormatInt(off, 10)+"-")
	resp, err := r.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if err := r.accept(resp, off); err != nil {
		return 0, err
	}

	var got int64
	for {
		r.mu.Lock()
		for r.gen == gen && r.ctx.Err() == nil && r.end < r.size && r.room() == 0 {
			r.cond.Wait()
		}
		if r.gen != gen || r.ctx.Err() != nil || r.end == r.size {
			r.mu.Unlock()
			return got, nil
		}
		// The body is read into the ring outside the lock. Its slots lie
		// past the end of the window, where no Read looks, and the start
		// moves first so that they are free.
		c := int64(len(r.ring))
		at := r.end % c
		n := min(r.room(), c-at)
		r.start = max(r.start, r.end+n-c)
		buf := r.ring[at : at+n]
		r.mu.Unlock()

		m, err := resp.Body.Read(buf)

		r.mu.Lock()
		if r.gen == gen {
			r.end += int64(m)
			got += int64(m)
			r.cond.Broadcast()
		}
		r.mu.Unlock()
		if err == io.EOF && off+got == r.size {
			return got, nil
		}
		if err == io.EOF {
			err = io.ErrUnexpectedEOF
		}
		if err != nil {
			return got, err
		}
	}
}

// accept checks that resp carries the file from off to its end. The first
// response fixes the size and the validator, and later ones must match them.
func (r *Reader) accept(resp *http.Response, off int64) error {
	switch {
	case resp.StatusCode >= 500:
		return fmt.Errorf("stream: HTTP %s", resp.Status) // retried
	case resp.StatusCode >= 400:
		return refusal(resp, "the server answered "+resp.Status)
	}
	// Navidrome answers a failed Subsonic call with status 200 and a JSON
	// body.
	if typ, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); isText(typ) {
		return refusal(resp, "the server sent "+typ+" instead of audio")
	}

	var size int64
	switch resp.StatusCode {
	case http.StatusOK:
		if off != 0 {
			return &Error{"the server does not support range requests"}
		}
		size = resp.ContentLength
		if size < 0 {
			return &Error{"the server did not give the file's size"}
		}
	case http.StatusPartialContent:
		// Navidrome serves the file with http.ServeContent, which answers
		// "bytes=off-" with the rest of the file.
		var first, last int64
		_, err := fmt.Sscanf(resp.Header.Get("Content-Range"), "bytes %d-%d/%d", &first, &last, &size)
		if err != nil || first != off || last != size-1 || last < first {
			return &Error{"the server sent an unexpected Content-Range"}
		}
	default:
		return &Error{"the server answered " + resp.Status}
	}
	validator := resp.Header.Get("ETag")
	if validator == "" {
		validator = resp.Header.Get("Last-Modified")
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.size < 0 {
		r.size, r.validator = size, validator
		r.ring = make([]byte, min(size, ahead+behind))
		r.cond.Broadcast()
		return nil
	}
	if size != r.size || validator != r.validator {
		return &Error{"the file changed on the server"}
	}
	return nil
}

func isText(mediaType string) bool {
	return strings.HasPrefix(mediaType, "text/") ||
		strings.HasSuffix(mediaType, "json") ||
		strings.HasSuffix(mediaType, "xml")
}

// refusal is the Error for a response that is not the file: the Subsonic
// error's message in its JSON body, else fallback.
func refusal(resp *http.Response, fallback string) *Error {
	typ, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if !isText(typ) {
		return &Error{fallback}
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	var j struct {
		Response struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		} `json:"subsonic-response"`
	}
	if json.Unmarshal(body, &j) == nil && j.Response.Error.Message != "" {
		return &Error{j.Response.Error.Message}
	}
	return &Error{fallback}
}

// sleep waits for d and reports whether ctx was still alive then.
func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}
