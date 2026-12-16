# Attacca

Attacca is a native Go desktop client for Navidrome, built for classical music libraries. It targets macOS first, runs the same code on Linux, and supports Windows 11 as best effort.

Every colour, type style, radius, spacing, size and duration lives in `internal/app/tokens.go`.

## Docs

- `docs/design.md`: read before changing scope, screen behaviour, keyboard or pointer interaction, or visual language; update it first when a design decision changes.
- `docs/architecture.md`: read before changing the Navidrome client, library cache or sync, audio engine, cover cache, or platform-specific behaviour.
- `docs/development.md`: read for running visual frame checks (`TestFrames`), e2e automation, Linux desktop verification, loopback audio tests, or cutting a release.

## MyGo

The project pins `github.com/egoist/mygo` v1.0.0-beta.11, whose views run once and follow signals. Check its API directly in `go list -m -f '{{.Dir}}' github.com/egoist/mygo`.

## Checks

Run targeted tests while working and the full suite once at the end, one suite at a time:

```sh
golangci-lint run && go tool mygo vet && go test -race ./...
```

Verify UI headlessly with `ui.NewTester` through `tester` and `window` in `internal/app/helpers_test.go`. A visual change is done after inspecting its rendered light and dark frames:

```sh
ATTACCA_FRAMES="$PWD/build/frames" go test ./internal/app -run TestFrames
```

Two test rules:

- Tests that read saved settings start from `newSettingsTestApp`, which clears any `NAVIDROME_*` environment variables.
- Audio tests play on `output.Null` against a local `httptest` server. Real-device tests sit behind the `loopback` build tag.

## Boundaries

- Keep Navidrome read-only in development; only favorites and play-reporting features write to the server.
- Keep server addresses, credentials, and library dumps out of the repository, logs, and reports.
- Signal or quit only processes you started.
- End a report with only the few items that require a person at the live app.
