package navidrome

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// subsonicURL builds the URL of a Subsonic endpoint with authentication.
// When an OpenSubsonic API key is configured, it authenticates with apiKey;
// otherwise it uses the legacy MD5-salted password token.
func (c *Client) subsonicURL(endpoint string, params url.Values) string {
	q := url.Values{
		"v": {"1.16.1"},
		"c": {"attacca"},
		"f": {"json"},
	}
	if c.apiKey != "" {
		q.Set("apiKey", c.apiKey)
	} else {
		sum := md5.Sum([]byte(c.password + c.salt))
		q.Set("u", c.user)
		q.Set("t", hex.EncodeToString(sum[:]))
		q.Set("s", c.salt)
	}
	maps.Copy(q, params)
	u := c.base.JoinPath("rest", endpoint)
	u.RawQuery = q.Encode()
	return u.String()
}

// Ping validates Subsonic connectivity and credentials via /rest/ping.
func (c *Client) Ping(ctx context.Context) error {
	return c.callSubsonic(ctx, "ping", nil, nil)
}

// StreamURL returns the URL of a song's original file. It asks for
// format=raw explicitly: without it Navidrome applies any transcoding
// profile configured on the server for this player, and the audio would no
// longer match the format Attacca shows.
func (c *Client) StreamURL(songID string) string {
	return c.subsonicURL("stream", url.Values{"id": {songID}, "format": {"raw"}})
}

// CoverArtURL returns the URL of a cover image. id is a cover art ID such as
// an album's "al-<albumID>". size is the longest side in pixels; 0 asks for
// the original image.
func (c *Client) CoverArtURL(id string, size int) string {
	params := url.Values{"id": {id}}
	if size > 0 {
		params.Set("size", strconv.Itoa(size))
	}
	return c.subsonicURL("getCoverArt", params)
}

// Star marks songs, albums or artists as favorites.
func (c *Client) Star(ctx context.Context, ids ...string) error {
	return c.callSubsonic(ctx, "star", url.Values{"id": ids}, nil)
}

// Unstar removes songs, albums or artists from the favorites.
func (c *Client) Unstar(ctx context.Context, ids ...string) error {
	return c.callSubsonic(ctx, "unstar", url.Values{"id": ids}, nil)
}

// StarAlbums marks albums as favorites using the Subsonic albumId parameter.
func (c *Client) StarAlbums(ctx context.Context, albumIDs ...string) error {
	return c.callSubsonic(ctx, "star", url.Values{"albumId": albumIDs}, nil)
}

// UnstarAlbums removes albums from the favorites using the Subsonic albumId parameter.
func (c *Client) UnstarAlbums(ctx context.Context, albumIDs ...string) error {
	return c.callSubsonic(ctx, "unstar", url.Values{"albumId": albumIDs}, nil)
}

// NowPlaying reports that a song has started playing.
func (c *Client) NowPlaying(ctx context.Context, songID string) error {
	return c.callSubsonic(ctx, "scrobble", url.Values{"id": {songID}, "submission": {"false"}}, nil)
}

// Scrobble submits a play of a song that started at playedAt.
func (c *Client) Scrobble(ctx context.Context, songID string, playedAt time.Time) error {
	return c.callSubsonic(ctx, "scrobble", url.Values{
		"id":         {songID},
		"submission": {"true"},
		"time":       {strconv.FormatInt(playedAt.UnixMilli(), 10)},
	}, nil)
}

// ScanStatus is where the server's scan of its library stands.
type ScanStatus struct {
	Scanning bool `json:"scanning"`
	// LastScan is when the last scan ended, zero when the server has none.
	LastScan time.Time `json:"lastScan"`
}

// ScanStatus returns where the server's scan of its library stands.
func (c *Client) ScanStatus(ctx context.Context) (ScanStatus, error) {
	var out struct {
		ScanStatus ScanStatus `json:"scanStatus"`
	}
	if err := c.callSubsonic(ctx, "getScanStatus", nil, &out); err != nil {
		return ScanStatus{}, err
	}
	return out.ScanStatus, nil
}

// callSubsonic calls a Subsonic endpoint, checks the response status, and
// decodes the fields of the response into out unless it is nil.
func (c *Client) callSubsonic(ctx context.Context, endpoint string, params url.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.subsonicURL(endpoint, params), nil)
	if err != nil {
		return fmt.Errorf("navidrome: %s: %w", endpoint, c.redactURLError(endpoint, err))
	}
	resp, err := c.http.Do(req)
	if err != nil {
		// Keep the query string out of the error: it carries the authentication token or API key.
		return fmt.Errorf("navidrome: %s: %w", endpoint, c.redactURLError(endpoint, err))
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		if c.apiKey != "" {
			return fmt.Errorf("navidrome: %s: %w", endpoint, ErrInvalidAPIKey)
		}
		return fmt.Errorf("navidrome: %s: %w", endpoint, ErrUnauthorized)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("navidrome: %s: %w", endpoint, statusError(resp))
	}
	var body struct {
		Response json.RawMessage `json:"subsonic-response"`
	}
	var status struct {
		Status string `json:"status"`
		Error  struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	err = json.NewDecoder(resp.Body).Decode(&body)
	if err == nil {
		err = json.Unmarshal(body.Response, &status)
	}
	if err != nil {
		return fmt.Errorf("navidrome: %s: decode response: %w", endpoint, err)
	}
	if status.Status != "ok" {
		switch status.Error.Code {
		case 44:
			return fmt.Errorf("navidrome: %s: %w: subsonic error %d: %s", endpoint, ErrInvalidAPIKey, status.Error.Code, status.Error.Message)
		case 40:
			if c.apiKey != "" {
				return fmt.Errorf("navidrome: %s: %w: subsonic error %d: %s", endpoint, ErrInvalidAPIKey, status.Error.Code, status.Error.Message)
			}
			return fmt.Errorf("navidrome: %s: %w: subsonic error %d: %s", endpoint, ErrUnauthorized, status.Error.Code, status.Error.Message)
		}
		return fmt.Errorf("navidrome: %s: subsonic error %d: %s", endpoint, status.Error.Code, status.Error.Message)
	}
	if out != nil {
		if err := json.Unmarshal(body.Response, out); err != nil {
			return fmt.Errorf("navidrome: %s: decode response: %w", endpoint, err)
		}
	}
	return nil
}

// redactURLError strips query parameters from any *url.Error so credentials
// (apiKey, t, s) never appear in errors, logs, or UI toasts, while preserving
// *url.Error for callers that classify network failures.
func (c *Client) redactURLError(endpoint string, err error) error {
	if ue, ok := errors.AsType[*url.Error](err); ok {
		redacted := *ue
		redacted.URL = c.base.JoinPath("rest", endpoint).String()
		return &redacted
	}
	return err
}
