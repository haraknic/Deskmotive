//go:build linux

package capture

import (
	"errors"
	"sync"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xproto"
	"github.com/kbinani/screenshot"
)

// Displays lists the active monitors (X11; Wayland sessions need XWayland
// or an X11 login).
func Displays() ([]Display, error) {
	n := screenshot.NumActiveDisplays()
	if n == 0 {
		return nil, errors.New("no active displays found (is DISPLAY set and is this an X11 session?)")
	}
	out := make([]Display, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, NewDisplay(i, screenshot.GetDisplayBounds(i)))
	}
	return out, nil
}

type x11Capturer struct {
	disp  Display
	frame Frame
}

func openBackend(d Display) (Capturer, error) {
	return &x11Capturer{disp: d}, nil
}

func (c *x11Capturer) Capture() (*Frame, error) {
	img, err := screenshot.CaptureRect(c.disp.Bounds)
	if err != nil {
		return nil, err
	}
	c.frame = Frame{
		Width:  img.Rect.Dx(),
		Height: img.Rect.Dy(),
		Stride: img.Stride,
		Pix:    img.Pix,
	}
	return &c.frame, nil
}

func (c *x11Capturer) Display() Display { return c.disp }
func (c *x11Capturer) Close() error     { return nil }

var (
	xMu   sync.Mutex
	xConn *xgb.Conn
)

// CursorPosition reports the pointer in desktop coordinates.
func CursorPosition() (Cursor, error) {
	xMu.Lock()
	defer xMu.Unlock()
	if xConn == nil {
		c, err := xgb.NewConn()
		if err != nil {
			return Cursor{}, err
		}
		xConn = c
	}
	root := xproto.Setup(xConn).DefaultScreen(xConn).Root
	reply, err := xproto.QueryPointer(xConn, root).Reply()
	if err != nil {
		xConn.Close()
		xConn = nil
		return Cursor{}, err
	}
	return Cursor{X: int(reply.RootX), Y: int(reply.RootY), Visible: true}, nil
}
