package app

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"weak"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	xdraw "golang.org/x/image/draw"

	"github.com/legibet/attacca/internal/library"
)

func init() {
	addFrames(
		// Covers alone: cells of square, nearly square and other covers and
		// one that failed, thumbnails, and whole covers in the sleeve's box.
		frameScreen{"covers", 1100, 0, coversScreen, func(t *testing.T, a *testApp, tt *ui.Tester) {
			a.settleCovers(t, tt)
		}},
	)
}

func coversScreen(t *testing.T) (*testApp, func()) {
	a := newCoverTestApp(t, loadFile)
	names := []string{"turner.jpg", "monet.jpg", "wanderer.jpg", "small.jpg"}
	return a, func() {
		ui.Current().SetThemes(lightTheme, darkTheme)
		ui.Column().Style(s.Width(s.Fill), s.Padding(pagePadding), s.Gap(space8)).Children(func() {
			ui.Row().Style(s.Gap(space6), s.Align(s.Start)).Children(func() {
				for _, n := range append(names, "missing.jpg") {
					ui.Column().Style(s.Gap(space2)).Children(func() {
						a.albumCell(constCover(testCover(n)), func() float32 { return 176 })
						typeCaption.text(n).Style(s.TextColor(textTertiary))
					})
				}
			})
			ui.Row().Style(s.Gap(space4)).Children(func() {
				for _, n := range names {
					a.albumThumb(constCover(testCover(n)), playerCoverSize)
				}
			})
			ui.Row().Style(s.Gap(space6), s.Align(s.End)).Children(func() {
				for _, n := range names[1:] {
					a.albumWhole(constCover(testCover(n)), func() ui.Size { return ui.Size{Width: sleeveWidth, Height: 2 * sleeveWidth} })
				}
			})
		})
	}
}

// constCover returns what a view of a cover that does not change shows.
func constCover(c library.Cover) func() library.Cover { return func() library.Cover { return c } }

// testCover returns a cover in testdata/covers, which loadFile fetches. Its
// size is unknown, as the library may leave it.
func testCover(name string) library.Cover { return library.Cover{ID: "testdata/covers/" + name} }

// loadFile is a fetchFunc that serves the file a cover's ID names as the
// server would (serveCover).
func loadFile(_ context.Context, cover library.Cover, size int) ([]byte, error) {
	data, err := os.ReadFile(cover.ID)
	if err != nil {
		return nil, err
	}
	return serveCover(cover.ID, data, size)
}

// served keeps the pictures serveCover scaled, as the server's image cache
// does, by the source's name and the size.
var served sync.Map

// serveCover returns a picture as Navidrome's getCoverArt sends it for
// size: scaled with Catmull-Rom to size pixels on its longest side, the
// other rounded down, and encoded as JPEG of quality 75, its default; or
// as it is when it is no larger. name identifies the picture for the
// cache.
func serveCover(name string, data []byte, size int) ([]byte, error) {
	type key struct {
		name string
		size int
	}
	if v, ok := served.Load(key{name, size}); ok {
		return v.([]byte), nil
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return data, nil // as the server, which sends what it cannot decode as it is
	}
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	if size <= 0 || max(w, h) <= size {
		return data, nil
	}
	k := float64(size) / float64(max(w, h))
	dst := image.NewRGBA(image.Rect(0, 0, int(float64(w)*k), int(float64(h)*k)))
	xdraw.CatmullRom.Scale(dst, dst.Rect, src, src.Bounds(), xdraw.Src, nil)
	var out bytes.Buffer
	if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: 75}); err != nil {
		return nil, err
	}
	served.Store(key{name, size}, out.Bytes())
	return out.Bytes(), nil
}

// newCoverTestApp returns a test app whose covers come from fetch, with
// no disk cache.
func newCoverTestApp(t *testing.T, fetch fetchFunc) *testApp {
	t.Helper()
	ta := newTestApp(t)
	ta.covers = newCoverCache(fetch, "", ta.post)
	return ta
}

// coversIdle reports whether no cover is loading or waiting to.
func (ta *testApp) coversIdle() bool {
	cv := ta.covers
	cv.mu.Lock()
	defer cv.mu.Unlock()
	return cv.running == 0 && len(cv.queue) == 0
}

func (ta *testApp) pending() int {
	ta.mu.Lock()
	defer ta.mu.Unlock()
	return len(ta.posted)
}

// waitCovers runs what background work posts, as the window would, until
// no cover is loading or waiting to, and reports whether anything ran.
func (ta *testApp) waitCovers(t *testing.T) bool {
	t.Helper()
	ran := false
	waitFor(t, func() bool {
		ran = ran || ta.pending() > 0
		ta.drain()
		return ta.coversIdle() && ta.pending() == 0
	})
	return ran
}

// settleCovers renders tt until the covers it shows have loaded, as the
// window would show them a moment later, and lets their fades end.
func (ta *testApp) settleCovers(t *testing.T, tt *ui.Tester) {
	t.Helper()
	for {
		tt.Frame()
		if !ta.waitCovers(t) {
			break
		}
	}
	tt.Advance(time.Second)
	tt.Frame()
}

// preload loads covers into cv at once at size, as a load ending.
func preload(t *testing.T, cv *coverCache, size int, covers ...library.Cover) {
	t.Helper()
	for _, cover := range covers {
		data, _, err := cv.bytes(cover, size)
		if err != nil {
			t.Fatal(err)
		}
		bmp, cost, err := decodeCover(data)
		if err != nil {
			t.Fatal(err)
		}
		cv.mu.Lock()
		cv.storeLocked(cv.newEntryLocked(cover, size), bmp, cost)
		cv.mu.Unlock()
	}
}

// coverOf returns cover under another hash, as another album with the
// same picture.
func coverOf(name string, i int) library.Cover {
	c := testCover(name)
	c.Hash = strconv.Itoa(i)
	return c
}

func TestCropsToSquare(t *testing.T) {
	for _, tc := range []struct {
		w, h int
		want bool
	}{
		{600, 600, true},
		{1000, 1050, true},
		{1050, 1000, true},
		{1000, 1051, false},
		{600, 768, false},
		{1920, 1080, false},
	} {
		if got := cropsToSquare(tc.w, tc.h); got != tc.want {
			t.Errorf("cropsToSquare(%d, %d) = %v", tc.w, tc.h, got)
		}
	}
}

func TestCoverRectFillsTheCell(t *testing.T) {
	near := func(a, b float32) bool { return a-b < 1e-3 && b-a < 1e-3 }
	cell := ui.Rect{W: 176, H: 176}
	if r := coverRect(cell, 280, 280); !near(r.W, cell.W) || !near(r.H, cell.H) {
		t.Errorf("a 280 px cover in a 176 DIP cell shows at %+v, want the cell", r)
	}
	if r := coverRect(cell, 1200, 1200); !near(r.W, cell.W) || !near(r.H, cell.H) {
		t.Errorf("a large square cover shows at %+v, want the cell", r)
	}
	if r := coverRect(cell, 600, 768); r.H != cell.H || r.W >= cell.W {
		t.Errorf("a portrait cover shows at %+v, want it whole and as high as the cell", r)
	}
}

// Besides the covers in view, the cache keeps others up to its limit,
// least recently shown first out.
func TestCoverCacheEvictsLeastRecentlyShown(t *testing.T) {
	cv := newCoverCache(loadFile, "", func(func()) {})
	covers := []library.Cover{coverOf("small.jpg", 0), coverOf("small.jpg", 1), coverOf("small.jpg", 2)}
	preload(t, cv, 512, covers[0], covers[1])
	cv.limit = 2 * cv.covers[covers[0]].sizes[512].cost // room for two covers not shown

	e := cv.lookup(covers[0], 512) // shown more recently than covers[1]
	cv.show(e)
	cv.hide(e)
	preload(t, cv, 512, covers[2])

	if cv.lookup(covers[1], 512) != nil {
		t.Error("the least recently shown cover stayed")
	}
	for _, i := range []int{0, 2} {
		if cv.lookup(covers[i], 512) == nil {
			t.Errorf("cover %d was evicted", i)
		}
	}
}

// The memory limit counts the pixels a cover keeps decoded, not its bytes
// on disk, which are a fraction of them.
func TestCoverCacheCountsPixels(t *testing.T) {
	cv := newCoverCache(loadFile, "", func(func()) {})
	preload(t, cv, 1200, testCover("turner.jpg"))
	e := cv.lookup(testCover("turner.jpg"), 1200)
	if w, h := e.bitmap.Size(); e.cost < 4*w*h {
		t.Errorf("a %d×%d cover counts %d bytes, want at least its %d bytes of pixels", w, h, e.cost, 4*w*h)
	}
}

// recordingFetch serves covers as loadFile does, recording what it was
// asked for.
type recordingFetch struct {
	mu     sync.Mutex
	sizes  []int
	hashes []string
}

func (f *recordingFetch) fetch(ctx context.Context, cover library.Cover, size int) ([]byte, error) {
	f.mu.Lock()
	f.sizes = append(f.sizes, size)
	f.hashes = append(f.hashes, cover.Hash)
	f.mu.Unlock()
	return loadFile(ctx, cover, size)
}

func (f *recordingFetch) asked() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.sizes)
}

// A view asks for its cover at the size of the step that holds its picture
// on a Retina display, and no larger than the original.
func TestCoverViewAsksForItsSize(t *testing.T) {
	// Small files stand for the covers the library describes: the sizes
	// asked for are what counts.
	square := library.Cover{ID: testCover("small.jpg").ID, Width: 1200, Height: 1200}
	wide := library.Cover{ID: testCover("monet.jpg").ID, Width: 2400, Height: 2151}
	box := func(w, h float32) func() ui.Size { return func() ui.Size { return ui.Size{Width: w, Height: h} } }
	side := func(w float32) func() float32 { return func() float32 { return w } }
	for _, tc := range []struct {
		name string
		view func(a *App) ui.Element
		want int
	}{
		{"thumbnail", func(a *App) ui.Element { return a.albumThumb(constCover(square), playerCoverSize) }, 128},
		{"small card", func(a *App) ui.Element { return a.albumCell(constCover(square), side(160)) }, 384},
		{"medium card, wide window", func(a *App) ui.Element { return a.albumCell(constCover(square), side(210)) }, 448},
		{"medium card", func(a *App) ui.Element { return a.albumCell(constCover(square), side(229)) }, 512},
		{"large card, wide window", func(a *App) ui.Element { return a.albumCell(constCover(square), side(306)) }, 640},
		{"large card", func(a *App) ui.Element { return a.albumCell(constCover(square), side(326)) }, 768},
		{"sleeve", func(a *App) ui.Element { return a.albumWhole(constCover(wide), box(sleeveWidth, sleeveCoverMaxHeight)) }, 640},
		{"Now playing", func(a *App) ui.Element { return a.albumWhole(constCover(wide), box(1400, 900)) }, 2048},
		{"past the original", func(a *App) ui.Element { return a.albumWhole(constCover(square), box(1400, 900)) }, 1200},
		{"past the largest step", func(a *App) ui.Element {
			return a.albumWhole(constCover(library.Cover{ID: square.ID}), box(4000, 4000))
		}, 3072},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &recordingFetch{}
			a := newCoverTestApp(t, f.fetch)
			tt := a.tester(t, func() { tc.view(a.App) }, 400, 400, ui.TesterOptions{})
			a.settleCovers(t, tt)
			if got := f.asked(); !slices.Equal(got, []int{tc.want}) {
				t.Errorf("asked for %v, want [%d]", got, tc.want)
			}
		})
	}
}

// A view whose place grows asks for the larger size, and shows the
// smaller copy until it is ready.
func TestCoverViewFollowsItsPlace(t *testing.T) {
	f := &recordingFetch{}
	a := newCoverTestApp(t, f.fetch)
	cover := library.Cover{ID: testCover("turner.jpg").ID, Width: 1200, Height: 1200}
	width := ui.NewSignal[float32](160)
	tt := a.tester(t, func() { a.albumCell(constCover(cover), width.Get) }, 400, 400, ui.TesterOptions{})
	a.settleCovers(t, tt)
	width.Set(326)
	tt.Frame()
	if e := a.covers.lookup(cover, 768); e == nil || e.size != 384 || e.shown != 1 {
		t.Fatal("the view does not show the smaller copy while its own size loads")
	}
	a.settleCovers(t, tt)
	if got := f.asked(); !slices.Equal(got, []int{384, 768}) {
		t.Errorf("asked for %v, want [384 768]", got)
	}
	if e := a.covers.lookup(cover, 768); e == nil || e.size != 768 || e.shown != 1 {
		t.Error("the view does not show its own size once ready")
	}
}

// blockingFetch fetches files once released, recording what it was asked.
type blockingFetch struct {
	mu      sync.Mutex
	asked   []string // IDs
	release chan struct{}
}

func (f *blockingFetch) fetch(ctx context.Context, cover library.Cover, size int) ([]byte, error) {
	f.mu.Lock()
	f.asked = append(f.asked, cover.ID)
	f.mu.Unlock()
	<-f.release
	return loadFile(ctx, cover, size)
}

func (f *blockingFetch) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.asked)
}

// Covers whose views go before a fetch slot frees leave the queue, and a
// cover fetched for a view that has gone is not decoded.
func TestCoverRequestsDropWhenViewsGo(t *testing.T) {
	f := &blockingFetch{release: make(chan struct{})}
	a := newCoverTestApp(t, f.fetch)
	shown := ui.NewSignal(true)
	const n = coverFetchSlots + 4
	a.tester(t, func() {
		ui.Column().Children(func() {
			ui.Show(shown, func() {
				for i := range n {
					a.albumThumb(constCover(coverOf("monet.jpg", i)), 64)
				}
			})
		})
	}, 400, 2000, ui.TesterOptions{})
	waitFor(t, func() bool {
		a.drain() // the queue starts after the handler asking
		return f.count() == coverFetchSlots
	})
	if q := len(a.covers.queue); q != n-coverFetchSlots {
		t.Fatalf("%d requests queued, want %d", q, n-coverFetchSlots)
	}

	shown.Set(false)
	if q := len(a.covers.queue); q != 0 {
		t.Errorf("%d requests still queued with no view asking for them", q)
	}

	close(f.release)
	a.waitCovers(t)
	if got := f.count(); got != coverFetchSlots {
		t.Errorf("fetched %d covers, want the %d that had started", got, coverFetchSlots)
	}
	if a.covers.ready.Len() != 0 || len(a.covers.covers) != 0 {
		t.Errorf("covers no view asks for were decoded and kept: %d ready, %d covers", a.covers.ready.Len(), len(a.covers.covers))
	}
}

// coverList is a list of n rows, each a cover side DIPs wide, the same
// picture under n hashes.
func coverList(a *testApp, n int, side float32) func() {
	rows := make([]int, n)
	for i := range rows {
		rows[i] = i
	}
	return func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.List(rows, func(i int) int { return i }, func(i int, _ ui.ListRow) {
				a.albumThumb(constCover(coverOf("small.jpg", i)), side)
			}).Style(s.Grow(1), s.MinHeight(0))
		})
	}
}

// A List makes rows by an estimate of their heights before it measures
// them, and drops those that do not show: their covers are not fetched.
// Nor are those of rows a scroll passes over in one step.
func TestCoverRowsDroppedInTheirFrameFetchNothing(t *testing.T) {
	f := &recordingFetch{}
	a := newCoverTestApp(t, f.fetch)
	const side = 200
	tt := a.tester(t, coverList(a, 200, side), 300, 400, ui.TesterOptions{})
	a.settleCovers(t, tt)
	// Two rows show, and two more start within the margin below.
	if n := len(f.asked()); n > 4 {
		t.Errorf("fetched %d covers for a list that shows 2", n)
	}

	tt.Scroll(ui.Point{X: 150, Y: 200}, 0, 100*side)
	a.settleCovers(t, tt)
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, h := range f.hashes {
		if i, _ := strconv.Atoi(h); i > 3 && i < 98 {
			t.Errorf("fetched the cover of row %d, which the scroll passed over (fetched %v)", i, f.hashes)
			break
		}
	}
}

// A cover the cache evicts leaves memory with its pixels: nothing else
// keeps it, as the queue it waited in or a view that showed it.
func TestCoverEvictedLeavesMemory(t *testing.T) {
	a := newCoverTestApp(t, loadFile)
	const n = 3 * coverFetchSlots
	all := ui.NewSignal(true)
	tt := a.tester(t, func() {
		ui.Column().Children(func() {
			ui.Show(all, func() {
				for i := range n {
					a.albumThumb(constCover(coverOf("small.jpg", i)), 32)
				}
			}, func() {
				a.albumThumb(constCover(testCover("turner.jpg")), 32)
			})
		})
	}, 300, 2000, ui.TesterOptions{})
	a.settleCovers(t, tt)
	var bitmaps []weak.Pointer[ui.Bitmap]
	for i := range n {
		if e := a.covers.lookup(coverOf("small.jpg", i), 128); e != nil {
			bitmaps = append(bitmaps, weak.Make(e.bitmap))
		}
	}
	if len(bitmaps) != n {
		t.Fatalf("%d of %d covers loaded", len(bitmaps), n)
	}

	all.Set(false)
	a.covers.limit = 0 // evicts every cover no view in view shows
	a.settleCovers(t, tt)
	runtime.GC()
	alive := 0
	for _, b := range bitmaps {
		if b.Value() != nil {
			alive++
		}
	}
	if alive > 0 {
		t.Errorf("%d of %d evicted covers stay in memory", alive, n)
	}
}

// A cover that loads after its view first showed arrives through post and
// is drawn.
func TestCoverArrivesThroughPost(t *testing.T) {
	a := newCoverTestApp(t, loadFile)
	cover := testCover("monet.jpg")
	a.tester(t, func() { a.albumCell(constCover(cover), func() float32 { return 176 }) }, 300, 300, ui.TesterOptions{})
	if !a.waitCovers(t) {
		t.Fatal("the loaded cover was not posted")
	}
	if e := a.covers.lookup(cover, coverRequest(cover, 176)); e == nil || e.shown != 1 {
		t.Error("the posted cover is not shown")
	}
}

// A cover whose view goes while it is fetched, and comes back before the
// fetch is handed to the main thread, still loads.
func TestCoverReturningDuringFetchLoads(t *testing.T) {
	f := &blockingFetch{release: make(chan struct{})}
	a := newCoverTestApp(t, f.fetch)
	cover := testCover("monet.jpg")
	shown := ui.NewSignal(true)
	tt := a.tester(t, func() {
		ui.Show(shown, func() { a.albumThumb(constCover(cover), 64) })
	}, 300, 300, ui.TesterOptions{})
	waitFor(t, func() bool {
		a.drain()
		return f.count() == 1
	})
	shown.Set(false)
	close(f.release)
	a.waitCovers(t) // fetched, not decoded, its outcome handled

	shown.Set(true)
	a.settleCovers(t, tt)
	if a.covers.lookup(cover, coverRequest(cover, 64)) == nil {
		t.Error("the cover did not load")
	}
}

// Bytes that do not decode leave the disk cache, so that the cover is
// fetched again, after a restart at the latest.
func TestCoverDiskCacheDropsUndecodableBytes(t *testing.T) {
	dir := t.TempDir()
	cover := testCover("turner.jpg")
	good, err := os.ReadFile(cover.ID)
	if err != nil {
		t.Fatal(err)
	}
	truncated := func(context.Context, library.Cover, int) ([]byte, error) { return good[:len(good)/2], nil }
	show := func(fetch fetchFunc) bool {
		a := newTestApp(t)
		a.covers = newCoverCache(fetch, dir, a.post)
		tt := a.tester(t, func() { a.albumCell(constCover(cover), func() float32 { return 176 }) }, 300, 300, ui.TesterOptions{})
		a.settleCovers(t, tt)
		return a.covers.lookup(cover, coverRequest(cover, 176)) != nil
	}
	if show(truncated) {
		t.Fatal("a truncated cover decoded")
	}
	if !show(loadFile) {
		t.Error("the truncated bytes stayed in the disk cache")
	}
}

// A cover too large to decode safely shows its placeholder rather than
// taking hundreds of megabytes.
func TestCoverTooLargeIsNotDecoded(t *testing.T) {
	if _, _, err := decodeCover(blankPNG(10000, 10000)); err == nil {
		t.Error("a 10000×10000 cover was decoded")
	}
}

// failingFetch returns a fetchFunc that fails its first n fetches with err,
// then reads files, and the number of fetches it was asked for.
func failingFetch(n int32, err error) (fetchFunc, *atomic.Int32) {
	var calls atomic.Int32
	return func(ctx context.Context, cover library.Cover, size int) ([]byte, error) {
		if calls.Add(1) <= n {
			return nil, err
		}
		return loadFile(ctx, cover, size)
	}, &calls
}

var (
	errTransient = errors.New("connection refused")
	errMissing   = fmt.Errorf("HTTP 404 (%w)", errCoverPermanent)
)

// waitForFetches waits until fetch was asked n times and the outcomes
// reached the main thread.
func (ta *testApp) waitForFetches(t *testing.T, calls *atomic.Int32, n int32) {
	t.Helper()
	waitFor(t, func() bool {
		ta.drain()
		return ta.pending() == 0 && ta.coversIdle() && calls.Load() == n
	})
}

// A cover whose fetch fails on a network error loads once the network is
// back, though its view asks for it only once.
func TestCoverRetriesTransientFailure(t *testing.T) {
	fetch, _ := failingFetch(2, errTransient)
	a := newCoverTestApp(t, fetch)
	a.covers.retry = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
	cover := testCover("monet.jpg")
	a.tester(t, func() { a.albumThumb(constCover(cover), 64) }, 300, 300, ui.TesterOptions{})
	waitFor(t, func() bool {
		a.drain()
		return a.covers.lookup(cover, coverRequest(cover, 64)) != nil
	})
}

// The cache tries a transient failure a few times, then gives up, and does
// not try a permanent one again on its own.
func TestCoverGivesUpRetrying(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want int32
	}{
		{"transient", errTransient, 4},
		{"permanent", errMissing, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fetch, calls := failingFetch(100, tc.err)
			a := newCoverTestApp(t, fetch)
			a.covers.retry = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
			a.tester(t, func() { a.albumThumb(constCover(testCover("monet.jpg")), 64) }, 300, 300, ui.TesterOptions{})
			a.waitForFetches(t, calls, tc.want)
			time.Sleep(20 * time.Millisecond)
			a.drain()
			if got := calls.Load(); got != tc.want {
				t.Errorf("fetched %d times, want %d", got, tc.want)
			}
		})
	}
}

// A view that comes to a cover that failed tries it again, unless it
// failed a moment ago, as for a row passing by while another view of the
// cover stays; a failed cover no view asks for is forgotten.
func TestCoverFailedTriesAgainWhenViewReturns(t *testing.T) {
	fetch, calls := failingFetch(100, errMissing)
	a := newCoverTestApp(t, fetch)
	a.covers.retry = []time.Duration{time.Hour}
	cover := testCover("monet.jpg")
	first, second := ui.NewSignal(true), ui.NewSignal(false)
	tt := a.tester(t, func() {
		ui.Column().Children(func() {
			ui.Show(first, func() { a.albumThumb(constCover(cover), 64) })
			ui.Show(second, func() { a.albumThumb(constCover(cover), 64) })
		})
	}, 300, 300, ui.TesterOptions{})
	a.waitForFetches(t, calls, 1)
	for range 3 {
		second.Set(true)
		tt.Frame()
		second.Set(false)
		tt.Frame()
	}
	a.waitForFetches(t, calls, 1)

	first.Set(false)
	if n := len(a.covers.covers); n != 0 {
		t.Errorf("%d failed covers kept with no view asking for them", n)
	}

	first.Set(true)
	tt.Frame()
	a.waitForFetches(t, calls, 2)
}

// A cover that failed is not tried again once its view has gone.
func TestCoverRetryStopsWhenViewGoes(t *testing.T) {
	fetch, calls := failingFetch(100, errTransient)
	a := newCoverTestApp(t, fetch)
	a.covers.retry = []time.Duration{50 * time.Millisecond}
	shown := ui.NewSignal(true)
	a.tester(t, func() {
		ui.Show(shown, func() { a.albumThumb(constCover(testCover("monet.jpg")), 64) })
	}, 300, 300, ui.TesterOptions{})
	a.waitForFetches(t, calls, 1)
	shown.Set(false)
	time.Sleep(100 * time.Millisecond)
	a.drain()
	if got := calls.Load(); got != 1 {
		t.Errorf("fetched %d times after the view went, want 1", got)
	}
}

// blankPNG returns a black PNG of w×h pixels, a bit each, which takes a few
// kilobytes however large it is.
func blankPNG(w, h int) []byte {
	var buf bytes.Buffer
	buf.WriteString("\x89PNG\r\n\x1a\n")
	chunk := func(typ string, data []byte) {
		buf.Write(binary.BigEndian.AppendUint32(nil, uint32(len(data))))
		buf.WriteString(typ)
		buf.Write(data)
		crc := crc32.NewIEEE()
		crc.Write([]byte(typ))
		crc.Write(data)
		buf.Write(binary.BigEndian.AppendUint32(nil, crc.Sum32()))
	}
	ihdr := binary.BigEndian.AppendUint32(nil, uint32(w))
	ihdr = binary.BigEndian.AppendUint32(ihdr, uint32(h))
	ihdr = append(ihdr, 1, 0, 0, 0, 0) // 1 bit grey, no interlace
	chunk("IHDR", ihdr)
	var z bytes.Buffer
	zw := zlib.NewWriter(&z)
	row := make([]byte, 1+(w+7)/8) // filter none, then the pixels
	for range h {
		_, _ = zw.Write(row) // to a bytes.Buffer, so it cannot fail
	}
	_ = zw.Close()
	chunk("IDAT", z.Bytes())
	chunk("IEND", nil)
	return buf.Bytes()
}

// The covers views in view show stay in the cache though they take more
// than its limit by themselves, the copy a view shows while its own size
// loads included; a cover no view shows goes.
func TestCoverCacheKeepsWhatViewsShow(t *testing.T) {
	covers := []library.Cover{testCover("monet.jpg"), testCover("turner.jpg"), testCover("small.jpg")}
	hold := make(chan struct{})
	defer close(hold)
	large := coverRequest(covers[0], 600)
	a := newCoverTestApp(t, func(ctx context.Context, cover library.Cover, size int) ([]byte, error) {
		if cover == covers[0] && size == large {
			<-hold // the view's own size waits
		}
		return loadFile(ctx, cover, size)
	})
	cv := a.covers
	small := coverRequest(covers[1], 64)
	preload(t, cv, small, covers[0], covers[1])
	cv.limit = 0

	a.tester(t, func() {
		ui.Column().Children(func() {
			a.albumCell(constCover(covers[0]), func() float32 { return 600 })
			a.albumThumb(constCover(covers[1]), 64)
		})
	}, 800, 800, ui.TesterOptions{})
	if e := cv.lookup(covers[0], large); e == nil || e.size != small || e.shown != 1 {
		t.Fatal("the view does not show the copy loaded while its own loads")
	}
	preload(t, cv, small, covers[2]) // as a load ending, and not shown
	for i := range 2 {
		if cv.lookup(covers[i], small) == nil {
			t.Errorf("cover %d, which a view shows, was evicted", i)
		}
	}
	if cv.lookup(covers[2], small) != nil {
		t.Error("a cover no view shows stayed past the limit")
	}
}

// Covers that leave the screen stay decoded up to the limit, so that a
// page shown again finds its covers; past the limit those of a page the
// router keeps out of sight go, and load again when it shows.
func TestCoverOfPageOutOfSightStaysUpToTheLimit(t *testing.T) {
	f := &recordingFetch{}
	a := newCoverTestApp(t, f.fetch)
	covers := map[string]library.Cover{"/a": testCover("monet.jpg"), "/b": testCover("turner.jpg"), "/c": testCover("small.jpg")}
	router := ui.NewRouter("/a")
	router.Transition = ui.PageNone
	tt := a.tester(t, func() {
		router.View(func(r *ui.Route) {
			for path, cover := range covers {
				if r.Match(path) {
					a.albumThumb(constCover(cover), 64)
				}
			}
		}).Style(s.Width(s.Fill), s.Height(s.Fill))
	}, 300, 300, ui.TesterOptions{})
	a.settleCovers(t, tt)
	size := coverRequest(covers["/a"], 64)

	router.Push("/b")
	a.settleCovers(t, tt)
	if e := a.covers.lookup(covers["/a"], size); e == nil || e.shown != 0 || e.wanted != 0 {
		t.Fatal("the cover of the page out of sight is held")
	}
	router.Back()
	a.settleCovers(t, tt)
	if a.covers.lookup(covers["/a"], size) == nil || len(f.asked()) != 2 {
		t.Fatalf("the cover of the page shown again left the cache within its limit (%d fetches)", len(f.asked()))
	}

	a.covers.limit = 0 // room for the cover in sight alone
	router.Push("/c")
	a.settleCovers(t, tt)
	if a.covers.lookup(covers["/a"], size) != nil {
		t.Fatal("the cover of the page out of sight stayed past the limit")
	}
	router.Back()
	a.settleCovers(t, tt)
	if e := a.covers.lookup(covers["/a"], size); e == nil || e.shown != 1 {
		t.Error("the cover did not load again as its page showed")
	}
}

// A view that goes keeps its cover from going no longer: the cover counts
// against the limit from then on.
func TestCoverOfPageLeftForOneWithoutCoversGoes(t *testing.T) {
	a := newCoverTestApp(t, loadFile)
	cover := testCover("monet.jpg")
	shown := ui.NewSignal(true)
	tt := a.tester(t, func() {
		ui.Show(shown, func() { a.albumThumb(constCover(cover), 64) })
	}, 300, 300, ui.TesterOptions{})
	a.settleCovers(t, tt)
	size := coverRequest(cover, 64)

	a.covers.limit = 0
	shown.Set(false)
	a.settle(tt)
	if a.covers.lookup(cover, size) != nil {
		t.Error("the cover of the view gone stayed past the limit")
	}
}

// A cover the server sends while its view waits fades in over the
// placeholder; one read from the disk cache, or in memory as its view
// comes, shows at once.
func TestCoverFadesInOnlyFromTheServer(t *testing.T) {
	dir := t.TempDir()
	cover := testCover("monet.jpg")
	fades := func(a *testApp, tt *ui.Tester) bool {
		a.waitCovers(t)
		if a.covers.lookup(cover, coverRequest(cover, 176)) == nil {
			t.Fatal("the cover did not load")
		}
		return tt.Animating()
	}
	mount := func() (*testApp, *ui.Signal[bool], *ui.Tester) {
		a := newTestApp(t)
		a.covers = newCoverCache(loadFile, dir, a.post)
		shown := ui.NewSignal(true)
		tt := a.tester(t, func() {
			ui.Show(shown, func() { a.albumCell(constCover(cover), func() float32 { return 176 }) })
		}, 300, 300, ui.TesterOptions{})
		return a, shown, tt
	}
	a, shown, tt := mount()
	if !fades(a, tt) {
		t.Error("a cover from the server did not fade in")
	}
	tt.Advance(time.Second)
	shown.Set(false)
	shown.Set(true)
	tt.Frame()
	if tt.Animating() {
		t.Error("a cover in memory faded in")
	}
	if a, _, tt := mount(); fades(a, tt) {
		t.Error("a cover from the disk cache faded in")
	}
}

// pruneDir preserves active .tmp-* files even when the cache exceeds its byte
// limit, removes orphaned .tmp-* files older than coverTempMaxAge, and still
// evicts the least recently used cached covers down to limit.
func TestPruneDirPreservesActiveTempFile(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()

	writeFile := func(name string, size int, mod time.Time) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, mod, mod); err != nil {
			t.Fatal(err)
		}
		return p
	}

	oldCache := writeFile("old-cover", 100, now.Add(-10*time.Minute))
	newCache := writeFile("new-cover", 100, now.Add(-time.Minute))
	activeTmp := writeFile(".tmp-inflight-12345", 200, now)
	staleTmp := writeFile(".tmp-stale-99999", 200, now.Add(-2*coverTempMaxAge))

	pruneDir(dir, 120)

	if _, err := os.Stat(activeTmp); err != nil {
		t.Errorf("active temp file was removed: %v", err)
	}
	if _, err := os.Stat(staleTmp); !os.IsNotExist(err) {
		t.Errorf("stale temp file was not removed: %v", err)
	}
	if _, err := os.Stat(oldCache); !os.IsNotExist(err) {
		t.Errorf("least recently used cover was not pruned: %v", err)
	}
	if _, err := os.Stat(newCache); err != nil {
		t.Errorf("most recently used cover within limit was removed: %v", err)
	}
}

// coverCache re-prunes the disk cache during a session once newly cached
// covers push disk usage past diskLimit.
func TestCoverCacheReprunesDuringSession(t *testing.T) {
	dir := t.TempDir()
	cv := newCoverCache(loadFile, dir, func(func()) {})
	// Wait for the startup prune on the empty directory to finish before
	// configuring a small limit for the session.
	waitFor(t, func() bool {
		cv.mu.Lock()
		defer cv.mu.Unlock()
		return !cv.pruning
	})

	sample, err := os.ReadFile(testCover("small.jpg").ID)
	if err != nil {
		t.Fatal(err)
	}
	limit := int64(2 * len(sample))
	cv.mu.Lock()
	cv.diskLimit = limit
	cv.mu.Unlock()

	for i := range 6 {
		if _, served, err := cv.bytes(coverOf("small.jpg", i), 512); err != nil || !served {
			t.Fatalf("cover %d: served=%v err=%v", i, served, err)
		}
	}

	dirSize := func() int64 {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return -1
		}
		var total int64
		for _, e := range entries {
			if info, err := e.Info(); err == nil {
				total += info.Size()
			}
		}
		return total
	}
	waitFor(t, func() bool {
		cv.mu.Lock()
		pruning := cv.pruning
		cv.mu.Unlock()
		return !pruning && dirSize() <= limit
	})
	if got := dirSize(); got == 0 || got > limit {
		t.Errorf("cover cache dir size = %d bytes, want in (0, %d]", got, limit)
	}
}
