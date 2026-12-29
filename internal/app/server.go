package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/legibet/attacca/internal/library"
	"github.com/legibet/attacca/internal/navidrome"
)

// libraryState is where the library stands, for the views to say.
type libraryState struct {
	configured bool  // a server is configured
	reading    bool  // the copy on disk is being read
	syncing    bool  // the library is being downloaded
	err        error // why the last download failed, or nil
}

// scanStatusTimeout is how long a request for the server's scan status
// waits. The request is a few hundred bytes, and one that takes longer
// than this would only hold up the download behind it.
const scanStatusTimeout = 10 * time.Second

// startLibrary shows the copy of the client's library at libraryPath,
// unless a library is shown, then reads the server's scan status and
// downloads the library (download). Both happen in the background, the
// copy first, so that the window shows before the library fills it. What
// a client replaced meanwhile loads is dropped. It does nothing without a
// client. Main thread.
func (a *App) startLibrary() {
	client, cachePath := a.client.Load(), a.libraryPath
	if client == nil {
		return
	}
	ctx, gen := a.serverScope()
	cached := a.lib.Peek() == nil
	a.libState.Set(libraryState{configured: true, reading: cached, syncing: true})
	go func() {
		if cached {
			lib, err := library.Load(cachePath, client.ServerURL(), client.User())
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				log.Printf("attacca: %v", err) // another server's or version's: replaced below
			}
			if ctx.Err() != nil {
				return
			}
			a.post(func() {
				if ctx.Err() != nil || a.currentServerGen() != gen || a.client.Load() != client {
					return
				}
				st := a.libState.Peek()
				st.reading = false
				a.libState.Set(st)
				if err == nil && a.lib.Peek() == nil {
					a.setLibrary(lib)
				}
			})
		}
		if ctx.Err() != nil {
			return
		}
		// Without the time of the last scan, the first check downloads
		// again.
		scanCtx, cancel := context.WithTimeout(ctx, scanStatusTimeout)
		scan, err := client.ScanStatus(scanCtx)
		cancel()
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			log.Printf("attacca: %v", err)
		}
		a.download(ctx, gen, client, scan.LastScan)
	}()
}

// checkLibrary asks the server for its scan status, and downloads the
// library again when the server has scanned since the library shown was
// downloaded, is not scanning now, and no change to the favorites is on
// its way to the server. It does nothing without a client,
// or while the copy on disk is read, the library downloads or another
// check runs. Main thread.
func (a *App) checkLibrary() {
	client := a.client.Load()
	if st := a.libState.Peek(); client == nil || st.reading || st.syncing || a.checking {
		return
	}
	a.checking = true
	ctx, gen := a.serverScope()
	go func() {
		scanCtx, cancel := context.WithTimeout(ctx, scanStatusTimeout)
		scan, err := client.ScanStatus(scanCtx)
		cancel()
		if ctx.Err() != nil {
			return
		}
		a.post(func() {
			if ctx.Err() != nil || a.currentServerGen() != gen || a.client.Load() != client {
				return
			}
			a.checking = false
			switch {
			case err != nil:
				log.Printf("attacca: %v", err)
			case scan.Scanning:
				// A later check asks again.
			case len(a.favoriteWrites) > 0:
				// A download could read the album before the server has
				// taken the change, and undo it: a later check asks again.
			case !scan.LastScan.Equal(a.scanned):
				a.libState.Set(libraryState{configured: true, syncing: true})
				go a.download(ctx, gen, client, scan.LastScan)
			}
		})
	}()
}

// download downloads client's library and hands it to refreshed on the main
// thread; scanned is the time of the server's last scan read before the
// download began. When the download fails, the library shown stays. The
// caller has set libState.syncing. Off the main thread.
func (a *App) download(ctx context.Context, gen uint64, client *navidrome.Client, scanned time.Time) {
	lib, err := library.Sync(ctx, client)
	if ctx.Err() != nil || a.currentServerGen() != gen || a.client.Load() != client {
		return
	}
	if err != nil {
		log.Printf("attacca: %v", err)
	}
	a.post(func() {
		if ctx.Err() != nil || a.currentServerGen() != gen || a.client.Load() != client {
			return
		}
		a.refreshed(lib, scanned, err)
	})
}

// refreshed shows the library a refresh brought, with the plays counted
// and the changes to the favorites made while it ran, and keeps scanned
// as the time of the server's last scan it reflects; or keeps the library
// shown when the refresh failed. Main thread.
func (a *App) refreshed(lib *library.Library, scanned time.Time, err error) {
	st := a.libState.Peek()
	st.syncing, st.err = false, err
	a.libState.Set(st)
	if err == nil {
		a.scanned = scanned
		// Those the server had not counted yet when the copy downloaded,
		// told apart before any is counted again.
		var missing []play
		for _, p := range a.plays {
			if !lib.HasPlay(p.trackID, p.at) {
				missing = append(missing, p)
			}
		}
		for _, p := range missing {
			lib.RecordPlay(p.trackID, p.at)
		}
		for _, f := range a.favoriteChanges {
			lib.SetFavorite(f.albumID, f.on, f.at)
		}
		a.setLibrary(lib)
		a.saveLibrary(lib, a.libraryPath, a.currentServerGen())
	}
	a.plays, a.favoriteChanges = nil, nil
}

// saveLibrary writes lib to cachePath in the background, serialized so an
// older or displaced server's save never overwrites a newer one. Main thread.
func (a *App) saveLibrary(lib *library.Library, cachePath string, gen uint64) {
	if cachePath == "" {
		return
	}
	seq := a.cacheSaveSeq.Add(1)
	a.cacheSaveWG.Go(func() {
		a.cacheSaveMu.Lock()
		defer a.cacheSaveMu.Unlock()
		if a.appCtx.Err() != nil || a.currentServerGen() != gen || a.cacheSaveSeq.Load() != seq {
			return
		}
		if err := lib.Save(cachePath); err != nil {
			log.Printf("attacca: %v", err)
		}
	})
}

var httpClient = &http.Client{Timeout: 30 * time.Second}

// fetchCover is the fetchFunc of album covers: it fetches them from the
// server's getCoverArt.
func (a *App) fetchCover(ctx context.Context, cover library.Cover, size int) ([]byte, error) {
	client := a.client.Load()
	if client == nil {
		return nil, errors.New("fetch cover: no server is configured")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return fetchImage(ctx, client.CoverArtURL(cover.ID, size))
}

// fetchImage fetches the image at rawURL. Its errors leave out the URL,
// which carries the authentication token.
func fetchImage(ctx context.Context, rawURL string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, errors.New("fetch cover: invalid URL")
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		if ue, ok := errors.AsType[*url.Error](err); ok {
			err = ue.Err
		}
		return nil, fmt.Errorf("fetch cover: %w", err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); resp.StatusCode != http.StatusOK || !strings.HasPrefix(ct, "image/") {
		err := fmt.Errorf("fetch cover: HTTP %s, content type %q", resp.Status, ct)
		switch {
		case resp.StatusCode >= 500, resp.StatusCode == http.StatusRequestTimeout, resp.StatusCode == http.StatusTooManyRequests:
			// A failure that may pass.
		default:
			// The server answered, and would answer the same again.
			err = fmt.Errorf("%w (%w)", err, errCoverPermanent)
		}
		return nil, err
	}
	// One byte past the limit tells a cover over it from one that ends there.
	data, err := io.ReadAll(io.LimitReader(resp.Body, coverMaxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("fetch cover: %w", err)
	}
	if len(data) > coverMaxBytes {
		return nil, fmt.Errorf("fetch cover: larger than %d MiB (%w)", coverMaxBytes>>20, errCoverPermanent)
	}
	return data, nil
}

// coverMaxBytes is the most bytes of a cover fetched.
const coverMaxBytes = 32 << 20
