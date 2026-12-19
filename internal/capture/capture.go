// Package capture grabs pixels from a physical or virtual display.
//
// Every platform backend fills a reusable Frame so the hot path does not
// allocate a fresh multi-megabyte buffer for every captured frame.
package capture

import (
	"errors"
	"fmt"
	"image"
)

// ErrUnsupported is returned on platforms without a capture backend.
var ErrUnsupported = errors.New("screen capture is not supported on this platform")

// ErrNoChange is returned by capturers that know nothing changed since the
// previous frame (DXGI). Callers should simply try again.
var ErrNoChange = errors.New("no new frame")

// ErrAccessLost means the capture session was invalidated (mode switch, UAC
// prompt, full-screen app) and must be recreated.
var ErrAccessLost = errors.New("capture access lost")

// Display describes one monitor attached to the desktop.
type Display struct {
	Index   int             `json:"index"`
	Bounds  image.Rectangle `json:"-"`
	X       int             `json:"x"`
	Y       int             `json:"y"`
	Width   int             `json:"width"`
	Height  int             `json:"height"`
	Primary bool            `json:"primary"`
}

func (d Display) String() string {
	p := ""
	if d.Primary {
		p = " (primary)"
	}
	return fmt.Sprintf("#%d  %dx%d at %d,%d%s", d.Index, d.Width, d.Height, d.X, d.Y, p)
}

// NewDisplay builds a Display from desktop-space bounds.
func NewDisplay(index int, b image.Rectangle) Display {
	return Display{
		Index:   index,
		Bounds:  b,
		X:       b.Min.X,
		Y:       b.Min.Y,
		Width:   b.Dx(),
		Height:  b.Dy(),
		Primary: b.Min.X == 0 && b.Min.Y == 0,
	}
}

// Frame is a packed 32-bit image. When BGRA is true the byte order of each
// pixel is B,G,R,A (the native Windows layout), otherwise R,G,B,A.
type Frame struct {
	Width  int
	Height int
	Stride int
	Pix    []byte
	BGRA   bool
}

// NewFrame allocates an RGBA frame of the given size.
func NewFrame(w, h int) *Frame {
	return &Frame{Width: w, Height: h, Stride: w * 4, Pix: make([]byte, w*h*4)}
}

// CursorShape is a coarse classification of the system pointer, enough for
// the viewer to draw a matching overlay without shipping cursor bitmaps.
type CursorShape uint8

const (
	CursorArrow CursorShape = iota
	CursorText
	CursorHand
	CursorWait
	CursorResizeEW
	CursorResizeNS
	CursorResizeNWSE
	CursorResizeNESW
	CursorMove
	CursorCrosshair
	CursorNotAllowed
)

// Cursor is the pointer position in desktop coordinates.
type Cursor struct {
	X, Y    int
	Shape   CursorShape
	Visible bool
}

// Capturer grabs frames from a single display.
type Capturer interface {
	// Capture fills and returns a frame. The returned frame is owned by the
	// capturer and is only valid until the next call.
	Capture() (*Frame, error)
	Display() Display
	Close() error
}

// Open returns a capturer for the display with the given index.
func Open(index int) (Capturer, error) {
	ds, err := Displays()
	if err != nil {
		return nil, err
	}
	if index < 0 || index >= len(ds) {
		return nil, fmt.Errorf("display %d does not exist (found %d)", index, len(ds))
	}
	return openBackend(ds[index])
}

// Backend names the capture implementation in use, when a capturer exposes it.
func Backend(c Capturer) string {
	if b, ok := c.(interface{ Backend() string }); ok {
		return b.Backend()
	}
	switch c.(type) {
	case *Synthetic:
		return "synthetic"
	}
	return "default"
}
