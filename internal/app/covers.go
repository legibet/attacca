package app

import (
	"bytes"
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"image"
	_ "image/gif" // covers come as JPEG, PNG, WebP and now and then GIF
	_ "image/jpeg"
	_ "image/png"
	"io/fs"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	_ "golang.org/x/image/webp"

	"github.com/legibet/attacca/internal/library"
)

// fetchFunc returns the encoded bytes of a cover scaled to size pixels on
// its longest side, or the cover as it is when it is no larger, as the
// server's getCoverArt sends it. An error that wraps errCoverPermanent says
// that fetching again would fail the same way; the cache tries other
// failures again on its own.
type fetchFunc func(ctx context.Context, cover library.Cover, size int) ([]byte, error)

// errCoverPermanent marks a failure to fetch a cover that fetching it again
// would repeat, as a cover the server does not have.
var errCoverPermanent = errors.New("permanent failure")

// coverCache loads album covers for the views and keeps them.
//
// A view in view asks for its cover at a size in pixels (request), and the
// cache fetches it at that size: the server scales it, and the picture it
// sends is the bitmap drawn. Until that size is ready the view shows the
// copy of the cover loaded closest to it (lookup). A cover's identity in
// the cache is its library.Cover, whose hash changes with the picture; the
// fetch function turns it into a request and adds what changes from
// request to request, such as authentication.
//
// Fetched bytes are kept on disk. They are decoded off the main thread, a
// few at a time, and a bitmap keeps its pixels while it stays in memory,
// so that a texture the GPU let go is uploaded again without decoding.
// Memory keeps for sure the copies asked for and those shown by views in
// view (show), whatever they take, and besides them up to limit bytes of
// others, least recently shown first out, so that scrolling back or
// returning to a page finds them decoded. A view out of view, as on a page
// the router keeps out of sight, holds nothing: its covers count among the
// others, and load again when it comes back into view after they went.
// Once no cover has been asked for, loading or finished loading for a
// while (quiet), the heap is given back to the system: decoded pixels are
// Go heap, which the runtime lets grow past what is live and collects only
// as allocation asks, so the pixels of covers let go would stay in memory
// while the app sits idle or only plays. A request still waiting when its
// view lets it go, as a cover scrolled out of view, is dropped; one
// already fetching finishes into the disk cache without being decoded.
//
// A cover that fails to load for a reason that may pass, as a network
// error, is tried again after each delay of retry while a view asks for
// it, then given up. Another failure, as bytes that do not decode, is not.
// A view that comes to a failed cover, or back to it, tries again at once,
// unless it failed less than the first delay ago. A failed cover no view
// asks for is forgotten.
type coverCache struct {
	fetch     fetchFunc
	dir       string          // the disk cache, or "" for none
	post      func(func())    // runs a function on the main thread
	limit     int             // bytes of bitmaps kept in memory besides those asked for or shown
	diskLimit int64           // bytes of the disk cache kept across pruning
	retry     []time.Duration // delays before trying a failed cover again
	quiet     time.Duration   // with no cover asked for or loading, before the heap goes back to the system

	mu          sync.Mutex
	covers      map[library.Cover]*coverCopies
	ready       list.List     // of ready *coverEntry, most recently shown first
	queue       []*coverEntry // waiting for a fetch slot, newest last
	starting    bool          // the queue starts once the handler asking is over
	running     int
	idle        *time.Timer // gives the heap back once the cache has been quiet, nil before any activity
	diskWritten int64       // bytes written to the disk cache since the last prune began
	pruning     bool        // a pruneDir goroutine is currently running
}

// Limits of the cover pipeline.
const (
	coverFetchSlots = 6
	// coverMaxPixels is the most pixels of a cover decoded, past any size
	// views ask for: a server that sends a larger picture than asked
	// cannot make the app decode one of hundreds of megabytes. A larger
	// cover shows its placeholder, or another copy loaded.
	coverMaxPixels = 4096 * 4096
	// coverMemoryLimit is the bytes of bitmaps kept besides those in view,
	// whatever the window's size: about a screen of grid covers.
	coverMemoryLimit = 32 << 20
	coverDiskLimit   = 512 << 20 // bytes of the disk cache
	// coverTempMaxAge is how old a .tmp-* file in the cover cache must be
	// before pruneDir treats it as an orphan from a crashed process.
	coverTempMaxAge = time.Hour
)

// newCoverCache returns covers fetched with fetch and cached in dir, which may
// be empty for no disk cache. post runs a function on the main thread.
func newCoverCache(fetch fetchFunc, dir string, post func(func())) *coverCache {
	cv := &coverCache{
		fetch:     fetch,
		dir:       dir,
		post:      post,
		limit:     coverMemoryLimit,
		diskLimit: coverDiskLimit,
		retry:     []time.Duration{2 * time.Second, 10 * time.Second, 30 * time.Second},
		quiet:     10 * time.Second,
		covers:    map[library.Cover]*coverCopies{},
	}
	if dir != "" {
		cv.mu.Lock()
		cv.startPruneLocked()
		cv.mu.Unlock()
	}
	return cv
}

// coverCopies are the copies of a cover in the cache, by size, and the
// signal that tells the views of the cover as a copy becomes ready. It
// lives while it has a copy, which a view in view's request is.
type coverCopies struct {
	sizes   map[int]*coverEntry
	changed *ui.Signal[struct{}]
}

type coverState uint8

const (
	coverQueued coverState = iota
	coverFetching
	coverReady
	coverFailed
)

type coverEntry struct {
	cover  library.Cover
	size   int // asked for: the picture's longest side is at most this
	state  coverState
	wanted int  // requests of views in view
	shown  int  // views in view showing it
	served bool // its bytes came from the server, not the disk cache

	// bitmap is the picture while it is in memory: nil before it is
	// ready and once the cache lets it go, which a view that held it
	// out of view finds.
	bitmap        *ui.Bitmap
	width, height int           // the bitmap's, kept when it goes
	cost          int           // bytes the bitmap keeps
	elem          *list.Element // in ready

	failures int         // failed loads so far
	failedAt time.Time   // of the latest
	retry    *time.Timer // tries it again, nil for none
}

// request asks for the cover at size, which starts loading if it is new,
// until release gives the request back, and returns its entry and the
// signal that tells as a copy of the cover becomes ready. Main thread.
func (cv *coverCache) request(cover library.Cover, size int) (*coverEntry, *ui.Signal[struct{}]) {
	cv.mu.Lock()
	defer cv.mu.Unlock()
	var e *coverEntry
	if c := cv.covers[cover]; c != nil {
		e = c.sizes[size]
	}
	switch {
	case e == nil:
		e = cv.newEntryLocked(cover, size)
		cv.queueLocked(e)
	case e.state == coverFailed && time.Since(e.failedAt) >= cv.retry[0]:
		// A view coming and going in quick succession, as rows passing
		// by, does not make it try each time.
		cv.queueLocked(e)
	}
	e.wanted++
	cv.activeLocked()
	return e, cv.covers[cover].changed
}

// release gives back a request. A cover no view asks for any more leaves
// the queue, is forgotten if it failed, or counts against the limit from
// now on. Main thread.
func (cv *coverCache) release(e *coverEntry) {
	cv.mu.Lock()
	defer cv.mu.Unlock()
	e.wanted--
	if e.wanted > 0 {
		return
	}
	switch e.state {
	case coverQueued:
		if i := slices.Index(cv.queue, e); i >= 0 {
			cv.queue = slices.Delete(cv.queue, i, i+1)
		}
		cv.removeLocked(e)
	case coverFailed:
		if e.retry != nil {
			e.retry.Stop()
		}
		cv.removeLocked(e)
	case coverReady:
		cv.evictLocked()
	}
}

// lookup returns the ready copy of a cover at size, or failing that the
// copy loaded closest to it, the smallest larger one before the largest
// smaller, and nil when no copy is ready. Main thread.
func (cv *coverCache) lookup(cover library.Cover, size int) *coverEntry {
	cv.mu.Lock()
	defer cv.mu.Unlock()
	c := cv.covers[cover]
	if c == nil {
		return nil
	}
	var best *coverEntry
	for s, e := range c.sizes {
		if e.state != coverReady {
			continue
		}
		switch {
		case best == nil,
			s >= size && (best.size < size || s < best.size),
			s < size && best.size < size && s > best.size:
			best = e
		}
	}
	return best
}

// show records that a view in view shows e, a ready copy, which stays in
// memory until hide. Main thread.
func (cv *coverCache) show(e *coverEntry) {
	cv.mu.Lock()
	defer cv.mu.Unlock()
	e.shown++
	cv.ready.MoveToFront(e.elem)
}

// hide records that a view no longer shows e, which counts among the
// others from now on, the most recently shown. Main thread.
func (cv *coverCache) hide(e *coverEntry) {
	cv.mu.Lock()
	defer cv.mu.Unlock()
	e.shown--
	cv.ready.MoveToFront(e.elem)
}

// activeLocked records that a cover was asked for or finished loading, and
// puts off giving the heap back until the cache has been quiet for
// cv.quiet.
func (cv *coverCache) activeLocked() {
	if cv.idle == nil {
		cv.idle = time.AfterFunc(cv.quiet, cv.quieted)
	} else {
		cv.idle.Reset(cv.quiet)
	}
}

// quieted gives the heap back to the system, unless a cover is loading or
// waiting to, whose end puts it off again. It runs on the idle timer's
// goroutine.
func (cv *coverCache) quieted() {
	cv.mu.Lock()
	loading := cv.running > 0 || len(cv.queue) > 0
	cv.mu.Unlock()
	if !loading {
		debug.FreeOSMemory()
	}
}

// queueLocked puts e in the queue, which starts once the handler asking is
// over: a request made and given back within it, as views come and go
// while a list scrolls, leaves the queue before it costs anything.
func (cv *coverCache) queueLocked(e *coverEntry) {
	if e.retry != nil {
		e.retry.Stop()
		e.retry = nil
	}
	e.state = coverQueued
	cv.queue = append(cv.queue, e)
	if !cv.starting {
		cv.starting = true
		cv.post(func() {
			cv.mu.Lock()
			defer cv.mu.Unlock()
			cv.starting = false
			cv.startLocked()
		})
	}
}

// startLocked starts fetching the newest requests while slots are free:
// after a fast scroll, the covers in view now come first.
func (cv *coverCache) startLocked() {
	for cv.running < coverFetchSlots && len(cv.queue) > 0 {
		last := len(cv.queue) - 1
		e := cv.queue[last]
		cv.queue[last] = nil // the queue's array keeps no entry it let go
		cv.queue = cv.queue[:last]
		e.state = coverFetching
		cv.running++
		go cv.run(e)
	}
}

// run loads a cover on its own goroutine and hands it to the main thread.
func (cv *coverCache) run(e *coverEntry) {
	data, served, err := cv.bytes(e.cover, e.size)
	transient := err != nil && !errors.Is(err, errCoverPermanent)
	var bmp *ui.Bitmap
	var cost int
	if err == nil && cv.stillWanted(e) {
		bmp, cost, err = decodeCover(data)
		if err != nil && !errors.Is(err, errCoverTooLarge) && cv.dir != "" {
			// Bytes that do not decode, as a cut-off download, are
			// fetched anew when a view next comes to the cover.
			_ = os.Remove(cv.cachePath(e.cover, e.size))
		}
	}
	cv.post(func() { cv.finish(e, bmp, cost, served, err, transient) })

	cv.mu.Lock()
	cv.running--
	cv.startLocked()
	cv.mu.Unlock()
}

func (cv *coverCache) stillWanted(e *coverEntry) bool {
	cv.mu.Lock()
	defer cv.mu.Unlock()
	return e.wanted > 0
}

// finish records the outcome of loading e, whose bytes the server sent
// when served, schedules the next try of a transient failure, and tells
// the views of a copy ready. Main thread.
func (cv *coverCache) finish(e *coverEntry, bmp *ui.Bitmap, cost int, served bool, err error, transient bool) {
	cv.mu.Lock()
	cv.activeLocked()
	var changed *ui.Signal[struct{}]
	switch {
	case err != nil:
		e.state = coverFailed
		e.failures++
		e.failedAt = time.Now()
		n := e.failures
		switch {
		case e.wanted == 0:
			cv.removeLocked(e)
		case transient && n <= len(cv.retry):
			e.retry = time.AfterFunc(cv.retry[n-1], func() {
				cv.mu.Lock()
				defer cv.mu.Unlock()
				// Unless a view tried it again first, or none asks for it.
				if e.failures == n && e.state == coverFailed && e.wanted > 0 {
					cv.queueLocked(e)
				}
			})
		}
	case bmp == nil && e.wanted > 0:
		// Nobody asked for it when it was fetched, but a view came back
		// since: its bytes are on disk, or fetched again.
		cv.queueLocked(e)
	case bmp == nil:
		// Nobody asks for it: its bytes are on disk.
		cv.removeLocked(e)
	default:
		e.served = served
		cv.storeLocked(e, bmp, cost)
		changed = cv.covers[e.cover].changed
	}
	cv.mu.Unlock()
	// Told once the cache is unlocked: a write outside a handler runs
	// the views' effects at once, which look the cover up.
	if changed != nil {
		changed.Set(struct{}{})
	}
}

func (cv *coverCache) newEntryLocked(cover library.Cover, size int) *coverEntry {
	c := cv.covers[cover]
	if c == nil {
		c = &coverCopies{sizes: map[int]*coverEntry{}, changed: ui.NewSignalFunc(struct{}{}, nil)}
		cv.covers[cover] = c
	}
	e := &coverEntry{cover: cover, size: size}
	c.sizes[size] = e
	return e
}

func (cv *coverCache) storeLocked(e *coverEntry, bmp *ui.Bitmap, cost int) {
	e.state = coverReady
	e.bitmap, e.cost = bmp, cost
	e.width, e.height = bmp.Size()
	e.elem = cv.ready.PushFront(e)
	cv.evictLocked()
}

// evictLocked keeps the ready covers asked for or shown by views in view
// and, of the others, the most recently shown that take at most cv.limit
// bytes, and lets the rest go: as a cover is stored, and as the last
// view asking for one gives it back.
func (cv *coverCache) evictLocked() {
	kept := 0
	for el := cv.ready.Front(); el != nil; {
		next := el.Next()
		if e := el.Value.(*coverEntry); e.wanted == 0 && e.shown == 0 {
			kept += e.cost
			if kept > cv.limit {
				cv.removeLocked(e)
				e.bitmap = nil
			}
		}
		el = next
	}
}

func (cv *coverCache) removeLocked(e *coverEntry) {
	if e.elem != nil {
		cv.ready.Remove(e.elem)
		e.elem = nil
	}
	c := cv.covers[e.cover]
	if c.sizes[e.size] == e {
		delete(c.sizes, e.size)
		if len(c.sizes) == 0 {
			delete(cv.covers, e.cover)
		}
	}
}

// bytes returns the encoded cover at size, from the disk cache or fetched
// into it, and whether it came from the server.
func (cv *coverCache) bytes(cover library.Cover, size int) (data []byte, served bool, err error) {
	var path string
	if cv.dir != "" {
		path = cv.cachePath(cover, size)
		if data, err := os.ReadFile(path); err == nil {
			now := time.Now()
			_ = os.Chtimes(path, now, now) // the pruning keeps what is used
			return data, false, nil
		}
	}
	data, err = cv.fetch(context.Background(), cover, size)
	if err != nil {
		return nil, false, err
	}
	if path != "" {
		if writeFileAtomic(path, data) == nil { // a cover not cached is fetched again
			cv.noteDiskWrite(int64(len(data)))
		}
	}
	return data, true, nil
}

// noteDiskWrite tracks bytes written to the cover disk cache and triggers a
// background prune once enough bytes have been written to risk exceeding
// diskLimit.
func (cv *coverCache) noteDiskWrite(n int64) {
	cv.mu.Lock()
	defer cv.mu.Unlock()
	if cv.dir == "" || cv.diskLimit <= 0 {
		return
	}
	cv.diskWritten += n
	if !cv.pruning && cv.diskWritten >= max(cv.diskLimit/8, 1) {
		cv.startPruneLocked()
	}
}

func (cv *coverCache) startPruneLocked() {
	if cv.pruning || cv.dir == "" || cv.diskLimit <= 0 {
		return
	}
	cv.pruning = true
	cv.diskWritten = 0
	dir, limit := cv.dir, cv.diskLimit
	go func() {
		pruneDir(dir, limit)
		cv.mu.Lock()
		cv.pruning = false
		if cv.diskLimit > 0 && cv.diskWritten >= max(cv.diskLimit/8, 1) {
			cv.startPruneLocked()
		}
		cv.mu.Unlock()
	}()
}

// cachePath returns the file of the disk cache that keeps the bytes of a
// cover at size.
func (cv *coverCache) cachePath(cover library.Cover, size int) string {
	sum := sha256.Sum256([]byte(cover.ID + "\x00" + cover.Hash + "\x00" + strconv.Itoa(size)))
	return filepath.Join(cv.dir, hex.EncodeToString(sum[:]))
}

// errCoverTooLarge is the error of a cover of more than coverMaxPixels.
var errCoverTooLarge = errors.New("cover too large to decode")

// decodeCover decodes a cover into a bitmap, which keeps its pixels, and
// returns the bytes the bitmap holds: its pixels, and data, which
// ui.DecodeBitmap keeps to decode again should the pixels be released.
func decodeCover(data []byte) (*ui.Bitmap, int, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	switch {
	case err != nil:
		return nil, 0, err
	case cfg.Width <= 0 || cfg.Height <= 0:
		return nil, 0, errors.New("cover has no pixels")
	case cfg.Width*cfg.Height > coverMaxPixels:
		return nil, 0, errCoverTooLarge
	}
	bmp, err := ui.DecodeBitmap(data)
	if err != nil {
		return nil, 0, err
	}
	w, h := bmp.Size()
	return bmp, 4*w*h + len(data), nil
}

// writeFileAtomic writes data to path through a temporary file beside it,
// so that a reader never finds the file half written.
func writeFileAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	_, err = tmp.Write(data)
	err = errors.Join(err, tmp.Close())
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	return nil
}

// pruneDir deletes the least recently used files of dir until the rest
// take at most limit bytes. Active .tmp-* files are skipped; orphaned ones
// older than coverTempMaxAge are removed.
func pruneDir(dir string, limit int64) {
	type file struct {
		path string
		size int64
		used time.Time
	}
	var files []file
	var total int64
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".tmp-") {
			if time.Since(info.ModTime()) > coverTempMaxAge {
				_ = os.Remove(path)
			}
			return nil
		}
		files = append(files, file{path, info.Size(), info.ModTime()})
		total += info.Size()
		return nil
	})
	slices.SortFunc(files, func(a, b file) int { return a.used.Compare(b.used) })
	for _, f := range files {
		if total <= limit {
			break
		}
		if os.Remove(f.path) == nil {
			total -= f.size
		}
	}
}
