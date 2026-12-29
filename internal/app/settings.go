package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/legibet/attacca/internal/audio/output"
	"github.com/legibet/attacca/internal/navidrome"
)

// Settings: the server and the audio output, kept in a settings file in the
// user data directory and the password in the Keychain, and the window that
// changes them.

// settings are what the settings file keeps. The password is kept in the
// Keychain.
type settings struct {
	Server string `json:"server,omitempty"`
	User   string `json:"user,omitempty"`
	// OutputDevice is the UID of the device to play on, "" for the system
	// default output.
	OutputDevice string `json:"outputDevice,omitempty"`
	// MatchRate sets the device's sample rate to each track's.
	MatchRate bool `json:"matchRate,omitempty"`
	// SidebarCover shows the current cover at the bottom of the sidebar
	// rather than in the player bar.
	SidebarCover bool `json:"sidebarCover,omitempty"`
	// CoverSize is the size of the album grids' covers: "small", "large",
	// or "" for medium (coverSizes).
	CoverSize string `json:"coverSize,omitempty"`
	// SidebarWidth is the width the sidebar's edge was dragged to, 0 for
	// the default.
	SidebarWidth float32 `json:"sidebarWidth,omitempty"`
}

// client returns a client for the server logging in with password and/or
// OpenSubsonic API key, or nil when no server credentials are set up.
func (s settings) client(password, apiKey string) (*navidrome.Client, error) {
	if s.Server == "" {
		return nil, nil
	}
	switch {
	case s.User != "" && password != "":
		c, err := navidrome.New(s.Server, s.User, password)
		if err != nil {
			return nil, err
		}
		if apiKey != "" {
			c = c.WithAPIKey(apiKey)
		}
		return c, nil
	case apiKey != "":
		return navidrome.NewWithAPIKey(s.Server, apiKey)
	default:
		return nil, nil
	}
}

// outputOptions returns the output the player plays on.
func (s settings) outputOptions() output.Options {
	return output.Options{Device: s.OutputDevice, MatchRate: s.MatchRate}
}

// secretStore keeps secrets: mygo.Secrets, the Keychain, in the app, and a
// map in tests.
type secretStore interface {
	Get(key string) ([]byte, error)
	Set(key string, value []byte, opts ...mygo.SecretOptions) error
}

// passwordKey is the Keychain's name of the password of user on server:
// each server and user has its own, so that the settings file never names
// a server whose password the Keychain does not hold.
func passwordKey(server, user string) string {
	return user + "@" + strings.TrimRight(server, "/")
}

// apiKeySecretKey is the Keychain's name of the OpenSubsonic API key for
// server (and user when set), kept separate from passwordKey.
func apiKeySecretKey(server, user string) string {
	base := strings.TrimRight(server, "/")
	if user == "" {
		return "apikey@" + base
	}
	return "apikey:" + user + "@" + base
}

// connectTimeout is how long Connect waits for the server.
const connectTimeout = 15 * time.Second

// settingsModel is where the settings stand, and the Settings window.
type settingsModel struct {
	path    string // the settings file, "" for none
	secrets secretStore
	// file is what the settings file holds, and current the settings the
	// app runs with: the file's, or the environment's where it sets them,
	// and since then the changes made in the window and the sidebar's
	// width. password and apiKey are the current credentials.
	file     settings
	current  *ui.Signal[settings]
	password string
	apiKey   string
	// envDevice is the output device ATTACCA_AUDIO_DEVICE names, "" for
	// none.
	envDevice string

	win  *mygo.Window // the Settings window, nil while closed
	form settingsForm
	// outputs are the choices of Output device (setOutputs).
	outputs *ui.Signal[[]output.Info]
	// connecting is set while Connect waits for the server, and failure
	// says why the last Connect failed.
	connecting *ui.Signal[bool]
	failure    *ui.Signal[string]
}

// settingsForm is what the window's fields hold.
type settingsForm struct {
	server, user, password, apiKey *ui.Signal[string]
	matchRate                      *ui.Signal[bool]
}

func newSettingsModel() settingsModel {
	return settingsModel{
		current: ui.NewSignal(settings{}),
		form: settingsForm{
			server: ui.NewSignal(""), user: ui.NewSignal(""), password: ui.NewSignal(""), apiKey: ui.NewSignal(""),
			matchRate: ui.NewSignal(false),
		},
		outputs:    ui.NewSignalFunc[[]output.Info](nil, nil),
		connecting: ui.NewSignal(false),
		failure:    ui.NewSignal(""),
	}
}

// loadSettings reads the settings file, puts the environment variables
// that are set in the place of their settings, and reads the password and
// API key from the Keychain unless the environment gives them. Main thread.
func (a *App) loadSettings() {
	s := &a.settings
	if s.path != "" {
		data, err := os.ReadFile(s.path)
		if err == nil {
			err = json.Unmarshal(data, &s.file)
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Printf("attacca: read settings: %v", err)
		}
	}
	current := s.file
	for _, env := range []struct {
		name  string
		value *string
	}{
		{"NAVIDROME_URL", &current.Server},
		{"NAVIDROME_USER", &current.User},
		{"NAVIDROME_PASS", &s.password},
		{"NAVIDROME_API_KEY", &s.apiKey},
		{"ATTACCA_AUDIO_DEVICE", &current.OutputDevice},
	} {
		if v := os.Getenv(env.name); v != "" {
			*env.value = v
		}
	}
	s.current.Set(current)
	s.envDevice = os.Getenv("ATTACCA_AUDIO_DEVICE")
	if s.password == "" && current.Server != "" && current.User != "" {
		pw, err := s.secrets.Get(passwordKey(current.Server, current.User))
		switch {
		case err == nil:
			s.password = string(pw)
		case !errors.Is(err, mygo.ErrSecretNotFound):
			log.Printf("attacca: read the password: %v", err)
		}
	}
	if s.apiKey == "" && current.Server != "" {
		key, err := s.secrets.Get(apiKeySecretKey(current.Server, current.User))
		switch {
		case err == nil:
			s.apiKey = string(key)
		case !errors.Is(err, mygo.ErrSecretNotFound):
			log.Printf("attacca: read the API key: %v", err)
		}
	}
}

// saveSettings makes change to the settings the app runs with and to the
// settings file, and writes the file. Main thread.
func (a *App) saveSettings(change func(*settings)) error {
	s := &a.settings
	current := s.current.Peek()
	change(&current)
	s.current.Set(current)
	change(&s.file)
	if s.path == "" {
		return nil
	}
	data, err := json.MarshalIndent(s.file, "", "\t")
	if err != nil {
		return err
	}
	return writeFileAtomic(s.path, data)
}

// openSettings shows the Settings window, bringing it forward when it is
// open. Its fields show the current settings. Main thread.
func (a *App) openSettings() {
	s := &a.settings
	if s.win != nil {
		s.win.Show()
		s.win.Focus()
		return
	}
	a.resetSettingsForm()
	if onMac {
		devices, err := output.Devices()
		if err != nil {
			log.Printf("attacca: list the audio devices: %v", err)
		}
		a.setOutputs(devices)
	}
	s.win = mygo.NewWindow(mygo.WindowOptions{
		Title:             "Settings",
		Width:             settingsWidth,
		Height:            int(settingsHeight),
		UseContentSize:    true,
		DisableResize:     true,
		DisableMinimize:   true,
		DisableMaximize:   true,
		DisableFullScreen: true,
		// Off macOS the menu bar is the main window's: here it stays out
		// of sight, and its keys work.
		AutoHideMenuBar: true,
		BackgroundColor: windowBackground(),
		Content:         ui.View(a.settingsView),
	})
	s.win.OnClosed(func() { s.win = nil })
}

// settingsView builds the Settings window: the server, then, on macOS, the
// audio output. Its fields are the form's signals, and what it shows of the
// app follows the signals the main window shows.
func (a *App) settingsView() {
	ui.Current().SetThemes(lightTheme, darkTheme)
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(canvas), s.Padding(space6, space8)).Children(func() {
		settingsGroup("Server", a.serverSettings)
		if onMac {
			ui.Box().Style(s.Height(1), s.MarginY(space5)).Draw(rule(edgeTop))
			settingsGroup("Audio", a.audioSettings)
		}
	})
}

// serverSettings is the server's group: the address, the user name,
// the password, the optional OpenSubsonic API key, Connect, and the status
// of the connection.
func (a *App) serverSettings() {
	m := &a.settings
	f := m.form
	ready := func() bool {
		if m.connecting.Get() || strings.TrimSpace(f.server.Get()) == "" {
			return false
		}
		hasPassword := strings.TrimSpace(f.user.Get()) != "" && f.password.Get() != ""
		hasAPIKey := strings.TrimSpace(f.apiKey.Get()) != ""
		return hasPassword || hasAPIKey
	}
	settingRow("Address", func(label ui.Element) {
		in := textField(f.server).Placeholder("https://music.example.com").OnSubmit(a.connect)
		in.LabelledBy(label).Style(s.Grow(1))
		if m.current.Peek().Server == "" {
			in.AutoFocus() // the first thing to do
		}
	})
	settingRow("User name", func(label ui.Element) {
		textField(f.user).OnSubmit(a.connect).LabelledBy(label).Style(s.Grow(1))
	})
	settingRow("Password", func(label ui.Element) {
		textField(f.password).Password(true).OnSubmit(a.connect).LabelledBy(label).Style(s.Grow(1))
	})
	settingRow("API key", func(label ui.Element) {
		textField(f.apiKey).Password(true).Placeholder("Optional, or instead of password").OnSubmit(a.connect).LabelledBy(label).Style(s.Grow(1))
	})
	settingRow("", func(ui.Element) {
		status := ui.NewMemo(a.serverStatus)
		failed := func() bool { return status.Get().failed }
		typeSecondary.textOf(func() string { return status.Get().text }).
			Style(s.TextColor(textSecondary), s.When(failed, s.TextColor(textPrimary)), s.Grow(1), s.Shrink(1), s.MinWidth(0))
		secondaryButton(nil, "Connect").Disabled(func() bool { return !ready() }).OnClick(a.connect)
	})
}

// serverLine is the line beside Connect, and whether it tells of a
// failure.
type serverLine struct {
	text   string
	failed bool
}

// serverStatus is the line beside Connect: the Connect under way, how the
// last failed, or the server the app is connected to and its library. The
// client is read as it stands whenever a signal read here changes, as
// each change of the client comes with a change of connecting or of the
// library.
func (a *App) serverStatus() serverLine {
	m := &a.settings
	client := a.client.Load()
	switch {
	case m.connecting.Get():
		return serverLine{text: "Connecting…"}
	case m.failure.Get() != "":
		return serverLine{m.failure.Get(), true}
	case client == nil:
		return serverLine{}
	}
	where := client.ServerURL()
	if u, err := url.Parse(where); err == nil {
		where = u.Host
	}
	connectedAs := "Connected to " + where
	if client.User() != "" {
		connectedAs += " as " + client.User()
	}
	lib, st := a.lib.Get(), a.libState.Get()
	switch {
	case st.err != nil:
		return serverLine{cmp.Or(connectionError(st.err), "Couldn’t load the library from "+where+"."), true}
	case lib == nil:
		return serverLine{text: connectedAs + " · loading the library…"}
	}
	return serverLine{text: connectedAs + " · " + plural(len(lib.Albums), "album")}
}

// audioSettings is the audio output's group: the device, and whether its
// sample rate follows each track. Each applies as it changes.
func (a *App) audioSettings() {
	m := &a.settings
	settingRow("Output device", func(label ui.Element) {
		popUpButton(a.outputName, a.outputMenu).LabelledBy(label)
	})
	settingRow("", func(ui.Element) {
		checkBox(m.form.matchRate, "Match the device’s sample rate to each track").OnChange(func() {
			a.commitAudio(func(st *settings) { st.MatchRate = m.form.matchRate.Peek() })
		})
	})
}

// outputName is the name of the output device the settings name.
func (a *App) outputName() string {
	m := &a.settings
	uid := m.current.Get().OutputDevice
	for _, o := range m.outputs.Get() {
		if o.UID == uid {
			return o.Name
		}
	}
	return ""
}

// outputMenu offers the output devices, System default first, the one the
// settings name checked. Choosing it again changes nothing.
func (a *App) outputMenu(menu *ui.Menu) {
	m := &a.settings
	uid := m.current.Peek().OutputDevice
	for i, o := range m.outputs.Peek() {
		menu.Item(o.Name).Checked(o.UID == uid).OnClick(func() {
			if o.UID != uid {
				a.commitAudio(func(st *settings) { st.OutputDevice = o.UID })
			}
		})
		if i == 0 {
			menu.Separator()
		}
	}
}

// setOutputs makes the choices of Output device: System default, then
// devices, then the device the app plays on when it is not among them, so
// that the window shows the setting as it stands and keeps it until the
// listener chooses another. That device is "Unavailable device", or what
// ATTACCA_AUDIO_DEVICE names, as "null" is no device listed.
func (a *App) setOutputs(devices []output.Info) {
	m := &a.settings
	uid := m.current.Peek().OutputDevice
	outputs := append([]output.Info{{Name: "System default"}}, devices...)
	if !slices.ContainsFunc(outputs, func(o output.Info) bool { return o.UID == uid }) {
		name := "Unavailable device"
		if uid == m.envDevice {
			name = uid + " (ATTACCA_AUDIO_DEVICE)"
		}
		outputs = append(outputs, output.Info{UID: uid, Name: name})
	}
	m.outputs.Set(outputs)
}

// settingsGroup is a group of settings under its title.
func settingsGroup(title string, settings func()) {
	ui.Column().Style(s.Gap(space2)).Children(func() {
		typePartHeading.text(title).Style(s.TextColor(textPrimary), s.MarginBottom(space1))
		settings()
	})
}

// settingRow lays out a setting: its label in the label column, set on the
// column's right edge, then its controls, which controls builds with the
// label to name them by.
func settingRow(label string, controls func(label ui.Element)) {
	ui.Row().Style(s.Gap(space3), s.Align(s.Center)).Children(func() {
		l := typeCaption.text(label).
			Style(s.TextColor(textSecondary), s.TextAlign(s.End), s.Width(settingsLabelWidth), s.NoShrink(true))
		controls(l)
	})
}

// resetSettingsForm fills the fields with the current settings, the
// server's unless a Connect is under way with what they hold.
func (a *App) resetSettingsForm() {
	s := &a.settings
	current, f := s.current.Peek(), s.form
	f.matchRate.Set(current.MatchRate)
	if s.connecting.Peek() {
		return
	}
	f.server.Set(current.Server)
	f.user.Set(current.User)
	f.password.Set(s.password)
	f.apiKey.Set(s.apiKey)
	s.failure.Set("")
}

// connect verifies the server fields, off the main thread. Main thread.
func (a *App) connect() {
	s := &a.settings
	f := s.form
	server := strings.TrimSpace(f.server.Peek())
	user := strings.TrimSpace(f.user.Peek())
	password := f.password.Peek()
	apiKey := strings.TrimSpace(f.apiKey.Peek())
	hasPassword := user != "" && password != ""
	hasAPIKey := apiKey != ""
	if s.connecting.Peek() || server == "" || (!hasPassword && !hasAPIKey) {
		return
	}
	s.failure.Set("")
	var (
		client *navidrome.Client
		err    error
	)
	if hasPassword {
		client, err = navidrome.New(server, user, password)
		if err == nil && hasAPIKey {
			client = client.WithAPIKey(apiKey)
		}
	} else {
		password = ""
		client, err = navidrome.NewWithAPIKey(server, apiKey)
	}
	if err != nil {
		s.failure.Set("Start the address with http:// or https://.")
		return
	}
	s.connecting.Set(true)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), connectTimeout)
		var err error
		if client.APIKeyOnly() {
			err = client.Ping(ctx)
		} else {
			err = client.Login(ctx)
			if err == nil && hasAPIKey {
				err = client.Ping(ctx)
			}
		}
		cancel()
		a.post(func() { a.connected(client, password, apiKey, err) })
	}()
}

// connected follows a Connect's verification. A failure changes nothing
// but the window. Success saves the credentials in the Keychain, then the
// server and user name, and replaces the app's client, downloading its
// library again unless one is shown and up to date. When it is another
// server or another account, the queue, the saved session and the library
// shown go first, and the new client takes its place once the player has
// stopped, so that nothing of the old queue reaches the new server. Main thread.
func (a *App) connected(client *navidrome.Client, password, apiKey string, err error) {
	s := &a.settings
	if err != nil {
		s.connecting.Set(false)
		s.failure.Set(loginError(err))
		return
	}
	current := s.current.Peek()
	same := strings.TrimRight(current.Server, "/") == client.ServerURL() && current.User == client.User()
	server := func(st *settings) { st.Server, st.User = client.ServerURL(), client.User() }
	// The file names the server only once the Keychain holds its credentials.
	var secretErr error
	var secretFailure string
	if password != "" {
		if err := s.secrets.Set(passwordKey(client.ServerURL(), client.User()), []byte(password)); err != nil {
			log.Printf("attacca: save the password: %v", err)
			secretErr = err
			secretFailure = "Connected, but the password couldn’t be saved."
		}
	}
	if secretErr == nil && (apiKey != "" || (same && s.apiKey != "")) {
		if err := s.secrets.Set(apiKeySecretKey(client.ServerURL(), client.User()), []byte(apiKey)); err != nil {
			log.Printf("attacca: save the API key: %v", err)
			secretErr = err
			secretFailure = "Connected, but the API key couldn’t be saved."
		}
	}
	if secretErr != nil {
		s.failure.Set(secretFailure)
		server(&current)
		s.current.Set(current)
	} else if err := a.saveSettings(server); err != nil {
		log.Printf("attacca: save settings: %v", err)
		s.failure.Set("Connected, but the settings couldn’t be saved.")
	}
	s.password = password
	s.apiKey = apiKey
	if same {
		s.connecting.Set(false)
		a.client.Store(client)
		// A refresh under way belongs to the client replaced, and is dropped.
		if st := a.libState.Peek(); a.lib.Peek() == nil || st.err != nil || st.syncing {
			a.startLibrary()
		}
		return
	}
	a.client.Store(nil)
	stopped := a.leaveServer()
	go func() {
		<-stopped
		a.post(func() {
			s.connecting.Set(false)
			a.client.Store(client)
			a.startLibrary()
		})
	}()
}

// leaveServer forgets what belongs to the server the app leaves: the
// queue, the saved session, the library shown with the time of the
// server's last scan it reflects, the plays and favorite changes waiting
// for its refresh and the notices about them, the pages' history. The
// channel it returns closes once the player has stopped and cleared the
// queue. Main thread.
func (a *App) leaveServer() <-chan struct{} {
	stopped := a.player.Clear()
	a.session, a.restoring = sessionLive, nil
	if a.sessionPath != "" {
		if err := os.Remove(a.sessionPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Printf("attacca: %v", err)
		}
	}
	a.lib.Set(nil)
	a.scanned, a.plays, a.favoriteChanges = time.Time{}, nil, nil
	a.notices.Set(nil)
	a.playerLib.Store(nil)
	a.nav.Reset(startPage)
	return stopped
}

// commitAudio makes change to an audio setting, saves it, and moves
// playback to the output the settings now name. change sets the one field
// the listener changed, so that a value the environment gives for the other
// is not saved with it. Main thread.
func (a *App) commitAudio(change func(*settings)) {
	if err := a.saveSettings(change); err != nil {
		log.Printf("attacca: save settings: %v", err)
	}
	a.player.SetOutput(a.settings.current.Peek().outputOptions())
}

// loginError says why a login failed, in words a listener can act on.
func loginError(err error) string {
	return cmp.Or(connectionError(err), "No Navidrome server answered at this address.")
}

// connectionError says what is wrong when the server refused the login or
// was out of reach, in words a listener can act on, and "" for any other
// error.
func connectionError(err error) string {
	switch {
	case errors.Is(err, navidrome.ErrPasswordLoginDisabled):
		return "Password login is disabled on this server. Use an OpenSubsonic API key instead."
	case errors.Is(err, navidrome.ErrInvalidAPIKey):
		return "Invalid API key."
	case errors.Is(err, navidrome.ErrUnauthorized):
		return "Wrong user name or password."
	}
	if _, ok := errors.AsType[*url.Error](err); ok {
		return "Can’t reach the server at this address."
	}
	return ""
}
