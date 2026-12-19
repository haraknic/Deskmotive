package video

import (
	"runtime"
	"sync"
)

// NV12Size is the byte size of a w×h NV12 image (w and h even).
func NV12Size(w, h int) int { return w*h + w*h/2 }

// EvenSize rounds dimensions down to even numbers, as 4:2:0 video needs.
func EvenSize(w, h int) (int, int) { return w &^ 1, h &^ 1 }

// BT.709 limited range ("TV") coefficients in 8.8 fixed point. The encoder
// tags the stream accordingly, so every decoder shows the same colours.
const (
	yR, yG, yB = 47, 157, 16   // 0.1826, 0.6142, 0.0620 ×256
	uR, uG, uB = -26, -87, 112 // -0.1007, -0.3386, 0.4392 ×256
	vR, vG, vB = 112, -102, -10
)

// ToNV12 converts a packed 32-bit image (BGRA when bgra, else RGBA) of the
// given size into dst, which must hold NV12Size(w, h) bytes. Rows are split
// across all cores; a 1080p frame takes about a millisecond.
func ToNV12(dst, src []byte, stride, w, h int, bgra bool) {
	w, h = EvenSize(w, h)
	ri, bi := 0, 2
	if bgra {
		ri, bi = 2, 0
	}
	workers := runtime.GOMAXPROCS(0)
	pairs := h / 2
	chunk := (pairs + workers - 1) / workers
	var wg sync.WaitGroup
	for start := 0; start < pairs; start += chunk {
		end := min(start+chunk, pairs)
		wg.Add(1)
		go func(p0, p1 int) {
			defer wg.Done()
			uv := dst[w*h:]
			for p := p0; p < p1; p++ {
				y0 := p * 2
				row0 := src[y0*stride:]
				row1 := src[(y0+1)*stride:]
				out0 := dst[y0*w:]
				out1 := dst[(y0+1)*w:]
				outUV := uv[p*w:]
				for x := 0; x < w; x += 2 {
					i := x * 4
					r00, g00, b00 := int(row0[i+ri]), int(row0[i+1]), int(row0[i+bi])
					r01, g01, b01 := int(row0[i+4+ri]), int(row0[i+5]), int(row0[i+4+bi])
					r10, g10, b10 := int(row1[i+ri]), int(row1[i+1]), int(row1[i+bi])
					r11, g11, b11 := int(row1[i+4+ri]), int(row1[i+5]), int(row1[i+4+bi])
					out0[x] = byte((yR*r00+yG*g00+yB*b00+128)>>8 + 16)
					out0[x+1] = byte((yR*r01+yG*g01+yB*b01+128)>>8 + 16)
					out1[x] = byte((yR*r10+yG*g10+yB*b10+128)>>8 + 16)
					out1[x+1] = byte((yR*r11+yG*g11+yB*b11+128)>>8 + 16)
					r := r00 + r01 + r10 + r11
					g := g00 + g01 + g10 + g11
					b := b00 + b01 + b10 + b11
					outUV[x] = byte((uR*r+uG*g+uB*b+512)>>10 + 128)
					outUV[x+1] = byte((vR*r+vG*g+vB*b+512)>>10 + 128)
				}
			}
		}(start, end)
	}
	wg.Wait()
}
