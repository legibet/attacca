package app

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/legibet/attacca/internal/audio/output"
	"github.com/legibet/attacca/internal/navidrome"
	"github.com/legibet/attacca/internal/player"
)

// fakeSecrets is a Keychain in memory.
type fakeSecrets map[string][]byte

func (s fakeSecrets) Get(key string) ([]byte, error) {
	if v, ok := s[key]; ok {
		return v, nil
	}
	return nil, mygo.ErrSecretNotFound
}

func (s fakeSecrets) Set(key string, value []byte, opts ...mygo.SecretOptions) error {
	s[key] = value
	return nil
}

// lockedSecrets is a Keychain that refuses to store anything.
type lockedSecrets struct{ fakeSecrets }

func (lockedSecrets) Set(key string, value []byte, opts ...mygo.SecretOptions) error {
	return errors.New("the Keychain is locked")
}

// newSettingsTestApp returns a test app whose settings, session and
// library copy are files of a temporary directory, with a Keychain in
// memory, and without the environment's settings.
func newSettingsTestApp(t *testing.T) (*testApp, fakeSecrets) {
	t.Helper()
	for _, name := range []string{"NAVIDROME_URL", "NAVIDROME_USER", "NAVIDROME_PASS", "NAVIDROME_API_KEY", "ATTACCA_AUDIO_DEVICE"} {
		t.Setenv(name, "")
	}
	a := newTestApp(t)
	dir := t.TempDir()
	secrets := fakeSecrets{}
	a.settings.path = filepath.Join(dir, "settings.json")
	a.settings.secrets = secrets
	a.sessionPath = filepath.Join(dir, "session.json")
	a.libraryPath = filepath.Join(dir, "library.cache")
	return a, secrets
}

// connectTo has the app run with client, its library shown and a queue of
// its first album playing, as after a launch.
func connectTo(t *testing.T, a *testApp, client *navidrome.Client) {
	t.Helper()
	a.settings.current.Set(settings{Server: client.ServerURL(), User: client.User()})
	a.client.Store(client)
	a.startLibrary()
	a.waitDrained(t, func() bool { return a.lib.Peek() != nil && !a.libState.Peek().syncing })
	a.session = sessionLive
	a.playFirstAlbum(t)
}

// playFirstAlbum queues the tracks of the first album shown.
func (a *testApp) playFirstAlbum(t *testing.T) {
	t.Helper()
	var ids []string
	for _, tr := range a.lib.Peek().Albums[0].Tracks {
		ids = append(ids, tr.ID)
	}
	a.player.Play(ids, 0)
	a.waitState(t, func(s player.State) bool { return len(s.Rows) > 0 })
}

// connectWith fills the server's fields of the Settings window, connects
// as Return in them does, and waits for the Connect to end.
func connectWith(t *testing.T, a *testApp, server, user, password string) {
	t.Helper()
	f := a.settings.form
	f.server.Set(server)
	f.user.Set(user)
	f.password.Set(password)
	a.connect()
	a.waitDrained(t, func() bool { return !a.settings.connecting.Peek() })
}

// Connecting to another server saves it and the password, takes the
// place of the old server for the library, and clears the queue and the
// saved session; reconnecting to the same server keeps the queue.
func TestConnectSwitchesServer(t *testing.T) {
	a, secrets := newSettingsTestApp(t)
	connectTo(t, a, fakeServer(t, false, "Old A", "Old B"))
	if err := os.WriteFile(a.sessionPath, []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	next := fakeServer(t, false, "New A", "New B", "New C")

	connectWith(t, a, next.ServerURL(), "listener", "secret")
	if f := a.settings.failure.Peek(); f != "" {
		t.Fatalf("Connect failed: %s", f)
	}
	if got := a.client.Load(); got == nil || got.ServerURL() != next.ServerURL() {
		t.Error("the app's client is not the new server's")
	}
	var saved settings
	if data, err := os.ReadFile(a.settings.path); err != nil || json.Unmarshal(data, &saved) != nil {
		t.Fatalf("no settings file: %v", err)
	}
	if pw := secrets[passwordKey(next.ServerURL(), "listener")]; saved.Server != next.ServerURL() || saved.User != "listener" || string(pw) != "secret" {
		t.Errorf("saved %+v and password %q", saved, pw)
	}
	a.waitState(t, func(s player.State) bool { return len(s.Rows) == 0 })
	if _, err := os.Stat(a.sessionPath); err == nil {
		// Saved again since, it holds the empty queue.
		var s player.Session
		data, _ := os.ReadFile(a.sessionPath)
		if json.Unmarshal(data, &s) != nil || len(s.Queue.Entries) > 0 {
			t.Error("the old server's session is still saved")
		}
	}
	a.waitDrained(t, func() bool { return a.lib.Peek() != nil })
	if got := albumNames(a.lib.Peek().Albums); !slices.Equal(got, []string{"New A", "New B", "New C"}) {
		t.Errorf("the library shown is %v", got)
	}

	a.playFirstAlbum(t)
	connectWith(t, a, next.ServerURL(), "listener", "secret")
	a.flush(t)
	if len(a.play.state.Peek().Rows) == 0 {
		t.Error("connecting to the same server again cleared the queue")
	}
}

// Switching servers leaves nothing of the old server's library: no page
// shows it or its history, and a favorite changed while its refresh ran
// does not carry over to the new library, whose album IDs are the same.
func TestSwitchLeavesOldLibraryBehind(t *testing.T) {
	a, _ := newSettingsTestApp(t)
	_, old := newStarServer(t)
	a.settings.current.Set(settings{Server: old.ServerURL(), User: old.User()})
	a.client.Store(old)
	a.libState.Set(libraryState{configured: true, syncing: true}) // a refresh runs
	a.setLibrary(fakeLibrary(3))
	a.heart("al000")
	tt := a.window(t)
	a.nav.Push("/albums")
	next := fakeServer(t, false, "New A", "New B")

	connectWith(t, a, next.ServerURL(), "listener", "secret")
	if a.lib.Peek() != nil || len(a.favoriteChanges) > 0 || len(a.favorites.Peek()) > 0 {
		t.Error("the old library's state is still there after the switch")
	}
	if r := a.nav; r.Path() != startPage || r.CanGoBack() {
		t.Errorf("the pages show %s after the switch", r.Path())
	}
	a.waitDrained(t, func() bool { return a.lib.Peek() != nil })
	if a.starred("al000") || len(a.favorites.Peek()) > 0 {
		t.Error("the old server's favorite carried over to the new library")
	}
	if got := albumNames(a.lib.Peek().Albums); !slices.Equal(got, []string{"New A", "New B"}) {
		t.Errorf("the library shown is %v", got)
	}
	// The page area follows the new router.
	if err := tt.Click("Albums"); err != nil {
		t.Fatal(err)
	}
	if r := a.nav; r.Path() != "/albums" || !r.CanGoBack() {
		t.Errorf("after a click on Albums the pages show %s", r.Path())
	}
}

// A login the server refuses saves nothing and leaves the server, its
// library and the queue as they were, and says why.
func TestFailedConnectChangesNothing(t *testing.T) {
	a, secrets := newSettingsTestApp(t)
	old := fakeServer(t, false, "Old A")
	connectTo(t, a, old)
	lib, queue := a.lib.Peek(), a.queuedTracks()
	refusing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no", http.StatusUnauthorized)
	}))
	defer refusing.Close()

	connectWith(t, a, refusing.URL, "listener", "wrong")
	if f := a.settings.failure.Peek(); f != "Wrong user name or password." {
		t.Errorf("the window says %q", f)
	}
	if _, err := os.Stat(a.settings.path); err == nil || len(secrets) > 0 {
		t.Error("a failed Connect saved settings")
	}
	a.flush(t)
	if a.client.Load() != old || a.lib.Peek() != lib || !slices.Equal(a.queuedTracks(), queue) {
		t.Error("a failed Connect changed the server, the library or the queue")
	}
}

// When the Keychain refuses the new password, the settings file keeps
// naming the old server, so the next launch logs in to it with its own
// password, and the window says so.
func TestUnsavedPasswordKeepsOldServer(t *testing.T) {
	a, secrets := newSettingsTestApp(t)
	old := fakeServer(t, false, "Old A")
	secrets[passwordKey(old.ServerURL(), "listener")] = []byte("old-password")
	data, _ := json.Marshal(settings{Server: old.ServerURL(), User: "listener"})
	if err := os.WriteFile(a.settings.path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	a.loadSettings()
	a.settings.secrets = lockedSecrets{secrets}
	next := fakeServer(t, false, "New A")

	connectWith(t, a, next.ServerURL(), "listener", "new-password")
	if f := a.settings.failure.Peek(); !strings.Contains(f, "the password couldn’t be saved") {
		t.Errorf("the window says %q", f)
	}
	// The library downloaded is saved in the test's directory before it goes.
	a.waitDrained(t, func() bool { return !a.libState.Peek().syncing })
	b := newTestApp(t)
	b.settings.path, b.settings.secrets = a.settings.path, secrets
	b.loadSettings()
	if b.settings.current.Peek().Server != old.ServerURL() || b.settings.password != "old-password" {
		t.Errorf("the next launch logs in to %s with another password than its own", b.settings.current.Peek().Server)
	}
}

// Connecting again to the server and user of a refresh under way, as
// during the startup refresh, ends with the library refreshed.
func TestReconnectDuringRefresh(t *testing.T) {
	a, _ := newSettingsTestApp(t)
	release := make(chan struct{})
	client := heldServer(t, release, "Fresh")
	a.libraryPath = saveCache(t, client, "Cached")
	a.settings.current.Set(settings{Server: client.ServerURL(), User: client.User()})
	a.client.Store(client)
	a.startLibrary()
	a.waitDrained(t, func() bool { return a.lib.Peek() != nil })
	if !a.libState.Peek().syncing {
		t.Fatal("no refresh under way")
	}

	connectWith(t, a, client.ServerURL(), client.User(), "secret")
	close(release)
	a.waitDrained(t, func() bool { return !a.libState.Peek().syncing })
	if got := albumNames(a.lib.Peek().Albums); !slices.Equal(got, []string{"Fresh"}) {
		t.Errorf("the library shown is %v", got)
	}
}

// heldServer is a server of the albums named names, like fakeServer's,
// whose song lists wait until release closes.
func heldServer(t *testing.T, release <-chan struct{}, names ...string) *navidrome.Client {
	t.Helper()
	albums, songs := fakeEntries(names...)
	page := func(w http.ResponseWriter, all any, n int) {
		w.Header().Set("X-Total-Count", strconv.Itoa(n))
		_ = json.NewEncoder(w).Encode(all)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /auth/login", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"token": "t"})
	})
	mux.HandleFunc("GET /api/album", func(w http.ResponseWriter, r *http.Request) { page(w, albums, len(albums)) })
	mux.HandleFunc("GET /api/song", func(w http.ResponseWriter, r *http.Request) {
		<-release
		page(w, songs, len(songs))
	})
	mux.HandleFunc("GET /api/artist", func(w http.ResponseWriter, r *http.Request) { page(w, []navidrome.Artist{}, 0) })
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	c, err := navidrome.New(srv.URL, "listener", "secret")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// A value the environment gives is not saved, whatever the listener
// chooses.
func TestEnvironmentNotSaved(t *testing.T) {
	if !onMac {
		t.Skip("the audio settings are macOS's")
	}
	a, _ := newSettingsTestApp(t)
	t.Setenv("ATTACCA_AUDIO_DEVICE", output.Null)
	a.loadSettings()
	tt := a.tester(t, a.settingsView, settingsWidth, settingsHeight, ui.TesterOptions{})
	a.setOutputs(frameDevices)
	tt.Frame()

	// The device the environment names shows, and choosing it changes
	// nothing.
	const envDevice = "null (ATTACCA_AUDIO_DEVICE)"
	if err := tt.Click(envDevice); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem(envDevice); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click(matchRateLabel); err != nil {
		t.Fatal(err)
	}
	var saved settings
	if data, err := os.ReadFile(a.settings.path); err != nil || json.Unmarshal(data, &saved) != nil {
		t.Fatalf("no settings file: %v", err)
	}
	if saved != (settings{MatchRate: true}) {
		t.Errorf("saved %+v", saved)
	}
}

// The environment variables that are set take the place of the saved
// settings and of the Keychain's password; the others leave them.
func TestEnvironmentOverridesSettings(t *testing.T) {
	a, secrets := newSettingsTestApp(t)
	file := settings{Server: "http://saved.test", User: "saved", OutputDevice: "saved-device", MatchRate: true}
	data, _ := json.Marshal(file)
	if err := os.WriteFile(a.settings.path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	secrets[passwordKey("http://saved.test", "saved")] = []byte("saved-password")
	t.Setenv("NAVIDROME_URL", "http://env.test")
	t.Setenv("NAVIDROME_USER", "")
	t.Setenv("NAVIDROME_PASS", "env-password")
	t.Setenv("ATTACCA_AUDIO_DEVICE", output.Null)

	a.loadSettings()
	want := settings{Server: "http://env.test", User: "saved", OutputDevice: output.Null, MatchRate: true}
	if got := a.settings.current.Peek(); got != want || a.settings.password != "env-password" {
		t.Errorf("the app runs with %+v", got)
	}
	if a.settings.file != file {
		t.Errorf("the file's settings read as %+v", a.settings.file)
	}

	t.Setenv("NAVIDROME_URL", "")
	t.Setenv("NAVIDROME_PASS", "")
	t.Setenv("ATTACCA_AUDIO_DEVICE", "")
	b := newTestApp(t)
	b.settings.path, b.settings.secrets = a.settings.path, secrets
	b.loadSettings()
	if got := b.settings.current.Peek(); got != file || b.settings.password != "saved-password" {
		t.Errorf("without the environment the app runs with %+v", got)
	}
}

// The Settings window.

// typeServer fills the server's fields of the Settings window in tt and
// presses Return in the last.
func typeServer(t *testing.T, tt *ui.Tester, server, user, password string) {
	t.Helper()
	for _, f := range []struct{ label, text string }{{"Address", server}, {"User name", user}, {"Password", password}} {
		if err := tt.Click(f.label); err != nil {
			t.Fatal(err)
		}
		tt.Key(ui.Cmd, ui.KeyA)
		tt.Type(f.text)
	}
	tt.Key(0, ui.KeyEnter)
}

// Return in the server's fields connects with what they hold, and the
// line beside Connect says how it went: why a login failed, then where
// the app is connected and the size of its library.
func TestSettingsWindowConnects(t *testing.T) {
	a, _ := newSettingsTestApp(t)
	tt := a.tester(t, a.settingsView, settingsWidth, settingsHeight, ui.TesterOptions{})
	refusing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no", http.StatusUnauthorized)
	}))
	defer refusing.Close()

	typeServer(t, tt, refusing.URL, "listener", "wrong")
	a.waitDrained(t, func() bool { return !a.settings.connecting.Peek() })
	if !tt.HasText("Wrong user name or password.") {
		t.Errorf("after a refused login the window says %q", tt.Texts())
	}

	next := fakeServer(t, false, "New A", "New B")
	typeServer(t, tt, next.ServerURL(), "listener", "secret")
	a.waitDrained(t, func() bool { return a.lib.Peek() != nil })
	u, _ := url.Parse(next.ServerURL())
	if want := "Connected to " + u.Host + " as listener · 2 albums"; !tt.HasText(want) {
		t.Errorf("connected, the window says %q", tt.Texts())
	}
}

// The window opens with the focus in Address while no server is set up,
// and otherwise with the focus nowhere, Tab then going through the
// controls in reading order.
func TestSettingsWindowFocus(t *testing.T) {
	// A field and the output device's button are named by their labels,
	// which the Tester's Focused does not read.
	focused := func(tt *ui.Tester, name string) bool {
		for _, a := range tt.AccessAll() {
			if a.Name == name && a.Role != ui.RoleText {
				return a.Focused
			}
		}
		return tt.Focused(name)
	}
	a, _ := newSettingsTestApp(t)
	tt := a.tester(t, a.settingsView, settingsWidth, settingsHeight, ui.TesterOptions{})
	tt.Frame()
	if !focused(tt, "Address") {
		t.Error("with no server set up, Address has no focus")
	}

	b, _ := newSettingsTestApp(t)
	settingsConnected(t, b)
	tt = b.tester(t, b.settingsView, settingsWidth, settingsHeight, ui.TesterOptions{})
	tt.Frame()
	order := []string{"Address", "User name", "Password", "API key", "Connect"}
	if onMac {
		order = append(order, "Output device", matchRateLabel)
	}
	for _, name := range order {
		if focused(tt, name) {
			t.Errorf("with a server set up, %s has the focus as the window opens", name)
		}
	}
	for _, name := range order {
		tt.Key(0, ui.KeyTab)
		if !focused(tt, name) {
			t.Errorf("Tab does not reach %s next", name)
		}
	}
}

// A device chosen, and the sample rate matched, apply at once and are
// saved. A saved device that is not connected shows as unavailable, and
// stays the setting until another is chosen.
func TestAudioSettingsApply(t *testing.T) {
	if !onMac {
		t.Skip("the audio settings are macOS's")
	}
	a, _ := newSettingsTestApp(t)
	a.settings.current.Set(settings{OutputDevice: "gone"})
	tt := a.tester(t, a.settingsView, settingsWidth, settingsHeight, ui.TesterOptions{})
	a.setOutputs(frameDevices)
	tt.Frame()
	if !tt.HasText("Unavailable device") {
		t.Errorf("with its device gone, the window says %q", tt.Texts())
	}

	if err := tt.Click("Unavailable device"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("Topping E50"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("Topping E50") || tt.HasText("Unavailable device") {
		t.Errorf("with Topping E50 chosen, the window says %q", tt.Texts())
	}
	if got := a.settings.file.OutputDevice; got != "topping-e50" {
		t.Errorf("saved output device %q", got)
	}
	if err := tt.Click(matchRateLabel); err != nil {
		t.Fatal(err)
	}
	if !a.settings.file.MatchRate || a.settings.file.OutputDevice != "topping-e50" {
		t.Errorf("saved %+v", a.settings.file)
	}
}

// openSubsonicServer serves an OIDC-only / HidePasswordLogin Navidrome server
// that rejects /auth/login with 403 and serves /rest/* with apiKey.
func openSubsonicServer(t *testing.T, wantKey string, albumNames ...string) string {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /auth/login", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "password login is disabled", http.StatusForbidden)
	})
	checkKey := func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Query().Get("apiKey") != wantKey {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"subsonic-response": map[string]any{
					"status": "failed",
					"error":  map[string]any{"code": 44, "message": "Invalid API key"},
				},
			})
			return false
		}
		return true
	}
	mux.HandleFunc("/rest/ping", func(w http.ResponseWriter, r *http.Request) {
		if !checkKey(w, r) {
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"subsonic-response": map[string]any{"status": "ok"}})
	})
	mux.HandleFunc("/rest/getScanStatus", func(w http.ResponseWriter, r *http.Request) {
		if !checkKey(w, r) {
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subsonic-response": map[string]any{
				"status":     "ok",
				"scanStatus": map[string]any{"scanning": false},
			},
		})
	})
	mux.HandleFunc("/rest/getAlbumList2", func(w http.ResponseWriter, r *http.Request) {
		if !checkKey(w, r) {
			return
		}
		albums := make([]map[string]any, len(albumNames))
		for i, name := range albumNames {
			albums[i] = map[string]any{"id": "al" + strconv.Itoa(i), "name": name, "artist": "An Artist"}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subsonic-response": map[string]any{
				"status":     "ok",
				"albumList2": map[string]any{"album": albums},
			},
		})
	})
	mux.HandleFunc("/rest/getAlbum", func(w http.ResponseWriter, r *http.Request) {
		if !checkKey(w, r) {
			return
		}
		id := r.URL.Query().Get("id")
		idx, _ := strconv.Atoi(strings.TrimPrefix(id, "al"))
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subsonic-response": map[string]any{
				"status": "ok",
				"album": map[string]any{
					"id":   id,
					"name": albumNames[idx],
					"song": []map[string]any{{
						"id": "tr" + id, "title": "Track 1", "albumId": id, "discNumber": 1, "track": 1, "duration": 60, "suffix": "flac",
					}},
				},
			},
		})
	})
	mux.HandleFunc("/rest/getArtists", func(w http.ResponseWriter, r *http.Request) {
		if !checkKey(w, r) {
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subsonic-response": map[string]any{
				"status":  "ok",
				"artists": map[string]any{"index": []any{}},
			},
		})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv.URL
}

// Connecting with password against a HidePasswordLogin server shows an
// actionable error; connecting with an API key validates via /rest/ping,
// stores the key only in the Keychain (never in settings.json), and syncs
// the library through OpenSubsonic endpoints.
func TestSettingsAPIKeyConnectAndHidePasswordLogin(t *testing.T) {
	a, secrets := newSettingsTestApp(t)
	srvURL := openSubsonicServer(t, "nd-key-123", "OIDC Album A", "OIDC Album B")

	// Password login against HidePasswordLogin server guides the user to API key.
	connectWith(t, a, srvURL, "listener", "secret")
	if f := a.settings.failure.Peek(); !strings.Contains(f, "OpenSubsonic API key") {
		t.Errorf("HidePasswordLogin failure = %q, want guidance to use OpenSubsonic API key", f)
	}

	// Wrong API key shows invalid API key error and saves nothing.
	f := a.settings.form
	f.server.Set(srvURL)
	f.user.Set("")
	f.password.Set("")
	f.apiKey.Set("wrong-key")
	a.connect()
	a.waitDrained(t, func() bool { return !a.settings.connecting.Peek() })
	if msg := a.settings.failure.Peek(); msg != "Invalid API key." {
		t.Errorf("wrong API key failure = %q, want Invalid API key.", msg)
	}
	if len(secrets) > 0 {
		t.Error("failed API key connect saved secrets")
	}

	// Valid API key connects via /rest/ping, saves in Keychain only, and syncs.
	f.apiKey.Set("nd-key-123")
	a.connect()
	a.waitDrained(t, func() bool { return !a.settings.connecting.Peek() })
	if msg := a.settings.failure.Peek(); msg != "" {
		t.Fatalf("API key connect failed: %s", msg)
	}
	rawJSON, err := os.ReadFile(a.settings.path)
	if err != nil {
		t.Fatalf("no settings file: %v", err)
	}
	if strings.Contains(string(rawJSON), "nd-key-123") {
		t.Errorf("API key leaked into plaintext settings.json: %s", rawJSON)
	}
	if got := string(secrets[apiKeySecretKey(srvURL, "")]); got != "nd-key-123" {
		t.Errorf("Keychain API key = %q, want nd-key-123", got)
	}
	a.waitDrained(t, func() bool { return a.lib.Peek() != nil })
	if got := albumNames(a.lib.Peek().Albums); !slices.Equal(got, []string{"OIDC Album A", "OIDC Album B"}) {
		t.Errorf("synced albums = %v", got)
	}

	// Reloading on next launch restores the API key from the Keychain.
	b := newTestApp(t)
	b.settings.path, b.settings.secrets = a.settings.path, secrets
	b.loadSettings()
	if b.settings.apiKey != "nd-key-123" || b.settings.password != "" {
		t.Errorf("reloaded apiKey=%q password=%q", b.settings.apiKey, b.settings.password)
	}
	c, err := b.settings.current.Peek().client(b.settings.password, b.settings.apiKey)
	if err != nil || c == nil || !c.APIKeyOnly() {
		t.Errorf("reloaded client = %v, err = %v", c, err)
	}
}

func TestEnvironmentAPIKey(t *testing.T) {
	a, _ := newSettingsTestApp(t)
	t.Setenv("NAVIDROME_URL", "http://oidc.test")
	t.Setenv("NAVIDROME_API_KEY", "env-api-key")
	a.loadSettings()
	c, err := a.settings.current.Peek().client(a.settings.password, a.settings.apiKey)
	if err != nil || c == nil || !c.APIKeyOnly() || c.ServerURL() != "http://oidc.test" {
		t.Fatalf("got client %v, err %v", c, err)
	}
}

// Frames of the Settings window.

func init() {
	addFrames(
		frameScreen{"settings-empty", settingsWidth, settingsHeight, settingsScreen(nil), nil},
		frameScreen{"settings-connected", settingsWidth, settingsHeight, settingsScreen(settingsConnected), nil},
		frameScreen{"settings-apikey", settingsWidth, settingsHeight, settingsScreen(settingsAPIKeyConnected), nil},
		frameScreen{"settings-connecting", settingsWidth, settingsHeight, settingsScreen(settingsTyped(func(a *testApp) {
			a.settings.connecting.Set(true)
		})), nil},
		frameScreen{"settings-failed", settingsWidth, settingsHeight, settingsScreen(settingsTyped(func(a *testApp) {
			a.settings.failure.Set(loginError(&url.Error{Op: "Post", URL: frameSettings.Server, Err: errors.New("connection refused")}))
		})), nil},
		// A saved output device that is not connected.
		frameScreen{"settings-device-gone", settingsWidth, settingsHeight, settingsScreen(func(t *testing.T, a *testApp) {
			settingsConnected(t, a)
			st := a.settings.current.Peek()
			st.OutputDevice = "gone"
			a.settings.current.Set(st)
		}), nil},
	)
}

// settingsScreen is the Settings window as it opens, with frameDevices
// connected, after setup, if any, set up the app.
func settingsScreen(setup func(t *testing.T, a *testApp)) func(t *testing.T) (*testApp, func()) {
	return func(t *testing.T) (*testApp, func()) {
		a, _ := newSettingsTestApp(t)
		if setup != nil {
			setup(t, a)
		}
		a.setOutputs(frameDevices)
		return a, a.settingsView
	}
}

// A server, an audio setup and output devices that the frames show. The
// password is fake.
var (
	frameSettings = settings{Server: "https://music.example.com", User: "anna", OutputDevice: "topping-e50", MatchRate: true}
	framePassword = "not-a-password"
	frameDevices  = []output.Info{
		{UID: "BuiltInSpeakerDevice", Name: "MacBook Pro Speakers"},
		{UID: "topping-e50", Name: "Topping E50"},
		{UID: "BlackHole2ch_UID", Name: "BlackHole 2ch"},
	}
)

const matchRateLabel = "Match the device’s sample rate to each track"

// settingsConnected is the app connected to frameSettings's server, its
// library of 172 albums shown.
func settingsConnected(t *testing.T, a *testApp) {
	t.Helper()
	a.settings.current.Set(frameSettings)
	a.settings.password = framePassword
	client, err := frameSettings.client(framePassword, "")
	if err != nil {
		t.Fatal(err)
	}
	a.client.Store(client)
	a.libState.Set(libraryState{configured: true})
	a.setLibrary(fakeLibrary(172))
	a.resetSettingsForm()
}

// settingsAPIKeyConnected is the app connected with an OpenSubsonic API key.
func settingsAPIKeyConnected(t *testing.T, a *testApp) {
	t.Helper()
	st := settings{Server: frameSettings.Server, OutputDevice: frameSettings.OutputDevice, MatchRate: frameSettings.MatchRate}
	a.settings.current.Set(st)
	a.settings.apiKey = "not-a-real-api-key"
	client, err := st.client("", a.settings.apiKey)
	if err != nil {
		t.Fatal(err)
	}
	a.client.Store(client)
	a.libState.Set(libraryState{configured: true})
	a.setLibrary(fakeLibrary(172))
	a.resetSettingsForm()
}

// settingsTyped is a first run with the server's fields filled in, and
// then change.
func settingsTyped(change func(a *testApp)) func(t *testing.T, a *testApp) {
	return func(t *testing.T, a *testApp) {
		f := a.settings.form
		f.server.Set(frameSettings.Server)
		f.user.Set(frameSettings.User)
		f.password.Set(framePassword)
		change(a)
	}
}
