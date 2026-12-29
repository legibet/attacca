// Package navidrome is the client for a Navidrome server. It holds every call
// to Navidrome's undocumented native API (/auth/login and /api/...), which
// provides the library, and the Subsonic calls Attacca needs for streams,
// cover art, favorites and play reporting.
package navidrome

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// pageSize is the number of entries requested per native list page.
const pageSize = 500

// ErrUnauthorized reports that the server rejected the user name or password.
var ErrUnauthorized = errors.New("navidrome: invalid user name or password")

// ErrInvalidAPIKey reports that the server rejected the OpenSubsonic API key.
var ErrInvalidAPIKey = errors.New("navidrome: invalid API key")

// ErrPasswordLoginDisabled reports that the server rejected password login on
// /auth/login (for example, when HidePasswordLogin is enabled for OIDC SSO).
var ErrPasswordLoginDisabled = errors.New("navidrome: password login is disabled")

// Client talks to one Navidrome server as one user. It is safe for
// concurrent use.
type Client struct {
	base     *url.URL
	user     string
	password string
	apiKey   string
	// salt is the Subsonic token's salt, drawn once per client.
	salt string
	http *http.Client

	mu    sync.Mutex
	token string
}

// New returns a client for the server at serverURL, e.g.
// "http://music.local:4533". It does not contact the server.
func New(serverURL, user, password string) (*Client, error) {
	u, err := parseServerURL(serverURL)
	if err != nil {
		return nil, err
	}
	salt := make([]byte, 8)
	_, _ = rand.Read(salt)
	return &Client{
		base:     u,
		user:     user,
		password: password,
		salt:     hex.EncodeToString(salt),
		http:     &http.Client{Timeout: 60 * time.Second},
	}, nil
}

// NewWithAPIKey returns a client that authenticates solely with an OpenSubsonic
// API key. It uses /rest/ping to validate credentials and OpenSubsonic
// endpoints to sync the library without calling /auth/login or /api/*.
func NewWithAPIKey(serverURL, apiKey string) (*Client, error) {
	u, err := parseServerURL(serverURL)
	if err != nil {
		return nil, err
	}
	return &Client{
		base:   u,
		apiKey: apiKey,
		http:   &http.Client{Timeout: 60 * time.Second},
	}, nil
}

func parseServerURL(serverURL string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimRight(serverURL, "/"))
	if err != nil {
		return nil, fmt.Errorf("navidrome: parse server URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
		return nil, fmt.Errorf("navidrome: server URL %q needs an http or https scheme and a host", serverURL)
	}
	return u, nil
}

// WithAPIKey returns a copy of c configured to use apiKey for /rest/* calls
// while keeping c's password credentials for native /api/* calls.
func (c *Client) WithAPIKey(apiKey string) *Client {
	return &Client{
		base:     c.base,
		user:     c.user,
		password: c.password,
		apiKey:   apiKey,
		salt:     c.salt,
		http:     c.http,
	}
}

// APIKeyOnly reports whether the client authenticates solely with an
// OpenSubsonic API key and has no password for native /api/* endpoints.
func (c *Client) APIKeyOnly() bool {
	return c.apiKey != "" && c.password == ""
}

// ServerURL returns the server address the client was created with,
// without a trailing slash.
func (c *Client) ServerURL() string { return c.base.String() }

// User returns the user name the client logs in with.
func (c *Client) User() string { return c.user }

// Login authenticates against the native API and keeps the session token.
// Other native calls log in on demand, so calling Login is only needed to
// check credentials up front.
func (c *Client) Login(ctx context.Context) error {
	body, _ := json.Marshal(map[string]string{"username": c.user, "password": c.password})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base.JoinPath("auth", "login").String(), bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("navidrome: login: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("navidrome: login: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		return ErrUnauthorized
	}
	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusMethodNotAllowed {
		return fmt.Errorf("%w: %w", ErrPasswordLoginDisabled, statusError(resp))
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("navidrome: login: %w", statusError(resp))
	}
	var out struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return fmt.Errorf("navidrome: login: decode response: %w", err)
	}
	if out.Token == "" {
		return errors.New("navidrome: login: response has no token")
	}
	c.mu.Lock()
	c.token = out.Token
	c.mu.Unlock()
	return nil
}

// Albums returns every album whose files are present, in ID order.
// In API-key-only mode it falls back to paginated OpenSubsonic getAlbumList2.
func (c *Client) Albums(ctx context.Context) ([]Album, error) {
	if c.APIKeyOnly() {
		return c.subsonicAlbums(ctx)
	}
	return list[Album](ctx, c, "album")
}

// Songs returns every song whose file is present, in ID order.
// In API-key-only mode it falls back to OpenSubsonic getAlbumList2 + getAlbum.
func (c *Client) Songs(ctx context.Context) ([]Song, error) {
	if c.APIKeyOnly() {
		_, songs, err := c.subsonicAlbumsAndSongs(ctx)
		return songs, err
	}
	return list[Song](ctx, c, "song")
}

// Artists returns every artist whose files are present, in ID order.
// In API-key-only mode it falls back to OpenSubsonic getArtists.
func (c *Client) Artists(ctx context.Context) ([]Artist, error) {
	if c.APIKeyOnly() {
		return c.subsonicArtists(ctx)
	}
	return list[Artist](ctx, c, "artist")
}

// list fetches all pages of a native list endpoint in ID order, one after
// another. It fails unless every page reports the same X-Total-Count and
// the entries add up to it, so a caller never works with a partial or
// inconsistent list. (Fetching pages concurrently was measured against a
// real server and saved only about 10%, as the server's own work
// dominates.)
func list[T any](ctx context.Context, c *Client, resource string) ([]T, error) {
	query := url.Values{"_sort": {"id"}, "_order": {"ASC"}, "missing": {"false"}}
	var all []T
	total := -1
	for start := 0; ; start += pageSize {
		query.Set("_start", strconv.Itoa(start))
		query.Set("_end", strconv.Itoa(start+pageSize))
		var page []T
		n, err := c.getNative(ctx, "api/"+resource, query, &page)
		if err != nil {
			return nil, fmt.Errorf("navidrome: list %s from %d: %w", resource, start, err)
		}
		if total >= 0 && n != total {
			return nil, fmt.Errorf("navidrome: list %s: total changed from %d to %d during the download", resource, total, n)
		}
		total = n
		all = append(all, page...)
		if len(all) >= total || len(page) < pageSize {
			break
		}
	}
	if len(all) != total {
		return nil, fmt.Errorf("navidrome: list %s: received %d entries, server reports %d", resource, len(all), total)
	}
	return all, nil
}

// getNative performs a GET on the native API, decodes the JSON body into out
// and returns the X-Total-Count header. It logs in when there is no token
// and logs in again once when the token is rejected.
func (c *Client) getNative(ctx context.Context, path string, query url.Values, out any) (total int, err error) {
	u := c.base.JoinPath(path)
	u.RawQuery = query.Encode()
	for attempt := 0; ; attempt++ {
		c.mu.Lock()
		token := c.token
		c.mu.Unlock()
		if token == "" {
			if err := c.Login(ctx); err != nil {
				return 0, err
			}
			continue
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			return 0, err
		}
		req.Header.Set("x-nd-authorization", "Bearer "+token)
		resp, err := c.http.Do(req)
		if err != nil {
			return 0, err
		}
		if resp.StatusCode == http.StatusUnauthorized && attempt == 0 {
			resp.Body.Close()
			c.mu.Lock()
			if c.token == token {
				c.token = ""
			}
			c.mu.Unlock()
			continue
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return 0, statusError(resp)
		}
		// Navidrome renews the session token on each response.
		if renewed, ok := strings.CutPrefix(resp.Header.Get("x-nd-authorization"), "Bearer "); ok && renewed != "" {
			c.mu.Lock()
			c.token = renewed
			c.mu.Unlock()
		}
		total, err = strconv.Atoi(resp.Header.Get("X-Total-Count"))
		if err != nil {
			return 0, fmt.Errorf("missing or invalid X-Total-Count header %q", resp.Header.Get("X-Total-Count"))
		}
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			return 0, fmt.Errorf("decode response: %w", err)
		}
		return total, nil
	}
}

// statusError describes an unexpected HTTP response.
func statusError(resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	if msg := strings.TrimSpace(string(body)); msg != "" {
		return fmt.Errorf("HTTP %s: %s", resp.Status, msg)
	}
	return fmt.Errorf("HTTP %s", resp.Status)
}
