# Architecture

This document describes Attacca's package layout, data flow, audio engine, and platform differences.

## Package Layout

Attacca is written in Go with MyGo's native UI (`github.com/egoist/mygo` v1.0.0-beta.15), no frontend bundle, and no cgo. Because Attacca renders no web views, production builds pass `-tags=mygo_nowebview` and `mygo.json` sets `linux.webview: false`.

```
main.go                  entry point
automation_e2e.go        optional automation plugin (build tag: e2e)
internal/
  navidrome/             Navidrome native API and Subsonic API client
  library/               in-memory library, work grouping, facets, search, disk cache
  audio/                 gapless audio engine, track loader, transport
    stream/              HTTP range reader with read-ahead buffer and reconnect
    decode/              FLAC (custom), ALAC, WAV, AIFF, MP3, AAC, Vorbis decoders
    resample/            linear-phase sample-rate converter
    output/              OS audio outputs (CoreAudio, PulseAudio, WASAPI, null)
  player/                play queue, listen/scrobble tracker, playback controller, session
  app/                   native UI views, design tokens, cover cache, OS integration
tools/snapshot/          downloads a local library snapshot for tests and frame rendering
assets/icon/build.py     generates the Icon Composer layers and fallback PNG
```

## User Data and Cache Files

- **User data directory**: `settings.json`, `session.json`, and `library.cache`.
- **Cache directory**: downloaded cover art.
- **Credentials**: stored in the OS keychain (macOS Keychain, Linux Secret Service, Windows Credential Manager) before `settings.json` is written, so `settings.json` never references a server without stored credentials.

## Navidrome Integration and Library Sync

Attacca uses two Navidrome APIs:

- **Navidrome native API** (`/auth/login`, `/api/album`, `/api/song`, `/api/artist`, always with `missing=false`): used by default when password credentials are configured because only it exposes participant roles, artist sort names, and raw tags. Because this API is undocumented and subject to change, all calls stay inside `internal/navidrome`.
- **Subsonic / OpenSubsonic API**: serves raw audio streams (`format=raw`, preventing server-side transcoding), cover art, album favorites (`albumId`), play reporting, and `/rest/ping` credential validation. Supports OpenSubsonic `apiKey` authentication alongside legacy MD5-salted password tokens. When configured in API-key-only mode (for example on OIDC-only servers with `HidePasswordLogin`), library sync falls back to paginated `/rest/getAlbumList2`, bounded concurrent `/rest/getAlbum`, and `/rest/getArtists`.

### Local-first caching and refresh

- Attacca downloads the entire library and keeps a versioned copy (`library.cache`, keyed by format version, server URL, and user) on disk. This suits libraries up to tens of thousands of tracks.
- On launch, the window opens immediately, populates from disk off the main thread, and refreshes in the background.
- While running, window focus and sidebar clicks query the server's scan status (a tiny request). A full refresh runs only when the server's last scan time changes, skipping while the server is scanning or while a favorite update is in flight.
- A refresh swaps the in-memory and on-disk library atomically only after all requests succeed and albums/songs match consistently. Favorites and plays recorded during a refresh are reapplied on top of the new snapshot.
- All facet counts and filters are computed locally because server counts can include missing files and cannot filter albums by track-level tags such as `period`.

### Date tag precedence

Navidrome's computed date fields cross-fill missing dates (for example, copying a release year into a recording date). For each of `recordingdate`, `releasedate`, and `originaldate`: if any item in the library carries that raw tag, Attacca uses only that tag for that date kind; otherwise it falls back to Navidrome's field.

## Audio Engine

`internal/audio` runs without cgo, calling native audio APIs via `purego` (macOS, Linux) and `syscall` COM bindings (Windows).

- **Formats and decoding**: FLAC up to 24-bit, ALAC, WAV, and AIFF decode bit-exactly; MP3, AAC (MP4/M4A), and Ogg Vorbis trim encoder delay and padding when declared. Each decoder opens from headers alone and seeks in one or two range requests. The FLAC decoder is Attacca's own implementation, tested against the IETF FLAC test vectors.
- **Pipeline**: Samples pass to the output as 32-bit floats (exact for 24-bit PCM). At 100% volume and matched sample rate, file samples reach the device unchanged (verified via loopback at 44.1–192 kHz on macOS and Linux, and 44.1 kHz on Windows).
- **Resampling**: A single linear-phase filter (±0.01 dB passband, >140 dB stopband) runs continuously across consecutive same-rate tracks so gapless boundaries remain sample-exact even when resampling.
- **Gain and fades**: Volume maps 0–100 to `(v/100)^3` with a ~30 ms ramp (bypassed at 100). Pause fades out cleanly; non-zero seeks fade in over 10 ms. No ReplayGain, EQ, or dither is applied.
- **Gapless transitions**: The next track opens as soon as the current one plays and is replaced if queue edits change the successor. Consecutive tracks at the same sample rate play as one uninterrupted stream; a sample-rate change reopens the device with a brief silence.
- **Streaming and error handling**: Each open track reads into an up-to-32 MiB read-ahead HTTP buffer, resuming broken connections by byte range seamlessly while buffered audio lasts. If audio stalls for 15 seconds, playback stops with an error at the current position rather than skipping to the next track. Damaged or truncated files play as far as valid audio lasts, then stop with an error.
- **Controller and session**: One `player.Controller` serializes all commands and engine events, tracking exact playback position from device-counted samples (polled on state transitions and a 1 s tick, interpolated from the clock in between). `session.json` saves queue, position, volume, and mute 2 seconds after changes, every 30 seconds during playback, and on quit; launches always restore paused.

## UI Architecture and Cover Cache

- **Signals and memos**: Views construct once and bind to signals; derived lists and sort/filter results are memos. Background work posts results back to the main thread through the window handler.
- **Navigation**: Uses MyGo's `Router` to retain recent pages in history; per-section state (sort, filters, scroll position) is preserved across fresh visits in the app model.
- **Virtualized album grid**: Built as a `ui.List` of card rows so row height adapts dynamically to card width.
- **Cover cache**: Fetches server-scaled covers sized for 2x displays only while a cover view is in view (or within one row of the viewport). Decodes off the main thread, keeps visible covers plus up to 32 MB of recently viewed decoded pixels in memory, and releases freed memory back to the OS after 10 seconds of inactivity. Go's GC target is set to `50` because cover pixel buffers contain no pointers and keeping the heap tighter costs little GC work.

## Updates and Signing

MyGo's updater plugin reads the update manifests of the latest GitHub release and installs only archives signed with the Ed25519 key whose public half is in `mygo.json`. Copies installed with `install.sh`, `install.ps1`, the `.dmg`, or the Windows installer update themselves; `.deb` and `.rpm` installs belong to the package manager and do not.

macOS releases are signed with a fixed self-signed certificate. The Keychain grants access to a signing identity, and an ad-hoc signature is a new identity in every build, so ad-hoc updates would make macOS ask for the login password each time before the app could read the server password. The certificate does not satisfy Gatekeeper; `install.sh` avoids the quarantine attribute instead.

## Platform Differences

Platform branches in `internal/app` use `onMac` and `onWindows`.

| Area | macOS (primary) | Linux | Windows 11 (best effort) |
|---|---|---|---|
| **Shortcuts** | `Cmd` | `Ctrl` | `Ctrl`; Quit has no shortcut (`Alt+F4` / close quits) |
| **Menus** | System menu bar with App menu | Auto-hidden window menu bar (`Alt`/`F10`); Settings and Quit in File, Check for Updates in Help | Hidden menu bar opening as popup (`Alt`/`F10`); Settings and Exit in File, Check for Updates in Help |
| **Typography** | New York + Songti SC / SF | fontconfig `serif` / desktop UI sans | Sitka Text + SimSun / Segoe UI |
| **Window chrome** | Hidden-inset title bar, custom traffic lights | Desktop-managed buttons; top bar clears right-side buttons | Right-side window buttons; initial window clamped to primary work area |
| **System media & secrets** | MediaPlayer Now Playing, Keychain | MPRIS, Secret Service (GNOME Keyring / KWallet) | System Media Transport Controls, Credential Manager |
| **Audio output** | CoreAudio AudioQueue (semaphore-signalled callback, no Go on audio thread); selectable output device and optional sample-rate matching (off by default); pauses on device loss or sleep | PulseAudio protocol (PulseAudio / PipeWire); tracks sent at native rate; no device/rate setting | WASAPI shared mode on default output via dedicated COM thread; resamples to system mix rate; follows default device changes and pauses on device loss; no device/rate setting |
