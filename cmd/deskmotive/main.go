// Command deskmotive turns any device with a browser into a low-latency
// second monitor for this computer, over your local network.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"log"
	"math"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	qrcode "github.com/skip2/go-qrcode"

	"github.com/haraknic/Deskmotive/internal/capture"
	"github.com/haraknic/Deskmotive/internal/certs"
	"github.com/haraknic/Deskmotive/internal/discovery"
	"github.com/haraknic/Deskmotive/internal/encoder"
	"github.com/haraknic/Deskmotive/internal/netinfo"
	"github.com/haraknic/Deskmotive/internal/server"
	"github.com/haraknic/Deskmotive/internal/update"
)

// version is stamped at build time: -ldflags "-X main.version=1.2.3".
var version = "dev"

type options struct {
	port      int
	display   int
	fps       int
	quality   int
	codec     string
	code      string
	noAuth    bool
	noBrowser bool
	noMDNS    bool
	noUpdate  bool
	noTLS     bool
	demo      bool
	advertise string
	mode      string
	ffmpeg    string
	gameFPS   int
	gameMbps  int
	gameEnc   string
	list      bool
	showVer   bool
}

func parseFlags(args []string) (options, error) {
	var o options
	fs := flag.NewFlagSet("deskmotive", flag.ContinueOnError)
	fs.IntVar(&o.port, "port", 7777, "TCP port to listen on")
	fs.IntVar(&o.display, "display", -1, "display index to share (default: first non-primary display)")
	fs.IntVar(&o.fps, "fps", 60, "maximum frames per second (5-240)")
	fs.IntVar(&o.quality, "quality", 80, "JPEG quality for photographic regions (10-100)")
	fs.StringVar(&o.codec, "codec", "auto", "tile codec: auto (lossless text, JPEG photos), jpeg or png")
	fs.StringVar(&o.code, "code", "", "fixed pairing code (default: random 6 digits each start)")
	fs.BoolVar(&o.noAuth, "no-auth", false, "do not require a pairing code (trusted networks only)")
	fs.BoolVar(&o.noBrowser, "no-browser", false, "do not open the host dashboard on start")
	fs.BoolVar(&o.noMDNS, "no-mdns", false, "do not announce deskmotive.local on the network")
	fs.BoolVar(&o.noUpdate, "no-update-check", false, "never check GitHub for new versions")
	fs.BoolVar(&o.noTLS, "no-tls", false, "serve the network unencrypted (plain HTTP), as before 0.3")
	fs.BoolVar(&o.demo, "demo", false, "stream an animated test pattern instead of a real display")
	fs.StringVar(&o.advertise, "advertise", "", "address to show in the link and QR code (default: auto-detected LAN IP)")
	fs.StringVar(&o.mode, "mode", "desktop", "default stream mode: desktop (crisp text, tiles) or game (GPU video, lowest latency)")
	fs.StringVar(&o.ffmpeg, "ffmpeg", "", "path to ffmpeg for Game mode (default: next to deskmotive, then PATH)")
	fs.IntVar(&o.gameFPS, "game-fps", 120, "Game mode frame rate (30-240; capped by the display's refresh rate)")
	fs.IntVar(&o.gameMbps, "game-bitrate", 30, "Game mode bitrate in Mbit/s (2-200)")
	fs.StringVar(&o.gameEnc, "game-encoder", "auto", "Game mode encoder: auto, x264 (lowest latency, uses CPU), amf, nvenc, qsv, mf")
	fs.BoolVar(&o.list, "list", false, "list displays and exit")
	fs.BoolVar(&o.showVer, "version", false, "print the version and exit")
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "Deskmotive %s: use any device with a browser as a second monitor.\n\nUsage:\n  deskmotive [flags]\n\nFlags:\n", version)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	if o.port < 1 || o.port > 65535 {
		return o, fmt.Errorf("--port must be between 1 and 65535")
	}
	if o.fps < 5 || o.fps > 240 {
		return o, fmt.Errorf("--fps must be between 5 and 240")
	}
	if o.quality < 10 || o.quality > 100 {
		return o, fmt.Errorf("--quality must be between 10 and 100")
	}
	if o.code != "" && (strings.Trim(o.code, "0123456789") != "" || len(o.code) < 4 || len(o.code) > 12) {
		return o, fmt.Errorf("--code must be 4 to 12 digits")
	}
	if o.mode != "desktop" && o.mode != "game" {
		return o, fmt.Errorf("--mode must be desktop or game")
	}
	switch o.gameEnc {
	case "auto", "x264", "amf", "nvenc", "qsv", "mf", "vaapi":
	default:
		return o, fmt.Errorf("--game-encoder must be auto, x264, amf, nvenc, qsv, mf or vaapi")
	}
	if o.gameFPS < 30 || o.gameFPS > 240 {
		return o, fmt.Errorf("--game-fps must be between 30 and 240")
	}
	if o.gameMbps < 2 || o.gameMbps > 200 {
		return o, fmt.Errorf("--game-bitrate must be between 2 and 200 (Mbit/s)")
	}
	if strings.ContainsAny(o.advertise, "/: ") {
		return o, fmt.Errorf("--advertise takes a bare IP or host name, without scheme or port")
	}
	return o, nil
}

// defaultDisplay picks the display most likely meant to be the "second
// monitor": the first one that is not the primary.
func defaultDisplay(ds []capture.Display) int {
	for _, d := range ds {
		if !d.Primary {
			return d.Index
		}
	}
	return 0
}

func main() {
	o, err := parseFlags(os.Args[1:])
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "deskmotive:", err)
		os.Exit(2)
	}
	if o.showVer {
		fmt.Println("deskmotive", version)
		return
	}
	if err := run(o); err != nil {
		fmt.Fprintln(os.Stderr, "deskmotive:", err)
		os.Exit(1)
	}
}

func run(o options) error {
	mode, err := encoder.ParseMode(o.codec)
	if err != nil {
		return err
	}
	cfg := server.Config{
		Port:    o.port,
		FPS:     o.fps,
		Quality: o.quality,
		Mode:    mode,
		Code:    o.code,
		NoAuth:  o.noAuth,
		Version: version,

		Advertise: o.advertise,

		DefaultMode:     o.mode,
		FFmpeg:          o.ffmpeg,
		GameFPS:         o.gameFPS,
		GameBitrateKbps: o.gameMbps * 1000,
		GameEncoder:     o.gameEnc,
	}
	if o.demo {
		useDemo(&cfg)
	}
	displays := capture.Displays
	if cfg.Displays != nil {
		displays = cfg.Displays
	}
	ds, err := displays()
	if err != nil {
		return fmt.Errorf("cannot list displays: %w (try --demo to test without a display)", err)
	}
	if o.list {
		for _, d := range ds {
			fmt.Println(d)
		}
		return nil
	}
	// After an update restart, carry on where the old version left off:
	// same pairing code and display, so viewers reconnect by themselves.
	cacheDir := update.CacheDir()
	update.CleanupOld()
	resume, resumed := update.LoadResume(cacheDir, 5*time.Minute)
	if resumed {
		if cfg.Code == "" {
			cfg.Code = resume.Code
		}
		if o.display < 0 && resume.Display < len(ds) {
			o.display = resume.Display
		}
		if o.mode == "desktop" && resume.Mode == "game" {
			cfg.DefaultMode = "game"
		}
		o.noBrowser = true // the dashboard tab reloads itself
	}

	cfg.Display = o.display
	if cfg.Display < 0 {
		cfg.Display = defaultDisplay(ds)
	}
	if cfg.Display >= len(ds) {
		return fmt.Errorf("display %d does not exist; run with --list to see them", cfg.Display)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	cfg.OnQuit = stop

	var srv *server.Server
	var relaunchMu sync.Mutex
	var relaunch func() error
	if !o.noUpdate && !o.demo {
		upd := update.New(update.Config{Current: version, Dir: filepath.Join(cacheDir, "updates"), Logf: log.Printf})
		go upd.Run(ctx)
		cfg.Updater = upd
		cfg.OnUpdate = func() error {
			r, err := upd.Apply()
			if err != nil {
				return err
			}
			update.SaveResume(cacheDir, update.Resume{Code: srv.Pairing().Code(), Display: srv.Display(), Mode: cfg.DefaultMode})
			relaunchMu.Lock()
			relaunch = r
			relaunchMu.Unlock()
			go func() {
				time.Sleep(300 * time.Millisecond) // let the dashboard get its reply
				stop()
			}()
			return nil
		}
	}

	// Encrypt everything that crosses the network (TLS 1.3, hardware AES:
	// microseconds per frame). The certificate is self-signed and reused,
	// so each browser accepts it once.
	var tlsCfg *tls.Config
	if !o.noTLS {
		cert, created, err := certs.LoadOrCreate(certs.Dir(), certHosts(o.advertise), time.Now())
		if err != nil {
			return fmt.Errorf("creating the TLS certificate: %w (run with --no-tls to skip encryption)", err)
		}
		if created {
			log.Printf("created a new TLS certificate (fingerprint %s)", cert.Fingerprint)
		}
		tlsCfg = server.TLSConfig(cert.TLS)
		cfg.TLS, cfg.CertFingerprint = true, cert.Fingerprint
	}

	srv = server.New(cfg)
	raw, err := listenRetry(fmt.Sprintf(":%d", o.port), resumed)
	if err != nil {
		return fmt.Errorf("cannot listen on port %d: %w (is Deskmotive already running? try --port)", o.port, err)
	}
	ln := server.NewMixedListener(raw, tlsCfg)
	httpSrv := &http.Server{Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}

	var ann *discovery.Announcer
	if !o.noMDNS {
		var ips []net.IP
		for _, a := range netinfo.LANAddrs() {
			ips = append(ips, net.IP(a.IP.AsSlice()))
		}
		if a, err := discovery.Announce(o.port, ips, version); err == nil {
			ann = a
		}
	}
	defer ann.Close()

	printBanner(srv, ds, ann != nil)

	if !o.noBrowser {
		go func() {
			time.Sleep(300 * time.Millisecond)
			openBrowser(fmt.Sprintf("http://127.0.0.1:%d/host", o.port))
		}()
	}

	errc := make(chan error, 1)
	go func() { errc <- httpSrv.Serve(ln) }()
	select {
	case <-ctx.Done():
		fmt.Println("\nShutting down…")
		sctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		httpSrv.Shutdown(sctx)
		srv.Close()
		ln.Close()
		relaunchMu.Lock()
		r := relaunch
		relaunchMu.Unlock()
		if r != nil {
			fmt.Println("Starting the new version…")
			return r()
		}
		return nil
	case err := <-errc:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

// certHosts are the names the certificate must cover: loopback, the mDNS
// name, every LAN address and the --advertise host.
func certHosts(advertise string) []string {
	hosts := []string{"localhost", "127.0.0.1", "::1", discovery.Hostname + ".local"}
	for _, a := range netinfo.LANAddrs() {
		hosts = append(hosts, a.IP.String())
	}
	if advertise != "" {
		hosts = append(hosts, advertise)
	}
	return hosts
}

// listenRetry binds the port; right after an update restart the previous
// version may still be releasing it, so keep trying for a few seconds.
func listenRetry(addr string, patient bool) (net.Listener, error) {
	deadline := time.Now().Add(8 * time.Second)
	for {
		ln, err := net.Listen("tcp", addr)
		if err == nil || !patient || time.Now().After(deadline) {
			return ln, err
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// useDemo swaps in two synthetic displays (a 1080p "main monitor" and a
// laptop-sized "virtual display" to its right) and an orbiting cursor.
func useDemo(cfg *server.Config) {
	demo := []capture.Display{
		{Index: 0, Width: 1920, Height: 1080, Primary: true},
		{Index: 1, X: 1920, Y: 156, Width: 1366, Height: 768},
	}
	cfg.Displays = func() ([]capture.Display, error) { return demo, nil }
	cfg.Open = func(i int) (capture.Capturer, error) {
		if i < 0 || i >= len(demo) {
			return nil, fmt.Errorf("display %d does not exist", i)
		}
		return capture.NewSynthetic(demo[i].Width, demo[i].Height), nil
	}
	start := time.Now()
	cfg.Cursor = func() (capture.Cursor, error) {
		t := time.Since(start).Seconds()
		d := demo[1]
		return capture.Cursor{
			X:       d.X + d.Width/2 + int(380*math.Cos(t)),
			Y:       d.Y + d.Height/2 + int(220*math.Sin(t*1.3)),
			Visible: true,
		}, nil
	}
}

const (
	bold   = "\x1b[1m"
	dim    = "\x1b[2m"
	orange = "\x1b[38;5;209m"
	green  = "\x1b[38;5;78m"
	reset  = "\x1b[0m"
)

func printBanner(srv *server.Server, ds []capture.Display, mdns bool) {
	enableANSI()
	cfg := srv.Config()
	fmt.Printf("\n  %s%s▌ Deskmotive%s %s%s%s\n", bold, orange, reset, dim, version, reset)
	fmt.Printf("  %sYour second monitor, over the local network.%s\n\n", dim, reset)

	fmt.Printf("  %sDisplays%s\n", bold, reset)
	for _, d := range ds {
		mark := "  "
		if d.Index == cfg.Display {
			mark = green + "▶ " + reset
		}
		fmt.Printf("   %s%s\n", mark, d)
	}
	fmt.Println()

	if srv.GameAvailable() {
		fmt.Printf("  %sGame mode%s  %sready%s %s(press G in the viewer for GPU video over WebRTC)%s\n\n", bold, reset, green, reset, dim, reset)
	} else {
		fmt.Printf("  %sGame mode%s  %sunavailable: install FFmpeg (winget install Gyan.FFmpeg) or pass --ffmpeg%s\n\n", bold, reset, dim, reset)
	}

	urls := srv.URLs()
	fmt.Printf("  %sOpen on your laptop%s\n", bold, reset)
	if len(urls) == 0 {
		fmt.Printf("   No LAN address found. Connect to Wi-Fi or Ethernet.\n")
	}
	for i, u := range urls {
		if i == 0 {
			fmt.Printf("   %s%s%s\n", orange+bold, u, reset)
		} else {
			fmt.Printf("   %s%s%s\n", dim, u, reset)
		}
	}
	if mdns {
		scheme := "http"
		if cfg.TLS {
			scheme = "https"
		}
		fmt.Printf("   %s%s://%s.local:%d/%s\n", dim, scheme, discovery.Hostname, cfg.Port, reset)
	}
	if cfg.TLS {
		fmt.Printf("\n  %sEncrypted%s  %sTLS, self-signed: the first visit shows a certificate warning. Its SHA-256\n             fingerprint should start with %s%s\n", bold, reset, dim, cfg.CertFingerprint[:23], reset)
	} else {
		fmt.Printf("\n  %sNot encrypted (--no-tls): anyone on this network can watch the stream.%s\n", dim, reset)
	}
	if srv.Pairing().Required() {
		fmt.Printf("\n  %sPairing code%s  %s%s%s\n", bold, reset, orange+bold, spaced(srv.Pairing().Code()), reset)
	} else {
		fmt.Printf("\n  %sPairing disabled (--no-auth).%s\n", dim, reset)
	}
	if len(urls) > 0 {
		if q, err := qrcode.New(srv.ShareURL(urls[0]), qrcode.Low); err == nil {
			fmt.Printf("\n  %sOr scan to connect:%s\n", dim, reset)
			for _, line := range strings.Split(strings.TrimRight(q.ToSmallString(false), "\n"), "\n") {
				fmt.Println("   " + line)
			}
		}
	}
	fmt.Printf("\n  %sDashboard: http://127.0.0.1:%d/host  ·  Ctrl+C to stop%s\n\n", dim, cfg.Port, reset)
}

func spaced(code string) string {
	if len(code) == 6 {
		return code[:3] + " " + code[3:]
	}
	return code
}
