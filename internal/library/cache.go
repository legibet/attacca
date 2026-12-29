package library

import (
	"bufio"
	"bytes"
	"context"
	"encoding/gob"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/legibet/attacca/internal/navidrome"
)

// cacheVersion changes whenever the cache layout or the meaning of a cached
// field changes, so that an old cache is discarded rather than misread.
const cacheVersion = 2

// errCacheMismatch reports a cache file written by another version of the
// cache format, or for another server or user.
var errCacheMismatch = errors.New("library: cache is for another version, server or user")

// cacheHeader is decoded first, so that a mismatched cache is rejected
// before its body is read.
type cacheHeader struct {
	Version   int
	ServerURL string
	User      string
}

type cacheBody struct {
	Albums  []navidrome.Album
	Songs   []navidrome.Song
	Artists []navidrome.Artist
}

// Sync downloads the whole library through c and builds it. It returns
// either a complete library or an error, never a partial library. A download
// whose albums and songs do not fit together fails too.
func Sync(ctx context.Context, c *navidrome.Client) (*Library, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		failure error // the first download to fail, which cancels the others
		albums  []navidrome.Album
		songs   []navidrome.Song
		artists []navidrome.Artist
	)
	fail := func(err error) {
		mu.Lock()
		defer mu.Unlock()
		if failure == nil {
			failure = err
			cancel()
		}
	}
	wg.Go(func() {
		var err error
		if albums, err = c.Albums(ctx); err != nil {
			fail(err)
		}
	})
	wg.Go(func() {
		var err error
		if songs, err = c.Songs(ctx); err != nil {
			fail(err)
		}
	})
	wg.Go(func() {
		var err error
		if artists, err = c.Artists(ctx); err != nil {
			fail(err)
		}
	})
	wg.Wait()
	if failure != nil {
		return nil, fmt.Errorf("library: sync: %w", failure)
	}
	if err := checkConsistent(albums, songs); err != nil {
		return nil, err
	}
	l := New(albums, songs, artists)
	l.ServerURL, l.User = c.ServerURL(), c.User()
	return l, nil
}

// errInconsistent reports a download whose albums and songs do not fit
// together, which happens when the server rescans its library during the
// download. Syncing again after the scan gives a consistent library.
var errInconsistent = errors.New("library: the server's library changed during the download, probably because a scan is running")

// checkConsistent verifies that albums and songs describe one library: no
// duplicate IDs, every song's album downloaded, and every album with songs.
func checkConsistent(albums []navidrome.Album, songs []navidrome.Song) error {
	songCount := make(map[string]int, len(albums))
	for _, a := range albums {
		if _, dup := songCount[a.ID]; dup {
			return fmt.Errorf("%w: album %s appears twice", errInconsistent, a.ID)
		}
		songCount[a.ID] = 0
	}
	seen := make(map[string]bool, len(songs))
	for _, s := range songs {
		if seen[s.ID] {
			return fmt.Errorf("%w: song %s appears twice", errInconsistent, s.ID)
		}
		seen[s.ID] = true
		if _, ok := songCount[s.AlbumID]; !ok {
			return fmt.Errorf("%w: song %s belongs to album %s, which is not in the album list", errInconsistent, s.ID, s.AlbumID)
		}
		songCount[s.AlbumID]++
	}
	for _, a := range albums {
		if songCount[a.ID] == 0 {
			return fmt.Errorf("%w: album %s (%s) has no songs", errInconsistent, a.ID, a.Name)
		}
	}
	return nil
}

// Save writes the library to path. The file is replaced atomically, so a
// reader never sees a partly written cache.
func (l *Library) Save(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("library: save cache: %w", err)
	}
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return fmt.Errorf("library: save cache: %w", err)
	}
	w := bufio.NewWriter(f)
	enc := gob.NewEncoder(w)
	err = errors.Join(
		enc.Encode(cacheHeader{Version: cacheVersion, ServerURL: l.ServerURL, User: l.User}),
		enc.Encode(cacheBody{Albums: l.srcAlbums, Songs: l.srcSongs, Artists: l.srcArtists}),
		w.Flush(),
	)
	if err == nil {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return fmt.Errorf("library: save cache: %w", err)
	}
	if runtime.GOOS != "windows" {
		if d, err := os.Open(filepath.Dir(path)); err == nil {
			_ = d.Sync()
			_ = d.Close()
		}
	}
	return nil
}

// CacheSource returns the server URL and user name the cache at path was
// saved for, which Load asks for. Tests use it to open the library snapshot
// without naming its server.
func CacheSource(path string) (serverURL, user string, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", "", fmt.Errorf("library: read cache header: %w", err)
	}
	var h cacheHeader
	if err := gob.NewDecoder(bytes.NewReader(data)).Decode(&h); err != nil {
		return "", "", fmt.Errorf("library: read cache header: %w", err)
	}
	return h.ServerURL, h.User, nil
}

// Load reads a library saved by Save. It fails when the file has another
// cache version or was saved for another server URL or user, and with an
// error wrapping os.ErrNotExist when there is no cache.
func Load(path, serverURL, user string) (*Library, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("library: load cache: %w", err)
	}
	dec := gob.NewDecoder(bytes.NewReader(data))
	var h cacheHeader
	if err := dec.Decode(&h); err != nil {
		return nil, fmt.Errorf("library: load cache header: %w", err)
	}
	if h.Version != cacheVersion || h.ServerURL != strings.TrimRight(serverURL, "/") || h.User != user {
		return nil, fmt.Errorf("library: load cache (version %d, %s, %s): %w", h.Version, h.ServerURL, h.User, errCacheMismatch)
	}
	var b cacheBody
	if err := dec.Decode(&b); err != nil {
		return nil, fmt.Errorf("library: load cache: %w", err)
	}
	l := New(b.Albums, b.Songs, b.Artists)
	l.ServerURL, l.User = h.ServerURL, h.User
	return l, nil
}
