package video

import "testing"

func TestToNV12KnownColours(t *testing.T) {
	cases := []struct {
		name    string
		r, g, b byte
		y, u, v byte
	}{
		{"black", 0, 0, 0, 16, 128, 128},
		{"white", 255, 255, 255, 235, 128, 128},
		{"red", 255, 0, 0, 63, 102, 240},
		{"green", 0, 255, 0, 173, 42, 26},
		{"blue", 0, 0, 255, 32, 240, 118},
	}
	near := func(a, b byte) bool { d := int(a) - int(b); return d >= -2 && d <= 2 }
	for _, c := range cases {
		for _, bgra := range []bool{false, true} {
			const w, h = 4, 2
			src := make([]byte, w*h*4)
			for i := 0; i < w*h; i++ {
				if bgra {
					src[i*4], src[i*4+1], src[i*4+2] = c.b, c.g, c.r
				} else {
					src[i*4], src[i*4+1], src[i*4+2] = c.r, c.g, c.b
				}
			}
			dst := make([]byte, NV12Size(w, h))
			ToNV12(dst, src, w*4, w, h, bgra)
			if !near(dst[0], c.y) || !near(dst[w*h], c.u) || !near(dst[w*h+1], c.v) {
				t.Errorf("%s (bgra=%v): got Y=%d U=%d V=%d, want %d %d %d", c.name, bgra, dst[0], dst[w*h], dst[w*h+1], c.y, c.u, c.v)
			}
		}
	}
}

func TestToNV12HonoursStrideAndOddSize(t *testing.T) {
	const w, h, stride = 5, 3, 5*4 + 12 // odd size: converted as 4x2
	src := make([]byte, stride*h)
	for i := range src {
		src[i] = 255
	}
	dst := make([]byte, NV12Size(4, 2))
	ToNV12(dst, src, stride, w, h, false)
	for i := 0; i < 8; i++ {
		if dst[i] != 235 {
			t.Fatalf("luma %d = %d, want 235", i, dst[i])
		}
	}
}

func BenchmarkToNV12_1080p(b *testing.B) {
	src := make([]byte, 1920*1080*4)
	dst := make([]byte, NV12Size(1920, 1080))
	b.SetBytes(int64(len(src)))
	for i := 0; i < b.N; i++ {
		ToNV12(dst, src, 1920*4, 1920, 1080, true)
	}
}
