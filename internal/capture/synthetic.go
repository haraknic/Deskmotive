package capture

import "sync"

// Synthetic is a deterministic in-memory capturer. It powers the unit tests
// and the --demo mode, which lets you try the viewer on a machine with no
// display server (CI runners, headless boxes).
//
// The scene looks like a tiny desktop: a gradient wallpaper, two "windows"
// with lines of "text", and an orange square sweeping between them, so only
// a handful of tiles change from one frame to the next.
type Synthetic struct {
	mu    sync.Mutex
	disp  Display
	frame *Frame
	tick  int
}

const syntheticSquare = 48

// NewSynthetic creates a synthetic display of the given size.
func NewSynthetic(w, h int) *Synthetic {
	s := &Synthetic{
		disp:  Display{Index: 0, Width: w, Height: h, Primary: true},
		frame: NewFrame(w, h),
	}
	s.paintScene(0, 0, w, h)
	return s
}

type rect struct{ x0, y0, x1, y1 int }

func (r rect) has(x, y int) bool { return x >= r.x0 && x < r.x1 && y >= r.y0 && y < r.y1 }

// windows returns the two fake application windows, scaled to the display.
func (s *Synthetic) windows() [2]rect {
	w, h := s.frame.Width, s.frame.Height
	return [2]rect{
		{w * 6 / 100, h * 8 / 100, w * 46 / 100, h * 44 / 100},
		{w * 52 / 100, h * 57 / 100, w * 94 / 100, h * 92 / 100},
	}
}

// sceneAt is the static scene (everything except the moving square).
func (s *Synthetic) sceneAt(x, y int, wins [2]rect) (r, g, b byte) {
	w, h := max(s.frame.Width, 1), max(s.frame.Height, 1)
	for _, win := range wins {
		if !win.has(x, y) {
			continue
		}
		lx, ly := x-win.x0, y-win.y0
		switch {
		case ly < 26: // title bar
			if lx < 10+26*3 && lx > 10 && (lx-10)%26 < 12 && ly > 7 && ly < 19 {
				return 255, 122, 69 // window buttons
			}
			return 40, 46, 62
		case ly > 40 && (ly-40)%22 < 9: // a line of "text"
			line := (ly - 40) / 22
			length := (win.x1 - win.x0) * (45 + (line*37)%45) / 100
			if lx > 16 && lx < 16+length {
				return 104, 114, 140
			}
		}
		return 24, 28, 39
	}
	fx := x * 255 / w
	fy := y * 255 / h
	return byte(14 + fy*28/255 + fx*8/255), byte(16 + fx*16/255), byte(30 + (255-fy)*30/255)
}

func (s *Synthetic) paintScene(x0, y0, x1, y1 int) {
	f := s.frame
	wins := s.windows()
	for y := max(y0, 0); y < min(y1, f.Height); y++ {
		for x := max(x0, 0); x < min(x1, f.Width); x++ {
			r, g, b := s.sceneAt(x, y, wins)
			i := y*f.Stride + x*4
			f.Pix[i], f.Pix[i+1], f.Pix[i+2], f.Pix[i+3] = r, g, b, 255
		}
	}
}

// Capture advances the animation by one step.
func (s *Synthetic) Capture() (*Frame, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tick++
	f := s.frame
	span := max(f.Width-syntheticSquare, 1)
	y := f.Height/2 - syntheticSquare/2
	prevX := (s.tick - 1) * 7 % span
	x := s.tick * 7 % span
	s.paintScene(prevX, y, prevX+syntheticSquare, y+syntheticSquare)
	s.fill(x, y, syntheticSquare, syntheticSquare, 255, 122, 69)
	return f, nil
}

// Fill paints a solid rectangle (exported for tests).
func (s *Synthetic) Fill(x, y, w, h int, r, g, b byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fill(x, y, w, h, r, g, b)
}

func (s *Synthetic) fill(x0, y0, w, h int, r, g, b byte) {
	f := s.frame
	for y := max(y0, 0); y < min(y0+h, f.Height); y++ {
		for x := max(x0, 0); x < min(x0+w, f.Width); x++ {
			i := y*f.Stride + x*4
			f.Pix[i], f.Pix[i+1], f.Pix[i+2], f.Pix[i+3] = r, g, b, 255
		}
	}
}

// Display returns the synthetic display description.
func (s *Synthetic) Display() Display { return s.disp }

// Close is a no-op.
func (s *Synthetic) Close() error { return nil }
