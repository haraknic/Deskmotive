# Contributing to Deskmotive

Thanks for helping out. This page covers how changes get from your machine into a release.

## Workflow

1. **Branch from `main`.** Name the branch after the change: `feat/viewer-quality-slider`, `fix/dxgi-rotation`, `docs/linux-setup`. Nobody pushes to `main` directly, because every push to `main` runs the release pipeline.
2. **Make the change, with tests.** Run the checks locally before pushing:
   ```bash
   gofmt -l .          # must print nothing
   go vet ./...
   go test ./...
   npm test            # viewer protocol tests, no dependencies to install
   ```
3. **Open a pull request** against `main`. Use a [Conventional Commits](https://www.conventionalcommits.org/) title, for example `feat(viewer): add a quality slider` or `fix(capture): recover after a display mode change`. The *Semantic PR title* check enforces this.
4. **PR Tests** runs automatically: lint, Go tests on Linux (with `-race`) and Windows, viewer tests, and a dry run that builds the real `.exe` and AppImage.
5. **If PR Tests fails, the PR Gatekeeper closes the pull request**, labels it `tests-failing` and comments with the run link. Push a fix to the same branch and reopen the pull request; a green run removes the label.
6. A maintainer reviews and squash-merges.

## Releases

Deskmotive uses [Semantic Versioning](https://semver.org/):

- **MAJOR** for incompatible changes (for example a wire-protocol change that breaks older viewers),
- **MINOR** for new, backwards-compatible features,
- **PATCH** for fixes.

To cut a release, bump [`VERSION`](VERSION) and move the `Unreleased` notes into a new section of [`CHANGELOG.md`](CHANGELOG.md) in the same pull request. After merge, the Release workflow tests again, builds every artifact and publishes `v<VERSION>`. Merges that leave `VERSION` alone still build, but publish nothing.

## Code layout and conventions

- Go code lives in `cmd/` and `internal/`, formatted with `gofmt`. Keep the hot path (capture → diff → encode → send) allocation-free where practical and benchmark it (`go test -bench . ./internal/encoder/`).
- The wire format is defined twice, in `internal/protocol/protocol.go` and `web/static/protocol.js`. Both test suites check the same golden byte strings, so change them together.
- The viewer is plain HTML, CSS and ES modules with no build step and no dependencies. Keep it that way.
- Platform code uses build tags (`_windows.go`, `_linux.go`). Anything that needs a real display must have a path the synthetic capturer can test.

## Reporting bugs

Open an issue with your OS, the Deskmotive version (`deskmotive --version`), the browser on the viewer side and what the stats overlay (<kbd>S</kbd>) shows. For security issues, follow [SECURITY.md](SECURITY.md) instead.
