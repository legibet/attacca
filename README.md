# Attacca

Attacca is a desktop client for [Navidrome](https://www.navidrome.org/), built for classical music libraries.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/screenshot-dark.png">
  <source media="(prefers-color-scheme: light)" srcset="docs/images/screenshot-light.png">
  <img alt="Attacca album view showing works grouped by movement, performer roles, and sleeve metadata" src="docs/images/screenshot-light.png">
</picture>

## Install

Download a release from [GitHub Releases](https://github.com/legibet/attacca/releases):

- **macOS**: Open `attacca-<version>.dmg` and drag `Attacca.app` to Applications.
- **Linux**: Install the `.deb` or `.rpm`, or place `attacca-<version>-linux-<arch>.tar.gz` next to `install.sh` and run `sh install.sh`.
- **Windows**: Run `attacca-setup-<version>-amd64.exe`.

Builds are unsigned. On macOS, clear the quarantine attribute after copying the app to Applications:

```sh
xattr -dr com.apple.quarantine /Applications/Attacca.app
```

On Windows, if SmartScreen warns on launch, choose More info → Run anyway.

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
