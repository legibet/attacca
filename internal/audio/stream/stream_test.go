package stream

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"
)

func TestMain(m *testing.M) {
	backoff = func(int) time.Duration { return time.Millisecond }
	os.Exit(m.Run())
}

// noise returns n bytes that differ from offset to offset.
func noise(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.NewChaCha8([32]byte{}).Read(b)
	return b
}

// bigFile is larger than the window and the read-through gap after it.
var bigFile = sync.OnceValue(func() []byte { return noise(64 << 20) })

var modTime = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

// serveFile answers the way Navidrome answers a stream with format=raw:
// http.ServeContent with the media file's modification time, and the
// Content-Type of its suffix.
func serveFile(w http.ResponseWriter, r *http.Request, content []byte, mod time.Time) {
	w.Header().Set("Content-Type", "audio/flac")
	http.ServeContent(w, r, "track.flac", mod, bytes.NewReader(content))
}

// server records the Range of every request and the body bytes written.
type server struct {
	*httptest.Server
	mu      sync.Mutex
	ranges  []string
	written atomic.Int64
}

// sockBuf is what the tests ask of the sockets' buffers, on both ends: left
// to itself, Linux grows them to many MiB on a fast connection, and macOS
// does not. The systems double it.
const sockBuf = 1 << 20

// newServer serves with handle, which is told the index of the request.
func newServer(t *testing.T, handle func(w http.ResponseWriter, r *http.Request, n int)) *server {
	s := &server{}
	s.Server = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		n := len(s.ranges)
		s.ranges = append(s.ranges, r.Header.Get("Range"))
		s.mu.Unlock()
		handle(&counting{w, &s.written}, r, n)
	}))
	s.Config.ConnState = func(c net.Conn, state http.ConnState) {
		if state == http.StateNew {
			_ = c.(*net.TCPConn).SetWriteBuffer(sockBuf)
		}
	}
	s.Start()
	s.Client().Transport.(*http.Transport).DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		c, err := (&net.Dialer{}).DialContext(ctx, network, addr)
		if err == nil {
			_ = c.(*net.TCPConn).SetReadBuffer(sockBuf)
		}
		return c, err
	}
	t.Cleanup(s.Close)
	return s
}

func (s *server) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.ranges...)
}

func (s *server) open(t *testing.T) *Reader {
	t.Helper()
	r, err := Open(t.Context(), s.Client(), s.URL+"/rest/stream")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = r.Close() })
	return r
}

type counting struct {
	http.ResponseWriter
	n *atomic.Int64
}

func (c *counting) Write(p []byte) (int, error) {
	n, err := c.ResponseWriter.Write(p)
	c.n.Add(int64(n))
	return n, err
}

func (c *counting) Unwrap() http.ResponseWriter { return c.ResponseWriter }

// cutAfter breaks the connection after n bytes of body.
type cutAfter struct {
	http.ResponseWriter
	n int
}

func (c *cutAfter) Write(p []byte) (int, error) {
	if len(p) < c.n {
		c.n -= len(p)
		return c.ResponseWriter.Write(p)
	}
	_, _ = c.ResponseWriter.Write(p[:c.n])
	_ = http.NewResponseController(c.ResponseWriter).Flush()
	panic(http.ErrAbortHandler)
}

func (c *cutAfter) Unwrap() http.ResponseWriter { return c.ResponseWriter }

// stall sends the headers of content and its first bytes, then nothing.
func stall(content []byte, first int) func(http.ResponseWriter, *http.Request, int) {
	return func(w http.ResponseWriter, r *http.Request, _ int) {
		w.Header().Set("Content-Type", "audio/flac")
		w.Header().Set("Content-Length", strconv.Itoa(len(content)))
		_, _ = w.Write(content[:first])
		_ = http.NewResponseController(w).Flush()
		<-r.Context().Done()
	}
}

func readAt(t *testing.T, r *Reader, off int64, n int) []byte {
	t.Helper()
	if _, err := r.Seek(off, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		t.Fatalf("read %d bytes at %d: %v", n, off, err)
	}
	return b
}

// waitFull waits until the window holds everything it takes.
func waitFull(t *testing.T, r *Reader) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		r.mu.Lock()
		full := r.room() == 0
		r.mu.Unlock()
		if full {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the window did not fill")
		}
		time.Sleep(time.Millisecond)
	}
}

// countBackoffs makes backoff count the waits it is asked for. Call it before
// the Reader opens.
func countBackoffs(t *testing.T) *atomic.Int32 {
	var n atomic.Int32
	saved := backoff
	backoff = func(int) time.Duration {
		n.Add(1)
		return time.Millisecond
	}
	t.Cleanup(func() { backoff = saved })
	return &n
}

func rangeStart(r *http.Request) int {
	off, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(r.Header.Get("Range"), "bytes="), "-"))
	return off
}

func TestReadsTheWholeFile(t *testing.T) {
	content := noise(300<<10 + 17)
	s := newServer(t, func(w http.ResponseWriter, r *http.Request, _ int) { serveFile(w, r, content, modTime) })
	r := s.open(t)
	got, err := io.ReadAll(r)
	if err != nil || !bytes.Equal(got, content) {
		t.Fatalf("ReadAll = %d bytes, %v; want the %d bytes of the file", len(got), err, len(content))
	}
	// The whole file is in the window now: io.Reader and io.Seeker behave,
	// and seeking around costs nothing.
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	if err := iotest.TestReader(r, content); err != nil {
		t.Fatal(err)
	}
	if reqs := s.requests(); len(reqs) != 1 {
		t.Fatalf("requests = %q, want one", reqs)
	}
}

func TestWindowIsBounded(t *testing.T) {
	content := bigFile()
	s := newServer(t, func(w http.ResponseWriter, r *http.Request, _ int) { serveFile(w, r, content, modTime) })
	r := s.open(t)
	waitFull(t, r)

	// The server stops writing once the window and the sockets' buffers are
	// full.
	last, still := s.written.Load(), 0
	for still < 20 {
		time.Sleep(time.Millisecond)
		if n := s.written.Load(); n != last {
			last, still = n, 0
		} else {
			still++
		}
	}
	if limit := int64(ahead + 8<<20); last > limit {
		t.Fatalf("server wrote %d MiB to an idle reader, want at most %d MiB", last>>20, limit>>20)
	}

	got, err := io.ReadAll(r)
	if err != nil || !bytes.Equal(got, content) {
		t.Fatalf("ReadAll = %d bytes, %v; want the %d bytes of the file", len(got), err, len(content))
	}
	if reqs := s.requests(); len(reqs) != 1 {
		t.Fatalf("requests = %q, want one", reqs)
	}
}

func TestSeeks(t *testing.T) {
	content := bigFile()
	size := int64(len(content))
	s := newServer(t, func(w http.ResponseWriter, r *http.Request, _ int) { serveFile(w, r, content, modTime) })
	r := s.open(t)
	check := func(off int64, n int, wantRequests ...string) {
		t.Helper()
		if got := readAt(t, r, off, n); !bytes.Equal(got, content[off:off+int64(n)]) {
			t.Fatalf("bytes at %d differ from the file", off)
		}
		if reqs := s.requests(); !slices.Equal(reqs, wantRequests) {
			t.Fatalf("after a read at %d: requests = %q, want %q", off, reqs, wantRequests)
		}
	}

	check(0, 1<<20, "bytes=0-")
	waitFull(t, r)
	// Inside the window: behind the offset and ahead of it.
	check(4096, 64<<10, "bytes=0-")
	check(1<<20+ahead-64<<10, 64<<10, "bytes=0-")
	// What an MP4 with its index at the end asks for while it opens: the
	// header, the index, then the first frames.
	check(size-4096, 4096, "bytes=0-", "bytes="+strconv.FormatInt(size-4096, 10)+"-")
	check(0, 64<<10, "bytes=0-", "bytes="+strconv.FormatInt(size-4096, 10)+"-", "bytes=0-")
}

func TestSeekEndDoesNoIO(t *testing.T) {
	content := noise(1 << 20)
	s := newServer(t, stall(content, 1000))
	r := s.open(t)
	if end, err := r.Seek(0, io.SeekEnd); end != int64(len(content)) || err != nil {
		t.Fatalf("Seek(0, io.SeekEnd) = %d, %v; want %d", end, err, len(content))
	}
	if r.Size() != int64(len(content)) {
		t.Fatalf("Size() = %d, want %d", r.Size(), len(content))
	}
	if n, err := r.Read(make([]byte, 10)); n != 0 || !errors.Is(err, io.EOF) {
		t.Fatalf("Read at the end = %d, %v; want io.EOF", n, err)
	}
	if reqs := s.requests(); len(reqs) != 1 {
		t.Fatalf("requests = %q, want one", reqs)
	}
}

func TestResumesWhereTheConnectionBroke(t *testing.T) {
	content := noise(1<<20 + 5)
	const cut = 300_001
	s := newServer(t, func(w http.ResponseWriter, r *http.Request, n int) {
		if n == 0 {
			w = &cutAfter{w, cut}
		}
		serveFile(w, r, content, modTime)
	})
	r := s.open(t)
	got, err := io.ReadAll(r)
	if err != nil || !bytes.Equal(got, content) {
		t.Fatalf("ReadAll = %d bytes, %v; want the %d bytes of the file", len(got), err, len(content))
	}
	if reqs, want := s.requests(), []string{"bytes=0-", "bytes=300001-"}; !slices.Equal(reqs, want) {
		t.Fatalf("requests = %q, want %q", reqs, want)
	}
}

func TestShortBodyIsRetried(t *testing.T) {
	content := noise(1<<20 + 5)
	const short = 300_001
	// The first body ends cleanly, without a Content-Length, short of the
	// range it declares.
	s := newServer(t, func(w http.ResponseWriter, r *http.Request, n int) {
		off := rangeStart(r)
		body := content[off:]
		if n == 0 {
			body = content[:short]
		}
		w.Header().Set("Content-Type", "audio/flac")
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", off, len(content)-1, len(content)))
		w.WriteHeader(http.StatusPartialContent)
		_ = http.NewResponseController(w).Flush() // the body goes chunked
		_, _ = w.Write(body)
	})
	waits := countBackoffs(t)
	r := s.open(t)
	got, err := io.ReadAll(r)
	if err != nil || !bytes.Equal(got, content) {
		t.Fatalf("ReadAll = %d bytes, %v; want the %d bytes of the file", len(got), err, len(content))
	}
	if reqs, want := s.requests(), []string{"bytes=0-", "bytes=300001-"}; !slices.Equal(reqs, want) {
		t.Fatalf("requests = %q, want %q", reqs, want)
	}
	if n := waits.Load(); n != 1 {
		t.Fatalf("waited %d times, want once", n)
	}
}

func TestChangedResponseIsPermanent(t *testing.T) {
	content := noise(1 << 20)
	const cut = 300_000
	for _, tc := range []struct {
		name   string
		etag   string // of the first response
		resume func(w http.ResponseWriter, r *http.Request)
	}{
		{"200 to a range", "", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "audio/flac")
			w.Header().Set("Content-Length", strconv.Itoa(len(content)))
			_, _ = w.Write(content)
		}},
		{"changed Last-Modified", "", func(w http.ResponseWriter, r *http.Request) {
			serveFile(w, r, content, modTime.Add(time.Hour))
		}},
		{"changed ETag", `"a"`, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("ETag", `"b"`)
			serveFile(w, r, content, modTime)
		}},
		{"changed size", "", func(w http.ResponseWriter, r *http.Request) {
			serveFile(w, r, append(slices.Clip(content), 0), modTime)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newServer(t, func(w http.ResponseWriter, r *http.Request, n int) {
				if n > 0 {
					tc.resume(w, r)
					return
				}
				if tc.etag != "" {
					w.Header().Set("ETag", tc.etag)
				}
				serveFile(&cutAfter{w, cut}, r, content, modTime)
			})
			r := s.open(t)
			got, err := io.ReadAll(r)
			if _, ok := errors.AsType[*Error](err); !ok || !bytes.Equal(got, content[:cut]) {
				t.Fatalf("ReadAll = %d bytes, %v; want the %d bytes before the cut and an *Error", len(got), err, cut)
			}
			if reqs := s.requests(); len(reqs) != 2 {
				t.Fatalf("requests = %q, want two", reqs)
			}
		})
	}
}

func TestRefusalIsPermanent(t *testing.T) {
	// The Subsonic body is Navidrome's for an unknown song ID (v0.64.2,
	// with f=json), sent with status 200.
	for _, tc := range []struct {
		name   string
		handle func(w http.ResponseWriter, r *http.Request)
		want   string
	}{
		{"Subsonic JSON", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"subsonic-response":{"status":"failed","version":"1.16.1","type":"navidrome","serverVersion":"0.64.2","openSubsonic":true,"error":{"code":70,"message":"data not found"}}}`)
		}, "data not found"},
		{"404", http.NotFound, "the server answered 404 Not Found"},
		{"a range short of the end", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "audio/flac")
			w.Header().Set("Content-Range", "bytes 0-3/8")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = io.WriteString(w, "fLaC")
		}, "the server sent an unexpected Content-Range"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newServer(t, func(w http.ResponseWriter, r *http.Request, _ int) { tc.handle(w, r) })
			_, err := Open(t.Context(), s.Client(), s.URL)
			if e, ok := errors.AsType[*Error](err); !ok || e.Message != tc.want {
				t.Fatalf("Open: %v; want an *Error saying %q", err, tc.want)
			}
			if reqs := s.requests(); len(reqs) != 1 {
				t.Fatalf("requests = %q, want one", reqs)
			}
		})
	}
}

func TestServerErrorIsRetried(t *testing.T) {
	content := noise(100_000)
	s := newServer(t, func(w http.ResponseWriter, r *http.Request, n int) {
		if n == 0 {
			http.Error(w, "busy", http.StatusServiceUnavailable)
			return
		}
		serveFile(w, r, content, modTime)
	})
	r := s.open(t)
	got, err := io.ReadAll(r)
	if err != nil || !bytes.Equal(got, content) {
		t.Fatalf("ReadAll = %d bytes, %v; want the %d bytes of the file", len(got), err, len(content))
	}
	if reqs := s.requests(); len(reqs) != 2 {
		t.Fatalf("requests = %q, want two", reqs)
	}
}

func TestEndUnblocksRead(t *testing.T) {
	for _, tc := range []struct {
		name string
		end  func(r *Reader, cancel context.CancelFunc)
		want error
	}{
		{"Close", func(r *Reader, _ context.CancelFunc) { _ = r.Close() }, os.ErrClosed},
		{"cancel", func(_ *Reader, cancel context.CancelFunc) { cancel() }, context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			content := noise(1 << 20)
			s := newServer(t, stall(content, 1000))
			ctx, cancel := context.WithCancel(t.Context())
			r, err := Open(ctx, s.Client(), s.URL)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = r.Close() })
			if _, err := io.ReadFull(r, make([]byte, 1000)); err != nil {
				t.Fatal(err)
			}
			done := make(chan error)
			go func() {
				_, err := r.Read(make([]byte, 10))
				done <- err
			}()
			tc.end(r, cancel)
			select {
			case err := <-done:
				if !errors.Is(err, tc.want) {
					t.Fatalf("Read = %v, want %v", err, tc.want)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("Read still blocks")
			}
		})
	}
}

func TestUnfetchableURLIsPermanent(t *testing.T) {
	for _, u := range []string{"", "/rest/stream", "ftp://music.example/x.flac", "http:///x.flac", "http://[::1"} {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		_, err := Open(ctx, http.DefaultClient, u)
		cancel()
		if _, ok := errors.AsType[*Error](err); !ok {
			t.Errorf("Open(%q) = %v, want an *Error", u, err)
		}
	}
}
