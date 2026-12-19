// Package encoder turns captured frames into the smallest set of changed,
// compressed rectangles.
//
// The pipeline is: split the screen into a tile grid, compare every tile with
// what the viewer already has (memcmp, parallel per band), merge the dirty
// tiles into a few rectangles, then compress those rectangles in parallel.
// A static desktop costs nothing on the wire; a blinking caret costs one tile.
package encoder

import (
	"bytes"
	"runtime"
	"sync"

	"github.com/haraknic/Deskmotive/internal/capture"
)

// Rect is a pixel rectangle on the shared display.
type Rect struct {
	X, Y, W, H int
}

// Area returns the number of pixels in r.
func (r Rect) Area() int { return r.W * r.H }

// DefaultTileSize balances diff granularity against per-tile overhead.
const DefaultTileSize = 64

// maxMergeRows caps how many tile rows are fused vertically, so a full-screen
// change still splits into several strips that encode on separate cores.
const maxMergeRows = 3

// Differ tracks the image the viewer currently holds.
type Differ struct {
	tile       int
	w, h       int
	cols, rows int
	prev       []byte // packed, stride = w*4, same byte order as the frames
	dirty      []bool
	valid      bool
	workers    int
}

// NewDiffer creates a differ using square tiles of the given size.
func NewDiffer(tile int) *Differ {
	if tile <= 0 {
		tile = DefaultTileSize
	}
	return &Differ{tile: tile, workers: runtime.GOMAXPROCS(0)}
}

// Reset forgets the viewer state; the next Diff returns the whole screen.
func (d *Differ) Reset() { d.valid = false }

// TileSize reports the tile edge length in pixels.
func (d *Differ) TileSize() int { return d.tile }

// Diff compares f against the last frame, records f as the new baseline and
// returns the changed regions as merged rectangles.
func (d *Differ) Diff(f *capture.Frame) []Rect {
	if !d.valid || f.Width != d.w || f.Height != d.h {
		d.resize(f.Width, f.Height)
		for y := 0; y < d.h; y++ {
			copy(d.prev[y*d.w*4:(y+1)*d.w*4], f.Pix[y*f.Stride:y*f.Stride+d.w*4])
		}
		for i := range d.dirty {
			d.dirty[i] = true
		}
		d.valid = true
		return d.merge()
	}

	jobs := make(chan int, d.rows)
	for b := 0; b < d.rows; b++ {
		jobs <- b
	}
	close(jobs)
	var wg sync.WaitGroup
	for i := 0; i < min(d.workers, d.rows); i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for b := range jobs {
				d.diffBand(f, b)
			}
		}()
	}
	wg.Wait()
	return d.merge()
}

func (d *Differ) resize(w, h int) {
	d.w, d.h = w, h
	d.cols = (w + d.tile - 1) / d.tile
	d.rows = (h + d.tile - 1) / d.tile
	if cap(d.prev) >= w*h*4 {
		d.prev = d.prev[:w*h*4]
	} else {
		d.prev = make([]byte, w*h*4)
	}
	d.dirty = make([]bool, d.cols*d.rows)
}

// diffBand compares one row of tiles and copies changed tiles to prev.
func (d *Differ) diffBand(f *capture.Frame, band int) {
	y0 := band * d.tile
	y1 := min(y0+d.tile, d.h)
	row := d.dirty[band*d.cols : (band+1)*d.cols]
	for c := range row {
		row[c] = false
	}
	remaining := d.cols
	pstride := d.w * 4
	for y := y0; y < y1 && remaining > 0; y++ {
		src := f.Pix[y*f.Stride : y*f.Stride+pstride]
		dst := d.prev[y*pstride : (y+1)*pstride]
		for c := 0; c < d.cols; c++ {
			if row[c] {
				continue
			}
			x0 := c * d.tile * 4
			x1 := min(x0+d.tile*4, pstride)
			if !bytes.Equal(src[x0:x1], dst[x0:x1]) {
				row[c] = true
				remaining--
			}
		}
	}
	if remaining == d.cols {
		return
	}
	for y := y0; y < y1; y++ {
		src := f.Pix[y*f.Stride : y*f.Stride+pstride]
		dst := d.prev[y*pstride : (y+1)*pstride]
		for c := 0; c < d.cols; c++ {
			if row[c] {
				x0 := c * d.tile * 4
				x1 := min(x0+d.tile*4, pstride)
				copy(dst[x0:x1], src[x0:x1])
			}
		}
	}
}

// merge fuses horizontal runs of dirty tiles into one rectangle per run, then
// stacks runs with identical horizontal extent on consecutive rows.
func (d *Differ) merge() []Rect {
	var rects []Rect
	var active, next []int // indices into rects that end on the previous band
	for b := 0; b < d.rows; b++ {
		y := b * d.tile
		bh := min(d.tile, d.h-y)
		row := d.dirty[b*d.cols : (b+1)*d.cols]
		next = next[:0]
		for c := 0; c < d.cols; {
			if !row[c] {
				c++
				continue
			}
			start := c
			for c < d.cols && row[c] {
				c++
			}
			x := start * d.tile
			w := min(c*d.tile, d.w) - x
			merged := false
			for _, i := range active {
				r := &rects[i]
				if r.X == x && r.W == w && r.Y+r.H == y && r.H < maxMergeRows*d.tile {
					r.H += bh
					next = append(next, i)
					merged = true
					break
				}
			}
			if !merged {
				rects = append(rects, Rect{X: x, Y: y, W: w, H: bh})
				next = append(next, len(rects)-1)
			}
		}
		active, next = next, active
	}
	return rects
}
