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
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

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
	cached := a.lib.Peek() == nil
	a.libState.Set(libraryState{configured: true, reading: cached, syncing: true})
	go func() {
		if cached {
			lib, err := library.Load(cachePath, client.ServerURL(), client.User())
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				log.Printf("attacca: %v", err) // another server's or version's: replaced below
			}
			a.post(func() {
				if a.client.Load() != client {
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
		// Without the time of the last scan, the first check downloads
		// again.
		ctx, cancel := context.WithTimeout(context.Background(), scanStatusTimeout)
		scan, err := client.ScanStatus(ctx)
		cancel()
		if err != nil {
			log.Printf("attacca: %v", err)
		}
		a.download(client, cachePath, scan.LastScan)
	}()
}

// checkLibrary asks the server for its scan status, and downloads the
// library again when the server has scanned since the library shown was
// downloaded, is not scanning now, and no change to the favorites is on
// its way to the server. It does nothing without a client,
// or while the copy on disk is read, the library downloads or another
// check runs. Main thread.
func (a *App) checkLibrary() {
	client, cachePath := a.client.Load(), a.libraryPath
	if st := a.libState.Peek(); client == nil || st.reading || st.syncing || a.checking {
		return
	}
	a.checking = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), scanStatusTimeout)
		scan, err := client.ScanStatus(ctx)
		cancel()
		a.post(func() {
			a.checking = false
			switch {
			case a.client.Load() != client:
			case err != nil:
				log.Printf("attacca: %v", err)
			case scan.Scanning:
				// A later check asks again.
			case len(a.favoriteWrites) > 0:
				// A download could read the album before the server has
				// taken the change, and undo it: a later check asks again.
			case !scan.LastScan.Equal(a.scanned):
				a.libState.Set(libraryState{configured: true, syncing: true})
				go a.download(client, cachePath, scan.LastScan)
			}
		})
	}()
}

// refreshLibrary downloads the library from the server now, even when the
// server's last scan has not changed. It does nothing without a client or
// while the copy on disk is read or the library downloads. Main thread.
func (a *App) refreshLibrary() {
	client, cachePath := a.client.Load(), a.libraryPath
	if st := a.libState.Peek(); client == nil || st.reading || st.syncing {
		return
	}
	a.libState.Set(libraryState{configured: true, syncing: true})
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), scanStatusTimeout)
		scan, err := client.ScanStatus(ctx)
		cancel()
		if err != nil {
			log.Printf("attacca: %v", err)
		}
		a.download(client, cachePath, scan.LastScan)
	}()
}

// rescanLibrary asks the server to scan its library and checks for a
// completed scan once the request answers. It does nothing without a
// client or while the copy on disk is read or the library downloads.
// Main thread.
func (a *App) rescanLibrary() {
	client := a.client.Load()
	if st := a.libState.Peek(); client == nil || st.reading || st.syncing {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), scanStatusTimeout)
		_, err := client.StartScan(ctx)
		cancel()
		a.post(func() {
			if a.client.Load() != client {
				return
			}
			if err != nil {
				log.Printf("attacca: %v", err)
				if a.lib.Peek() != nil {
					a.addErrorToast("Couldn’t rescan the library", err)
				} else if st := a.libState.Peek(); !st.reading && !st.syncing {
					st.err = err
					a.libState.Set(st)
				}
				return
			}
			a.checkLibrary()
		})
	}()
}

// download downloads client's library, saves it at cachePath and shows
// it; scanned is the time of the server's last scan read before the
// download began. When the download fails, the library shown stays. The
// caller has set libState.syncing. Off the main thread.
func (a *App) download(client *navidrome.Client, cachePath string, scanned time.Time) {
	lib, err := library.Sync(context.Background(), client)
	if a.client.Load() != client {
		return
	}
	if err != nil {
		log.Printf("attacca: %v", err)
	} else if err := lib.Save(cachePath); err != nil {
		log.Printf("attacca: %v", err)
	}
	a.post(func() {
		if a.client.Load() == client {
			a.refreshed(lib, scanned, err)
		}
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
	} else if a.lib.Peek() != nil {
		a.addErrorToast("Couldn’t refresh the library", err)
	}
	a.plays, a.favoriteChanges = nil, nil
}

// libraryError says why a library request failed, turning auth and network
// errors into words a listener can act on.
func libraryError(err error) string {
	if errors.Is(err, navidrome.ErrUnauthorized) || errors.As(err, new(*url.Error)) {
		return loginError(err)
	}
	return err.Error()
}

// addErrorToast queues an error toast for the main window to show. Main thread.
func (a *App) addErrorToast(title string, err error) {
	toast := ui.Toast{Title: title, Description: libraryError(err), Type: "error", Timeout: toastErrorTime}
	a.notices.Set(append(slices.Clip(a.notices.Peek()), toast))
}

var httpClient = &http.Client{Timeout: 30 * time.Second}

// fetchCover is the fetchFunc of album covers: it fetches them from the
// server's getCoverArt.
func (a *App) fetchCover(ctx context.Context, cover library.Cover, size int) ([]byte, error) {
	client := a.client.Load()
	if client == nil {
		return nil, errors.New("fetch cover: no server is configured")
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
