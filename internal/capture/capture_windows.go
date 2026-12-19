//go:build windows

package capture

import (
	"errors"
	"fmt"
	"image"
	"os"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32 = windows.NewLazySystemDLL("user32.dll")
	gdi32  = windows.NewLazySystemDLL("gdi32.dll")

	procEnumDisplayMonitors           = user32.NewProc("EnumDisplayMonitors")
	procGetMonitorInfoW               = user32.NewProc("GetMonitorInfoW")
	procGetDC                         = user32.NewProc("GetDC")
	procReleaseDC                     = user32.NewProc("ReleaseDC")
	procGetCursorInfo                 = user32.NewProc("GetCursorInfo")
	procLoadCursorW                   = user32.NewProc("LoadCursorW")
	procSetProcessDpiAwarenessContext = user32.NewProc("SetProcessDpiAwarenessContext")
	procSetProcessDPIAware            = user32.NewProc("SetProcessDPIAware")
	procCreateCompatibleDC            = gdi32.NewProc("CreateCompatibleDC")
	procCreateDIBSection              = gdi32.NewProc("CreateDIBSection")
	procSelectObject                  = gdi32.NewProc("SelectObject")
	procBitBlt                        = gdi32.NewProc("BitBlt")
	procDeleteObject                  = gdi32.NewProc("DeleteObject")
	procDeleteDC                      = gdi32.NewProc("DeleteDC")
	procGdiFlush                      = gdi32.NewProc("GdiFlush")
)

const (
	srcCopy       = 0x00CC0020
	cursorShowing = 0x00000001
)

type bitmapInfoHeader struct {
	Size          uint32
	Width         int32
	Height        int32
	Planes        uint16
	BitCount      uint16
	Compression   uint32
	SizeImage     uint32
	XPelsPerMeter int32
	YPelsPerMeter int32
	ClrUsed       uint32
	ClrImportant  uint32
}

type bitmapInfo struct {
	Header bitmapInfoHeader
	Colors [1]uint32
}

type point struct{ X, Y int32 }

type cursorInfo struct {
	Size   uint32
	Flags  uint32
	Cursor uintptr
	Pos    point
}

func init() {
	// Without DPI awareness Windows hands us scaled (blurry, wrong-sized)
	// coordinates on high-DPI monitors. Per-monitor v2 is the modern mode.
	if procSetProcessDpiAwarenessContext.Find() == nil {
		const perMonitorAwareV2 = ^uintptr(3) // DPI_AWARENESS_CONTEXT(-4)
		if r, _, _ := procSetProcessDpiAwarenessContext.Call(perMonitorAwareV2); r != 0 {
			return
		}
	}
	if procSetProcessDPIAware.Find() == nil {
		procSetProcessDPIAware.Call()
	}
}

type rect32 struct{ Left, Top, Right, Bottom int32 }

type monitorInfo struct {
	Size    uint32
	Monitor rect32
	Work    rect32
	Flags   uint32
}

const monitorInfoPrimary = 0x1

var (
	// Windows never frees callbacks made by syscall.NewCallback, so there is
	// exactly one, and enumeration results go through a guarded slice.
	enumMu       sync.Mutex
	enumResult   []Display
	enumCallback = syscall.NewCallback(func(hmon, hdc, rc, lparam uintptr) uintptr {
		mi := monitorInfo{}
		mi.Size = uint32(unsafe.Sizeof(mi))
		if r, _, _ := procGetMonitorInfoW.Call(hmon, uintptr(unsafe.Pointer(&mi))); r == 0 {
			return 1 // skip this monitor, keep enumerating
		}
		m := mi.Monitor
		d := NewDisplay(len(enumResult), image.Rect(int(m.Left), int(m.Top), int(m.Right), int(m.Bottom)))
		d.Primary = mi.Flags&monitorInfoPrimary != 0
		enumResult = append(enumResult, d)
		return 1
	})
)

// Displays lists the active monitors in desktop coordinates.
func Displays() ([]Display, error) {
	enumMu.Lock()
	defer enumMu.Unlock()
	enumResult = nil
	if r, _, err := procEnumDisplayMonitors.Call(0, 0, enumCallback, 0); r == 0 {
		return nil, fmt.Errorf("EnumDisplayMonitors failed: %v", err)
	}
	if len(enumResult) == 0 {
		return nil, errors.New("no active displays found")
	}
	out := make([]Display, len(enumResult))
	copy(out, enumResult)
	return out, nil
}

// gdiCapturer blits the display into a persistent top-down DIB section, so
// the captured pixels are written straight into memory we hand out as the
// frame. Zero allocations and zero copies per frame.
type gdiCapturer struct {
	disp   Display
	mu     sync.Mutex
	screen uintptr
	mem    uintptr
	bitmap uintptr
	old    uintptr
	frame  Frame
}

// openBackend prefers DXGI Desktop Duplication and falls back to GDI. Set
// DESKMOTIVE_CAPTURE=gdi to force the fallback.
func openBackend(d Display) (Capturer, error) {
	a := &autoCapturer{disp: d, forceGDI: strings.EqualFold(os.Getenv("DESKMOTIVE_CAPTURE"), "gdi")}
	if err := a.reopen(); err != nil {
		return nil, err
	}
	return a, nil
}

// autoCapturer owns whichever backend currently works and transparently
// rebuilds DXGI sessions after the OS revokes them.
type autoCapturer struct {
	disp     Display
	forceGDI bool
	cur      Capturer
	backend  string
}

func (a *autoCapturer) reopen() error {
	if a.cur != nil {
		a.cur.Close()
		a.cur = nil
	}
	if !a.forceGDI {
		if c, err := openDXGI(a.disp); err == nil {
			a.cur, a.backend = c, "dxgi"
			return nil
		}
	}
	c, err := openGDI(a.disp)
	if err != nil {
		return err
	}
	a.cur, a.backend = c, "gdi"
	return nil
}

func (a *autoCapturer) Capture() (*Frame, error) {
	if a.cur == nil {
		if err := a.reopen(); err != nil {
			return nil, err
		}
	}
	f, err := a.cur.Capture()
	if errors.Is(err, ErrAccessLost) {
		if err := a.reopen(); err != nil {
			return nil, err
		}
		return nil, ErrNoChange
	}
	return f, err
}

func (a *autoCapturer) Display() Display { return a.disp }
func (a *autoCapturer) Backend() string  { return a.backend }

func (a *autoCapturer) Close() error {
	if a.cur != nil {
		err := a.cur.Close()
		a.cur = nil
		return err
	}
	return nil
}

func openGDI(d Display) (Capturer, error) {
	c := &gdiCapturer{disp: d}
	if err := c.init(); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

func (c *gdiCapturer) init() error {
	w, h := c.disp.Width, c.disp.Height
	if w <= 0 || h <= 0 {
		return fmt.Errorf("display %d has an empty size", c.disp.Index)
	}
	screen, _, _ := procGetDC.Call(0)
	if screen == 0 {
		return errors.New("GetDC failed")
	}
	c.screen = screen
	mem, _, _ := procCreateCompatibleDC.Call(screen)
	if mem == 0 {
		return errors.New("CreateCompatibleDC failed")
	}
	c.mem = mem

	bi := bitmapInfo{Header: bitmapInfoHeader{
		Width:    int32(w),
		Height:   -int32(h), // negative height = top-down rows
		Planes:   1,
		BitCount: 32,
	}}
	bi.Header.Size = uint32(unsafe.Sizeof(bi.Header))
	var bits unsafe.Pointer
	bmp, _, _ := procCreateDIBSection.Call(mem, uintptr(unsafe.Pointer(&bi)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bmp == 0 || bits == nil {
		return errors.New("CreateDIBSection failed")
	}
	c.bitmap = bmp
	c.old, _, _ = procSelectObject.Call(mem, bmp)

	c.frame = Frame{
		Width:  w,
		Height: h,
		Stride: w * 4,
		Pix:    unsafe.Slice((*byte)(bits), w*h*4),
		BGRA:   true,
	}
	return nil
}

func (c *gdiCapturer) Capture() (*Frame, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.mem == 0 {
		return nil, errors.New("capturer is closed")
	}
	r, _, err := procBitBlt.Call(c.mem, 0, 0, uintptr(c.disp.Width), uintptr(c.disp.Height),
		c.screen, uintptr(c.disp.X), uintptr(c.disp.Y), srcCopy)
	if r == 0 {
		return nil, fmt.Errorf("BitBlt failed: %v", err)
	}
	procGdiFlush.Call()
	return &c.frame, nil
}

func (c *gdiCapturer) Display() Display { return c.disp }

func (c *gdiCapturer) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.mem != 0 && c.old != 0 {
		procSelectObject.Call(c.mem, c.old)
	}
	if c.bitmap != 0 {
		procDeleteObject.Call(c.bitmap)
		c.bitmap = 0
	}
	if c.mem != 0 {
		procDeleteDC.Call(c.mem)
		c.mem = 0
	}
	if c.screen != 0 {
		procReleaseDC.Call(0, c.screen)
		c.screen = 0
	}
	c.frame.Pix = nil
	return nil
}

var (
	cursorOnce   sync.Once
	cursorShapes map[uintptr]CursorShape
)

func loadCursorShapes() {
	ids := map[uintptr]CursorShape{
		32512: CursorArrow,
		32513: CursorText,
		32514: CursorWait,
		32515: CursorCrosshair,
		32642: CursorResizeNWSE,
		32643: CursorResizeNESW,
		32644: CursorResizeEW,
		32645: CursorResizeNS,
		32646: CursorMove,
		32648: CursorNotAllowed,
		32649: CursorHand,
		32650: CursorWait, // IDC_APPSTARTING
	}
	cursorShapes = make(map[uintptr]CursorShape, len(ids))
	for id, shape := range ids {
		// System cursors are shared handles, so the handle returned by
		// GetCursorInfo matches the one from LoadCursor.
		if h, _, _ := procLoadCursorW.Call(0, id); h != 0 {
			cursorShapes[h] = shape
		}
	}
}

// CursorPosition reports the pointer in desktop coordinates.
func CursorPosition() (Cursor, error) {
	cursorOnce.Do(loadCursorShapes)
	ci := cursorInfo{}
	ci.Size = uint32(unsafe.Sizeof(ci))
	if r, _, err := procGetCursorInfo.Call(uintptr(unsafe.Pointer(&ci))); r == 0 {
		return Cursor{}, fmt.Errorf("GetCursorInfo failed: %v", err)
	}
	return Cursor{
		X:       int(ci.Pos.X),
		Y:       int(ci.Pos.Y),
		Shape:   cursorShapes[ci.Cursor],
		Visible: ci.Flags&cursorShowing != 0,
	}, nil
}
