# Attacca

[![Listed on Awesome MyGo](https://awesomemygo.dev/badge.svg)](https://awesomemygo.dev/apps/attacca)

Attacca is a desktop client for [Navidrome](https://www.navidrome.org/), built for classical music libraries.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/screenshot-dark.png">
  <source media="(prefers-color-scheme: light)" srcset="docs/images/screenshot-light.png">
  <img alt="Attacca album view showing works grouped by movement, performer roles, and sleeve metadata" src="docs/images/screenshot-light.png">
</picture>

## Install

**macOS and Linux**

```sh
curl -fsSL https://github.com/legibet/attacca/releases/latest/download/install.sh | sh
```

**Windows** (PowerShell)

```powershell
irm https://github.com/legibet/attacca/releases/latest/download/install.ps1 | iex
```

### Manual download

[GitHub Releases](https://github.com/legibet/attacca/releases) also has:

- **macOS**: `attacca-<version>.dmg`. The app is not notarized, so after dragging it to Applications, clear the quarantine attribute:
  ```sh
  xattr -dr com.apple.quarantine /Applications/Attacca.app
  ```
- **Linux**: `.deb` and `.rpm` packages.
- **Windows**: `attacca-setup-<version>-amd64.exe`.

## Build from source

Requires Go 1.27.4 or later.

Run locally:

```sh
go tool mygo dev
```

Build a release package (Attacca uses no webview, so pass `mygo_nowebview`):

```sh
GOFLAGS=-tags=mygo_nowebview go tool mygo build -platform darwin/universal
GOFLAGS=-tags=mygo_nowebview go tool mygo build -platform linux/amd64
GOFLAGS=-tags=mygo_nowebview go tool mygo build -platform windows/amd64
```

Building the Windows installer off Windows requires NSIS (`makensis`).

For tests, frame rendering, environment variables, and the release process, see [docs/development.md](docs/development.md).

## License

MIT ([LICENSE](LICENSE)). Third-party notices are listed in [THIRD_PARTY_LICENSES](THIRD_PARTY_LICENSES).
