<p align="center">
  <img src="docs/assets/banner.svg" alt="Deskmotive: turn any laptop into a low-latency second monitor" width="100%">
</p>

<p align="center">
  <a href="https://github.com/haraknic/Deskmotive/releases/latest"><img alt="Latest release" src="https://img.shields.io/github/v/release/haraknic/Deskmotive?sort=semver&style=flat-square&color=ff7a45&label=release"></a>
  <a href="https://github.com/haraknic/Deskmotive/actions/workflows/release.yml"><img alt="Build" src="https://img.shields.io/github/actions/workflow/status/haraknic/Deskmotive/release.yml?branch=main&style=flat-square&label=build"></a>
  <a href="https://github.com/haraknic/Deskmotive/actions/workflows/pr-tests.yml"><img alt="PR tests" src="https://img.shields.io/github/actions/workflow/status/haraknic/Deskmotive/pr-tests.yml?style=flat-square&label=PR%20tests"></a>
  <img alt="Go version" src="https://img.shields.io/github/go-mod/go-version/haraknic/Deskmotive?style=flat-square&color=00ADD8">
  <a href="LICENSE"><img alt="License: GPL-3.0" src="https://img.shields.io/github/license/haraknic/Deskmotive?style=flat-square&color=8b949e"></a>
</p>

<p align="center">
  <b>Use the laptop next to you as a second monitor for your PC.</b><br>
  No cables, no cloud, no account. The PC streams over your own router and the laptop only needs a browser.
</p>

<p align="center">
  <a href="#quick-start">Quick start</a> ·
  <a href="#make-it-a-real-second-monitor">Virtual display setup</a> ·
  <a href="#how-it-works">How it works</a> ·
  <a href="#options">Options</a> ·
  <a href="#troubleshooting">Troubleshooting</a>
</p>

---

## Why Deskmotive

Deskmotive does the same job as [Deskreen](https://github.com/pavlobu/deskreen): it turns another device into an extra screen for your computer. It is built for one setup in particular, a desktop PC plus a laptop on the same network, and it puts most of its effort into latency.

The host is a single Go binary with no runtime dependencies. The viewer is a web page the host serves itself, so the laptop installs nothing. Frames never leave your network.

<table>
  <tr>
    <td width="50%" valign="top">
      <img src="docs/assets/icons/bolt.svg" width="40" height="40" alt=""><br>
      <b>Built for latency</b><br>
      GPU desktop capture, tile diffing, encoding spread across every core, and at most two frames on the wire. On a LAN the screen keeps up with your mouse.
    </td>
    <td width="50%" valign="top">
      <img src="docs/assets/icons/router.svg" width="40" height="40" alt=""><br>
      <b>Local only</b><br>
      Everything travels PC → router → laptop. No relay servers, no sign-in, works without internet. Announces itself as <code>deskmotive.local</code>.
    </td>
  </tr>
  <tr>
    <td valign="top">
      <img src="docs/assets/icons/text.svg" width="40" height="40" alt=""><br>
      <b>Sharp text</b><br>
      Flat UI regions (text, code, windows) are sent lossless. Photos and video go as JPEG. The choice is made per region, on every frame.
    </td>
    <td valign="top">
      <img src="docs/assets/icons/cursor.svg" width="40" height="40" alt=""><br>
      <b>Instant cursor</b><br>
      The pointer is streamed on its own channel at 125 Hz and drawn on top, so it never waits behind a big repaint. Text, hand and resize shapes included.
    </td>
  </tr>
  <tr>
    <td valign="top">
      <img src="docs/assets/icons/browser.svg" width="40" height="40" alt=""><br>
      <b>Nothing to install on the laptop</b><br>
      Firefox, Chrome, Edge or anything modern. Press <kbd>F</kbd> for fullscreen. A tablet or a second laptop works too.
    </td>
    <td valign="top">
      <img src="docs/assets/icons/lock.svg" width="40" height="40" alt=""><br>
      <b>Pairing code</b><br>
      Viewers need a 6-digit code shown only on the PC. Wrong guesses lock the address out, and the control dashboard only answers on <code>localhost</code>.
    </td>
  </tr>
  <tr>
    <td valign="top">
      <img src="docs/assets/icons/monitors.svg" width="40" height="40" alt=""><br>
      <b>Pick any display</b><br>
      The dashboard draws your monitor layout. Click the virtual display and connected viewers switch over immediately.
    </td>
    <td valign="top">
      <img src="docs/assets/icons/package.svg" width="40" height="40" alt=""><br>
      <b>One file</b><br>
      A portable <code>.exe</code> for Windows and an <code>.AppImage</code> for Linux, built and tested by GitHub Actions on every release.
    </td>
  </tr>
</table>

## Quick start

**1. Download Deskmotive on the PC you want to extend.**

| Platform | Download |
| --- | --- |
| Windows 10/11 (x64), **installer** (recommended) | [`Deskmotive-Setup-windows-amd64.exe`](https://github.com/haraknic/Deskmotive/releases/latest/download/Deskmotive-Setup-windows-amd64.exe) |
| Windows 10/11 (x64), portable | [`Deskmotive-windows-amd64.exe`](https://github.com/haraknic/Deskmotive/releases/latest/download/Deskmotive-windows-amd64.exe) |
| Linux, X11 (x64) | [`Deskmotive-x86_64.AppImage`](https://github.com/haraknic/Deskmotive/releases/latest/download/Deskmotive-x86_64.AppImage) |
| Linux tarballs (x64, arm64) | [all release files](https://github.com/haraknic/Deskmotive/releases/latest) |

**2. Run it.** On Windows, run the installer: it puts Deskmotive in *Program Files* with a Start menu entry, includes FFmpeg for [Game mode](#game-mode), and adds a firewall rule for private networks, so Windows doesn't have to ask. Uninstall it from **Settings → Apps** like any other program. The portable `.exe` runs from anywhere; click **Allow** when Windows Firewall asks about *private* networks. On Linux:

```bash
chmod +x Deskmotive-x86_64.AppImage
./Deskmotive-x86_64.AppImage
```

A console window prints the address, the pairing code and a QR code, and the **dashboard** opens in your browser:

<p align="center"><img src="docs/assets/dashboard.jpg" alt="The Deskmotive host dashboard showing the viewer URL, pairing code, QR code, display picker and live viewer stats" width="820"></p>

**3. On the laptop, open the address** (for example `https://192.168.1.42:7777`), type the pairing code, then press <kbd>F</kbd> for fullscreen. Scanning the QR code with a phone or tablet skips the code entirely.

The connection is encrypted with a certificate Deskmotive makes for itself, so **the first visit shows a certificate warning**. In Chrome or Edge choose **Advanced → Proceed**; in Firefox **Advanced → Accept the risk and continue**. The browser remembers the choice. To be sure you are talking to your PC, compare the certificate's SHA-256 fingerprint (click the warning or padlock icon → certificate) with the one shown on the dashboard.

<p align="center"><img src="docs/assets/viewer.jpg" alt="The viewer on the laptop, showing the shared display with the toolbar and the stats overlay" width="820"><br><sub>The viewer running <code>--demo</code>, with the toolbar and the <kbd>S</kbd> stats overlay.</sub></p>

That is the whole setup for *mirroring* a screen. To get a real *extra* monitor you can drag windows onto, add a virtual display (next section).

## Make it a real second monitor

Windows only lets you drag windows onto a display it believes exists. The laptop is not physically attached, so you give Windows a virtual one. Deskmotive then streams that display.

### Windows: virtual display driver (recommended)

1. Install a virtual display driver such as [Virtual Display Driver](https://github.com/VirtualDrivers/Virtual-Display-Driver) (free and open source). It adds a monitor that exists only in software.
2. Open **Settings → System → Display** and set *Multiple displays* to **Extend these displays**. Drag the new display to the side of your main one where the laptop sits.
3. Set the virtual display's **resolution to match the laptop's screen** (for example 1920×1080 or 1366×768) so the picture fills the laptop with no black bars.
4. In the Deskmotive dashboard, click the virtual display. Deskmotive already picks the first non-primary display on start, so this is often already done.

### Windows or Linux: HDMI dummy plug

An HDMI or DisplayPort "dummy plug" (a few dollars) makes the graphics card think a monitor is attached. Plug it into a free port, extend the desktop to it as above, and choose it in the dashboard. This also works on Linux hosts, where virtual display support depends on your graphics driver.

> [!TIP]
> The viewer asks the browser to keep the laptop's screen awake while it streams. If your screen saver still kicks in, turn it off while you use the laptop as a monitor (Linux Mint: **System Settings → Power Management** and **Screensaver**).

## Game mode

Desktop mode (the default) sends sharp, lossless text and costs almost nothing when the screen is still. For games and fast motion there is **Game mode**: the PC encodes the display as H.264 video and streams it over **WebRTC**, the same technique browser cloud-gaming services use. Press <kbd>G</kbd> in the viewer, or start the host with `--mode game` to make it the default.

**Why it is faster for motion**

- **H.264 instead of image tiles.** A full 1080p screen changing at 120 fps costs about 20–40 Mbit/s instead of hundreds.
- **UDP, not TCP.** A lost Wi-Fi packet is re-sent on its own (NACK) instead of stalling everything behind it, so there are no freeze-then-catch-up hiccups.
- **No queues anywhere.** Deskmotive captures the screen itself (event-driven DXGI), converts it on all cores (≈1.5 ms per 1080p frame), and hands the encoder only the newest frame. The browser is told to show every frame the moment it is decoded (playout delay 0, no jitter buffer).

**Requirements**

- FFmpeg on the PC. **The Windows installer includes it.** Otherwise put [FFmpeg](https://ffmpeg.org/download.html) on `PATH` or next to `deskmotive.exe`, or pass `--ffmpeg` (on Windows, `winget install Gyan.FFmpeg`).
- A viewer browser that can decode H.264 over WebRTC: Chrome, Edge, Brave and Firefox all can. In Firefox, keep the *OpenH264* plugin enabled (`about:addons` → Plugins).

**Encoders.** `--game-encoder auto` (the default) tries them in this order:

| Encoder | Encode time, 1080p (measured) | Cost |
| --- | --- | --- |
| `x264` (first on CPUs with 8+ threads) | ≈4 ms | about 3–4 CPU cores |
| `amf` (AMD), `nvenc` (NVIDIA), `qsv` (Intel) | ≈11 ms at 120 fps, ≈20 ms at 60 fps on AMD | almost no CPU |
| `mf` (Windows Media Foundation) | depends on the driver | last resort |

If the CPU encoder cannot keep up (say a demanding game is using the cores), `auto` switches to the GPU encoder by itself after two seconds.

**Getting the lowest latency (rhythm games such as osu!)**

1. Set the virtual display to **120 Hz or more** in the virtual display driver's settings. Capture can never be faster than the display's refresh rate.
2. Match the virtual display's resolution to the laptop screen, so the laptop never scales.
3. Wire the PC to the router; use 5 GHz Wi-Fi on the laptop, close to the router.
4. Press <kbd>F</kbd> for fullscreen and <kbd>S</kbd> for stats. *Net + display* is the browser's own estimate of network, decode and display time.

The video arrives on **UDP port 7777** (same number as the web page). When Windows Firewall asks, allow Deskmotive on private networks; that covers both.

## Updates

Deskmotive checks GitHub for a new release when it starts and every six hours. When there is one, it **downloads it in the background**, verifies it against the release's `SHA256SUMS.txt`, and shows a banner on the dashboard:

- **Installed with the installer:** *Install and restart* runs the new installer silently. Windows shows one permission prompt, because Program Files needs administrator rights. Deskmotive restarts when it is done.
- **Portable `.exe` or AppImage:** *Install and restart* swaps the file in place and restarts.
- **Anything else** (tarballs, `go run`): the banner links to the release page.

Nothing is installed until you click, and the restart keeps the pairing code and the shared display, so viewers reconnect by themselves. The check is one HTTPS request to `api.github.com` that sends nothing but `Deskmotive/<version>` as its user agent. `--no-update-check` turns it off entirely.

## How it works

```mermaid
flowchart LR
  subgraph PC["Host PC (Go)"]
    A["Capture<br/>DXGI Desktop Duplication<br/>or X11"] --> B["Diff<br/>64×64 tiles, memcmp,<br/>parallel per band"]
    B --> C["Merge<br/>dirty tiles → strips"]
    C --> D["Encode<br/>PNG for flat UI · JPEG for photos<br/>one goroutine per strip"]
    E["Cursor poller<br/>125 Hz"]
  end
  subgraph Laptop["Laptop (browser)"]
    F["Decode<br/>createImageBitmap,<br/>off the main thread"] --> G["Paint<br/>whole frame at once,<br/>low-latency canvas"]
    H["Cursor overlay"]
  end
  D -- "binary WebSocket frame" --> F
  E -- "7-byte cursor message" --> H
  G -- "ack (frame id + timestamp)" --> A
```

Latency in a screen streamer mostly comes from waiting: in capture, in queues, and in buffers. Deskmotive cuts each wait it can:

- **Capture is event-driven.** On Windows, [DXGI Desktop Duplication](https://learn.microsoft.com/windows/win32/direct3ddxgi/desktop-dup-api) hands over the desktop texture the moment the compositor changes it, with the dirty rectangles attached. Only those rectangles are copied from the GPU, and an idle desktop costs nothing. GDI is the automatic fallback.
- **Only changed pixels move.** Each frame is compared with what the viewer already shows, in 64×64 tiles. A blinking caret costs one tile and a static screen costs zero bytes.
- **Every core encodes.** Dirty tiles merge into strips at most three tiles tall, so a full-screen change splits into enough pieces to keep all cores busy.
- **No bufferbloat.** The viewer acknowledges each frame after painting it, and the host keeps at most two frames in flight. A slow moment on Wi-Fi drops stale frames instead of queueing them, so the screen catches up at once.
- **The cursor skips the queue.** Pointer moves travel as tiny separate messages, so the cursor stays responsive during heavy repaints.
- **Frames paint atomically.** Tiles decode in parallel off the main thread, and a frame is drawn only when all of its tiles are ready. No tearing.

The acks carry the capture timestamp back, so the stats overlay (<kbd>S</kbd>) and the dashboard report real capture-to-screen latency, not a guess.

### Measured

On the development machine (Windows 11, 12 threads, 1920×1080, viewer in Chrome on the same PC):

| Step | Time |
| --- | --- |
| Capture, DXGI (GDI fallback) | ≈1 ms (≈21 ms) |
| Diff of a full 1080p frame | 0.5 ms |
| Encode, typical desktop update | 0.7–2 ms |
| Encode, full 1080p keyframe | ≈9 ms |
| Capture-to-screen latency, end to end | 3–7 ms at 60 fps |

Over a real network, add the round trip between PC and laptop: typically 1–2 ms on Ethernet and 2–8 ms on 5 GHz Wi-Fi. Wire the PC to the router if you can.

## Options

Every flag is optional.

| Flag | Default | Description |
| --- | --- | --- |
| `--port` | `7777` | TCP port for the viewer and dashboard |
| `--display` | first non-primary | Display index to share (see `--list`) |
| `--fps` | `60` | Frame-rate cap, 5–240 |
| `--quality` | `80` | JPEG quality for photographic regions, 10–100 |
| `--codec` | `auto` | `auto` (lossless UI, JPEG photos), `jpeg` (lowest CPU) or `png` (always lossless) |
| `--code` | random | Fixed pairing code instead of a new one each start |
| `--no-auth` | off | Skip pairing. Only on networks you fully trust |
| `--no-browser` | off | Do not open the dashboard on start |
| `--no-mdns` | off | Do not announce `deskmotive.local` |
| `--advertise` | auto | IP or host name to show in the link and QR code, if auto-detection picks the wrong adapter |
| `--mode` | `desktop` | Default stream mode for new viewers: `desktop` or `game` (viewers can switch with <kbd>G</kbd>) |
| `--game-encoder` | `auto` | Game mode encoder: `auto`, `x264`, `amf`, `nvenc`, `qsv`, `mf` |
| `--game-fps` | `120` | Game mode frame rate, 30–240 (also capped by the display's refresh rate) |
| `--game-bitrate` | `30` | Game mode bitrate in Mbit/s, 2–200 |
| `--ffmpeg` | auto | Path to FFmpeg for Game mode |
| `--no-update-check` | off | Never check GitHub for new versions |
| `--no-tls` | off | Serve the network unencrypted (plain HTTP), as before 0.3 |
| `--list` | | List displays and exit |
| `--demo` | | Stream an animated test pattern (no display needed) |
| `--version` | | Print the version |

Viewer shortcuts: <kbd>F</kbd> fullscreen, <kbd>S</kbd> stats overlay, <kbd>G</kbd> Game mode, double-click to toggle fullscreen. Open the viewer with `?selftest` on the display it is watching to measure glass-to-glass latency (results appear in the host's console). Set `DESKMOTIVE_CAPTURE=gdi` to force the Windows GDI capturer.

## Security

- The viewer and dashboard are served on your LAN only. Nothing is sent to the internet.
- A new random **6-digit pairing code** is generated on every start (or set your own with `--code`). After five wrong codes, that address is locked out for a minute.
- The **dashboard** (pairing code, display switch, stop button) only answers requests from the PC itself. Its Host header check blocks DNS rebinding, and state-changing calls need a custom header that other websites cannot send.
- **Everything on the network is encrypted.** The viewer page, the pairing code and Desktop mode frames travel over HTTPS and secure WebSockets (TLS 1.3, AES-GCM). Game mode video uses WebRTC's own encryption (DTLS-SRTP), and its connection is negotiated over that same encrypted WebSocket. On the PC itself the dashboard stays on plain `http://127.0.0.1`, which never leaves the machine. Plain HTTP from another device is redirected to HTTPS and never answered in the clear.
- **Latency cost: none you can measure.** Encryption uses the CPU's hardware AES, so a 200 KB frame costs microseconds; the only extra delay is one round trip when a viewer first connects. In a benchmark on the development PC, frame round trips took 1.2–2.3 ms plain and 1.3–1.7 ms encrypted.
- **The certificate is self-signed.** Deskmotive creates it on first start (ECDSA P-256, stored in your user profile, renewed automatically) and keeps it, so each browser accepts it once. That stops anyone on the network from reading the stream. Someone who can actively intercept your LAN could present a different certificate; the dashboard shows the real fingerprint so you can check. `--no-tls` turns encryption off.

Found a vulnerability? See [SECURITY.md](SECURITY.md).

## Troubleshooting

<details>
<summary><b>The laptop can't open the address</b></summary>

- Both devices must be on the **same network** (same router). Guest Wi-Fi networks usually isolate devices from each other.
- On Windows, allow Deskmotive in **Windows Defender Firewall** for *private* networks, and make sure your network is set to *Private*, not *Public*.
- A **VPN** on the PC (Mullvad, NordVPN, WireGuard…) can block LAN traffic. Enable its "allow local network" option. Deskmotive already ranks VPN adapters last when picking which address to show.
- Try the other addresses listed under the main one on the dashboard.
</details>

<details>
<summary><b>Windows Defender or SmartScreen blocks the download</b></summary>

Deskmotive captures the screen and serves it over the network, which is exactly what remote-access malware does, and the `.exe` is not code-signed yet. That combination can trip antivirus heuristics. Version 0.1.1 removed the behaviour that triggered `Behavior:Win32/DefenseEvasion.A!ml` in 0.1.0. If your antivirus still complains, check the file against `SHA256SUMS.txt` from the release, and please [open an issue](https://github.com/haraknic/Deskmotive/issues) with the detection name. False positives can also be reported to Microsoft at [microsoft.com/wdsi/filesubmission](https://www.microsoft.com/wdsi/filesubmission).
</details>

<details>
<summary><b>Why isn't it 127.0.0.1?</b></summary>

`127.0.0.x` is the *loopback* range: it always means "this same machine", so the laptop can never reach the PC through it. Your router gives the PC a LAN address such as `192.168.1.42`, and that is what the laptop opens. If the laptop resolves mDNS (Linux Mint does, through Avahi), `https://deskmotive.local:7777` works too.
</details>

<details>
<summary><b>I only see a mirror of my main screen</b></summary>

You are sharing the primary display. Add a virtual display (see [Make it a real second monitor](#make-it-a-real-second-monitor)), extend your desktop to it, then click it in the dashboard.
</details>

<details>
<summary><b>The picture has black bars</b></summary>

The virtual display's aspect ratio differs from the laptop screen. Set the virtual display to the laptop's native resolution in Windows display settings.
</details>

<details>
<summary><b>Linux host shows "no active displays found"</b></summary>

The Linux host captures through X11. Log in with an X11 session (the default on Linux Mint Cinnamon). Wayland sessions are not supported yet.
</details>

## Building from source

You need Go (see `go.mod` for the version) and, for the viewer tests, Node.js 20 or newer.

```bash
git clone https://github.com/haraknic/Deskmotive.git
cd Deskmotive
go run ./cmd/deskmotive          # run the host
go run ./cmd/deskmotive --demo   # try it without a real display
go test ./...                    # Go unit and integration tests
npm test                         # viewer protocol tests (no dependencies)
```

`scripts/build-release.sh <version>` produces the exact release artifacts (the `.exe` with icon and version info, the AppImage and tarballs). CI runs it on Ubuntu.

### Project layout

```
cmd/deskmotive/     entry point, flags, console banner
internal/capture/   DXGI + GDI (Windows), X11 (Linux), synthetic test display
internal/encoder/   tile differ, rectangle merging, parallel PNG/JPEG encoder
internal/protocol/  binary wire format (mirrored in web/static/protocol.js)
internal/server/    HTTP + WebSocket server, sessions, pairing, dashboard API,
                    shared per-display capture, Game mode WebRTC sessions
internal/video/     Game mode: NV12 conversion, FFmpeg encoders, latency probes
internal/update/    update check, verified background download, self-install
internal/certs/     self-signed TLS certificate: create, persist, renew
packaging/          Windows installer (NSIS) and Linux AppImage files
internal/netinfo/   LAN address discovery and ranking
internal/discovery/ mDNS announcement (deskmotive.local)
web/static/         viewer and dashboard (plain HTML, CSS and ES modules)
```

## Contributing

Contributions are welcome. Read [CONTRIBUTING.md](CONTRIBUTING.md) first. In short:

- Branch from `main` (`feat/...`, `fix/...`, `docs/...`) and open a pull request. Nothing is pushed to `main` directly.
- PR titles follow [Conventional Commits](https://www.conventionalcommits.org/) (`feat(viewer): …`, `fix: …`), which a check enforces.
- **PR Tests** runs gofmt, vet, the Go tests on Linux (with the race detector) and Windows, the viewer tests, and a full packaging dry run. If it fails, the **PR Gatekeeper** bot labels the pull request `tests-failing`, explains what to do and closes it. Push a fix and reopen to run it again.

## Versioning and releases

Deskmotive follows [Semantic Versioning](https://semver.org/). The current version lives in [`VERSION`](VERSION), and changes are recorded in [`CHANGELOG.md`](CHANGELOG.md).

Every merge to `main` runs the full test suite again and then builds all artifacts. When `VERSION` holds a version that has not been released yet, the build is published as GitHub release `v<VERSION>`, with that version's changelog section as release notes. To cut a release, bump `VERSION` and add a changelog section in the same pull request.

## License

[GPL-3.0](LICENSE). Deskmotive is free software: you can redistribute and modify it under the terms of the GNU General Public License v3.
