package encoder

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"runtime"
	"strings"
	"sync"

	"github.com/haraknic/Deskmotive/internal/capture"
	"github.com/haraknic/Deskmotive/internal/protocol"
)

// Mode selects how rectangles are compressed.
type Mode int

const (
	// ModeAuto sends flat, UI-like regions (text, windows, icons) as lossless
	// PNG so text stays razor sharp, and photographic regions as JPEG.
	ModeAuto Mode = iota
	// ModeJPEG always uses JPEG: least CPU, smallest frames for video.
	ModeJPEG
	// ModePNG is always lossless.
	ModePNG
)

// ParseMode converts a flag value into a Mode.
func ParseMode(s string) (Mode, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "auto":
		return ModeAuto, nil
	case "jpeg", "jpg":
		return ModeJPEG, nil
	case "png", "lossless":
		return ModePNG, nil
	}
	return ModeAuto, fmt.Errorf("unknown codec %q (want auto, jpeg or png)", s)
}

func (m Mode) String() string {
	switch m {
	case ModeJPEG:
		return "jpeg"
	case ModePNG:
		return "png"
	}
	return "auto"
}

// flatThreshold is the share of sampled pixels that must equal their left
// neighbour before a region counts as "flat" UI content.
const flatThreshold = 0.62

// Encoder compresses dirty rectangles. It is safe for use by one goroutine at
// a time; the work inside Encode is spread over all cores.
type Encoder struct {
	Quality int
	Mode    Mode

	png     png.Encoder
	scratch sync.Pool
}

// New creates an encoder.
func New(quality int, mode Mode) *Encoder {
	e := &Encoder{Quality: clamp(quality, 10, 100), Mode: mode}
	e.png = png.Encoder{CompressionLevel: png.BestSpeed, BufferPool: &pngPool{}}
	return e
}

type pngPool struct{ p sync.Pool }

func (p *pngPool) Get() *png.EncoderBuffer {
	if b, ok := p.p.Get().(*png.EncoderBuffer); ok {
		return b
	}
	return nil
}
func (p *pngPool) Put(b *png.EncoderBuffer) { p.p.Put(b) }

// Encode compresses each rectangle of f in parallel. The result order matches
// rects.
func (e *Encoder) Encode(f *capture.Frame, rects []Rect) ([]protocol.Tile, error) {
	tiles := make([]protocol.Tile, len(rects))
	errs := make([]error, len(rects))
	if len(rects) == 1 {
		tiles[0], errs[0] = e.encodeRect(f, rects[0])
		return tiles, errs[0]
	}
	jobs := make(chan int, len(rects))
	for i := range rects {
		jobs <- i
	}
	close(jobs)
	var wg sync.WaitGroup
	for w := 0; w < min(runtime.GOMAXPROCS(0), len(rects)); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				tiles[i], errs[i] = e.encodeRect(f, rects[i])
			}
		}()
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	return tiles, nil
}

func (e *Encoder) encodeRect(f *capture.Frame, r Rect) (protocol.Tile, error) {
	img, release := e.view(f, r)
	defer release()

	codec := protocol.CodecJPEG
	switch e.Mode {
	case ModePNG:
		codec = protocol.CodecPNG
	case ModeAuto:
		if Flatness(img) >= flatThreshold {
			codec = protocol.CodecPNG
		}
	}

	var buf bytes.Buffer
	buf.Grow(r.Area() / 4)
	var err error
	if codec == protocol.CodecPNG {
		err = e.png.Encode(&buf, img)
	} else {
		err = jpeg.Encode(&buf, img, &jpeg.Options{Quality: e.Quality})
	}
	if err != nil {
		return protocol.Tile{}, err
	}
	return protocol.Tile{
		X: uint16(r.X), Y: uint16(r.Y), W: uint16(r.W), H: uint16(r.H),
		Codec: codec,
		Data:  buf.Bytes(),
	}, nil
}

// view returns an opaque RGBA image of r. RGBA frames are wrapped without
// copying; BGRA frames are swizzled into a pooled scratch buffer.
func (e *Encoder) view(f *capture.Frame, r Rect) (*image.RGBA, func()) {
	if !f.BGRA {
		off := r.Y*f.Stride + r.X*4
		return &image.RGBA{
			Pix:    f.Pix[off : off+(r.H-1)*f.Stride+r.W*4],
			Stride: f.Stride,
			Rect:   image.Rect(0, 0, r.W, r.H),
		}, func() {}
	}
	n := r.W * r.H * 4
	var buf []byte
	if p, ok := e.scratch.Get().(*[]byte); ok && cap(*p) >= n {
		buf = (*p)[:n]
	} else {
		buf = make([]byte, n)
	}
	SwizzleBGRA(buf, r.W*4, f.Pix[r.Y*f.Stride+r.X*4:], f.Stride, r.W, r.H)
	img := &image.RGBA{Pix: buf, Stride: r.W * 4, Rect: image.Rect(0, 0, r.W, r.H)}
	return img, func() { e.scratch.Put(&buf) }
}

// SwizzleBGRA copies a w×h block of BGRA pixels into dst as opaque RGBA.
func SwizzleBGRA(dst []byte, dstStride int, src []byte, srcStride, w, h int) {
	for y := 0; y < h; y++ {
		s := src[y*srcStride : y*srcStride+w*4]
		d := dst[y*dstStride : y*dstStride+w*4]
		for i := 0; i < len(s); i += 4 {
			d[i] = s[i+2]
			d[i+1] = s[i+1]
			d[i+2] = s[i]
			d[i+3] = 255
		}
	}
}

// Flatness estimates how "UI-like" an image is: the share of sampled pixels
// identical to their left neighbour. Screenshots of text and windows score
// close to 1, photos and video close to 0.
func Flatness(img *image.RGBA) float64 {
	w, h := img.Rect.Dx(), img.Rect.Dy()
	if w < 2 || h < 1 {
		return 1
	}
	step := 1
	if h > 16 {
		step = 3
	}
	same, total := 0, 0
	for y := 0; y < h; y += step {
		row := img.Pix[y*img.Stride : y*img.Stride+w*4]
		for i := 4; i < len(row); i += 4 {
			if row[i] == row[i-4] && row[i+1] == row[i-3] && row[i+2] == row[i-2] {
				same++
			}
			total++
		}
	}
	return float64(same) / float64(total)
}

func clamp(v, lo, hi int) int {
	return max(lo, min(v, hi))
}
