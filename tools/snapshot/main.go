// Command snapshot downloads the library and its covers from a Navidrome
// server for development: the library cache goes to <dir>/library.cache
// and each album cover, scaled to at most -cover-size pixels on its longest
// side, to <dir>/covers/<albumID>.jpg. Tests scale these down further as
// the server would for the size a view asks for (serveCover), so the
// default is the largest size frames ask for, that of Now playing in the
// largest window they show. A cover already on disk at that size is kept.
//
// The server and credentials come from NAVIDROME_URL, NAVIDROME_USER and
// NAVIDROME_PASS. Run it from the repository root:
//
//	go run ./tools/snapshot
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"log"
	"net/http"
	neturl "net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	_ "golang.org/x/image/webp"

	"github.com/legibet/attacca/internal/library"
	"github.com/legibet/attacca/internal/navidrome"
)

func main() {
	dir := flag.String("dir", filepath.Join("testdata", "local"), "output directory")
	coverSize := flag.Int("cover-size", 2048, "longest side of the covers, in pixels")
	flag.Parse()
	log.SetFlags(0)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := run(ctx, *dir, *coverSize)
	stop()
	if err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, dir string, coverSize int) error {
	server, user, pass := os.Getenv("NAVIDROME_URL"), os.Getenv("NAVIDROME_USER"), os.Getenv("NAVIDROME_PASS")
	if server == "" || user == "" || pass == "" {
		return fmt.Errorf("set NAVIDROME_URL, NAVIDROME_USER and NAVIDROME_PASS")
	}
	c, err := navidrome.New(server, user, pass)
	if err != nil {
		return err
	}

	start := time.Now()
	lib, err := library.Sync(ctx, c)
	if err != nil {
		return err
	}
	tracks := 0
	for _, a := range lib.Albums {
		tracks += len(a.Tracks)
	}
	log.Printf("synced %d albums, %d tracks in %v", len(lib.Albums), tracks, time.Since(start).Round(time.Millisecond))

	cachePath := filepath.Join(dir, "library.cache")
	start = time.Now()
	if err := lib.Save(cachePath); err != nil {
		return err
	}
	info, err := os.Stat(cachePath)
	if err != nil {
		return err
	}
	log.Printf("wrote %s (%.1f MB) in %v", cachePath, float64(info.Size())/1e6, time.Since(start).Round(time.Millisecond))

	start = time.Now()
	fetched, skipped, err := downloadCovers(ctx, c, lib.Albums, filepath.Join(dir, "covers"), coverSize)
	log.Printf("covers: %d downloaded, %d already present, in %v", fetched, skipped, time.Since(start).Round(time.Millisecond))
	return err
}

// downloadCovers fetches the covers that are not on disk at size yet, four
// at a time, and reports every failure.
func downloadCovers(ctx context.Context, c *navidrome.Client, albums []*library.Album, dir string, size int) (fetched, skipped int, err error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return 0, 0, err
	}
	var (
		wg       sync.WaitGroup
		sem      = make(chan struct{}, 4)
		nFetched atomic.Int64
		mu       sync.Mutex
		errs     []string
	)
	for _, a := range albums {
		path := filepath.Join(dir, a.ID+".jpg")
		if hasCover(path, a.Cover, size) {
			skipped++
			continue
		}
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			if err := download(ctx, c.CoverArtURL(a.Cover.ID, size), path); err != nil {
				mu.Lock()
				errs = append(errs, fmt.Sprintf("%s (%s): %v", a.ID, a.Name, err))
				mu.Unlock()
				return
			}
			nFetched.Add(1)
		})
	}
	wg.Wait()
	if len(errs) > 0 {
		err = fmt.Errorf("%d covers failed:\n%s", len(errs), strings.Join(errs, "\n"))
	}
	return int(nFetched.Load()), skipped, err
}

// hasCover reports whether path holds the cover scaled to size: as long as
// size on its longest side, or as the original when that is smaller. A
// cover whose original size the library does not know is kept as it is.
func hasCover(path string, cv library.Cover, size int) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	cfg, _, err := image.DecodeConfig(f)
	_ = f.Close()
	if err != nil {
		return false
	}
	original := max(cv.Width, cv.Height)
	return original == 0 || max(cfg.Width, cfg.Height) == min(size, original)
}

// download writes the image at url to path, replacing it atomically.
func download(ctx context.Context, url, path string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		// Drop the URL from the error: it carries the authentication token.
		if ue, ok := errors.AsType[*neturl.Error](err); ok {
			return ue.Err
		}
		return err
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); resp.StatusCode != http.StatusOK || !strings.HasPrefix(ct, "image/") {
		return fmt.Errorf("HTTP %s, content type %q", resp.Status, ct)
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".cover-*")
	if err != nil {
		return err
	}
	_, err = io.Copy(f, resp.Body)
	err = errors.Join(err, f.Close())
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return err
	}
	return nil
}
