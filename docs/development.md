# Development and Release

## Prerequisites

- Go 1.27.5 or later
- `golangci-lint` v2
- NSIS (`brew install makensis` on macOS, `apt install nsis` on Debian/Ubuntu) when building Windows installers off Windows

## Development Environment Variables

When set, these override saved settings for the session and are never written to `settings.json`:

| Variable | Purpose |
|---|---|
| `NAVIDROME_URL` | Server URL |
| `NAVIDROME_USER` | User name |
| `NAVIDROME_PASS` | Password |
| `NAVIDROME_API_KEY` | OpenSubsonic API key |
| `ATTACCA_AUDIO_DEVICE` | macOS output device UID, or `null` to play silently on a clock |

## Checks and Tests

Run the full check suite (audio tests use the null output device and produce no sound):

```sh
golangci-lint run && go tool mygo vet && go test -race ./...
```

### Real library snapshot and frame rendering

Tests in `internal/library/real_test.go` and real-data screens in `TestFrames` use an uncommitted snapshot in `testdata/local/`. Download one from a server configured via `NAVIDROME_*`:

```sh
go run ./tools/snapshot
```

Render UI screens to 2x light and dark PNGs headlessly:

```sh
ATTACCA_FRAMES="$PWD/build/frames" go test ./internal/app -run TestFrames
```

### Loopback audio tests

Bit-exact output tests sit behind the `loopback` build tag and stay out of the normal suite:

```sh
go test -tags=loopback -v ./internal/audio/output
```

- **macOS**: Binds only to BlackHole.
- **Linux**: Loads a temporary PulseAudio null sink itself.
- **Windows**: Runs only inside an RDP session against Remote Audio.

### Running the live app for verification

Use `ui.NewTester` for headless UI verification whenever possible. Launch the live app only for audio output against a server, window chrome, or system Now Playing:

```sh
GOFLAGS=-tags=e2e MYGO_AUTOMATION="$TMPDIR/attacca.sock" ATTACCA_AUDIO_DEVICE=null go tool mygo dev -background
```

Keep `ATTACCA_AUDIO_DEVICE=null` unless verifying audible output. Quit the process when finished.

### Linux desktop checks

Changes touching menus, shortcuts, fonts, top-bar chrome, or `mygo.json` should also be checked on a Linux desktop:

- Render frames on Linux to verify fontconfig serif and sans resolution.
- Send menu shortcuts through `/dev/uinput` (GTK ignores menu accelerators from `wtype` or automation keys) after confirming the Attacca window has focus.
- Run with `GDK_BACKEND=x11` to inspect window-button clearance when the Wayland compositor draws none.

## Release Process

Releases are built by `.github/workflows/release.yml` when a `v*` tag is pushed.

### Signing secrets

The workflow needs two repository secrets:

| Secret | Contents | If lost |
|---|---|---|
| `MYGO_UPDATER_PRIVATE_KEY` | `mygo-update.key`, signs updates | Installed copies accept no further updates and must be reinstalled |
| `MACOS_SIGNING_PEM` | `macos-signing.pem`, the private key and certificate named `Attacca Release Signing` | macOS asks once more for Keychain access after the next update |

Keep the originals outside the repository, with a backup.

### Cutting a release

1. Run the full local check suite on `main`:
   ```sh
   golangci-lint run && go tool mygo vet && go test -race ./...
   ```
2. Set `"version"` in `mygo.json` (semantic version without a leading `v`) and add a `## <version>` section to `CHANGELOG.md`. The build fails without that section: it becomes the release notes and the text of the update window. Commit and push `main`.
3. Create and push the matching tag:
   ```sh
   git tag v0.2.0
   git push origin v0.2.0
   ```
4. Wait for the **Release** workflow. It builds and signs all targets and uploads them, with update manifests and `SHA256SUMS`, to a **draft release**.
5. Review the draft and publish it. Publishing offers the update to every installed copy:
   ```sh
   gh release edit v0.2.0 --draft=false
   ```
