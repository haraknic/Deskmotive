# Changelog

All notable changes to Deskmotive are documented here.

The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and the project uses [Semantic Versioning](https://semver.org/). The release workflow publishes the section matching `VERSION` as the GitHub release notes.

## [Unreleased]

## [0.3.0] - 2026-12-21

### Added

- **Encryption on the network.** The viewer, the pairing code and Desktop mode frames now travel over HTTPS and secure WebSockets (TLS 1.3), on the same port. Game mode's WebRTC negotiation runs over that encrypted channel too; its video was already encrypted (DTLS-SRTP). The certificate is self-signed, created on first start, stored in your user profile and renewed automatically; the dashboard shows its fingerprint. Encryption costs no measurable latency.
- `--no-tls` serves the network unencrypted, as before.
- Viewers now keep the laptop screen awake while streaming (the Screen Wake Lock API needs HTTPS).

### Changed

- Share links and the QR code use `https://`. Plain HTTP from another device is redirected to HTTPS and never answered in the clear; the dashboard on the PC itself stays on `http://127.0.0.1`.

### Upgrading

- After updating, **reload the viewer page on the laptop once** (or open the new `https://` address). The first visit shows a certificate warning to accept once.

## [0.2.0] - 2026-12-20

### Added

- **Windows installer** (`Deskmotive-Setup-windows-amd64.exe`): installs to Program Files with Start menu entries and an Apps & features entry, includes FFmpeg 8.1 for Game mode, and adds a firewall rule for private networks. Supports silent install and uninstall (`/S`).
- **Automatic updates**: checks GitHub at start and every six hours, downloads new releases in the background, verifies them against `SHA256SUMS.txt`, and installs on one click from the dashboard (installer, portable `.exe` or AppImage). The restart keeps the pairing code and display. `--no-update-check` turns it off.
- **Game mode**: hardware or x264 H.264 over WebRTC for games and fast motion. Toggle with <kbd>G</kbd> in the viewer or start the host with `--mode game`. New flags `--game-encoder`, `--game-fps`, `--game-bitrate` and `--ffmpeg`.
- Encoders tuned for latency: AMD AMF, NVIDIA NVENC, Intel Quick Sync, x264 and Media Foundation, with automatic fallback, and a switch from x264 to the GPU encoder when the CPU cannot keep up.
- `?selftest` viewer flag that measures glass-to-glass latency, plus opt-in latency probes for development.

### Changed

- All viewers of a display now share one capture. Windows allows only one Desktop Duplication session per display and process, so a second viewer used to fall back to slow GDI capture.

### Fixed

- Encoder processes are tied to the host with a Windows job object (and the parent-death signal on Linux), so they can never outlive a crashed or killed host.

## [0.1.1] - 2026-12-19

### Fixed

- Windows Defender flagged the `.exe` as `Behavior:Win32/DefenseEvasion.A!ml` when it started. The host opened the dashboard by launching `rundll32`, a pattern malware also uses; it now opens the browser through the regular Windows shell API.
- The Windows build is no longer stripped of its symbol table, which reduces antivirus machine-learning false positives for Go programs.

## [0.1.0] - 2026-12-19

First public release.

### Added

- Host for Windows (DXGI Desktop Duplication with automatic GDI fallback) and Linux (X11) as a single dependency-free binary.
- Browser viewer served by the host: no install on the laptop, fullscreen with <kbd>F</kbd>, stats overlay with <kbd>S</kbd>, automatic reconnect.
- Tile-based delta encoding: 64×64 tile diffing, strip merging and parallel encoding on all cores.
- Automatic codec per region: lossless PNG for text and UI, JPEG for photographic content (`--codec`, `--quality`).
- Frame acknowledgements with at most two frames in flight, plus end-to-end latency reporting.
- Separate 125 Hz cursor channel with shape hints (arrow, text, hand, resize, move, wait, crosshair, not-allowed).
- Pairing codes with per-address lockout, loopback-only dashboard with DNS-rebinding and CSRF protection.
- Host dashboard: viewer link and QR code, visual display picker, live viewer stats, stop button.
- mDNS announcement as `deskmotive.local`, LAN address ranking that skips VPN and virtual adapters, `--advertise` override.
- `--demo` mode with synthetic displays for trying Deskmotive without a real screen.
- CI: tests on Linux (race detector) and Windows, viewer tests in Node, packaging dry runs on every pull request, a gatekeeper bot that closes pull requests with failing tests, and automated releases of the Windows `.exe` and Linux AppImage.

[Unreleased]: https://github.com/haraknic/Deskmotive/compare/v0.3.0...HEAD
[0.3.0]: https://github.com/haraknic/Deskmotive/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/haraknic/Deskmotive/compare/v0.1.1...v0.2.0
[0.1.1]: https://github.com/haraknic/Deskmotive/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/haraknic/Deskmotive/releases/tag/v0.1.0
