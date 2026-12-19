package encoder

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math/rand"
	"testing"

	"github.com/haraknic/Deskmotive/internal/capture"
	"github.com/haraknic/Deskmotive/internal/protocol"
)

func solidFrame(w, h int, c color.RGBA) *capture.Frame {
	f := capture.NewFrame(w, h)
	for i := 0; i < len(f.Pix); i += 4 {
		f.Pix[i], f.Pix[i+1], f.Pix[i+2], f.Pix[i+3] = c.R, c.G, c.B, c.A
	}
	return f
}

func setPixel(f *capture.Frame, x, y int, c color.RGBA) {
	i := y*f.Stride + x*4
	f.Pix[i], f.Pix[i+1], f.Pix[i+2], f.Pix[i+3] = c.R, c.G, c.B, c.A
}

// coverage paints rects onto a boolean grid and checks they tile exactly the
// expected pixels with no overlap.
func coverage(t *testing.T, w, h int, rects []Rect) []bool {
	t.Helper()
	grid := make([]bool, w*h)
	for _, r := range rects {
		if r.X < 0 || r.Y < 0 || r.W <= 0 || r.H <= 0 || r.X+r.W > w || r.Y+r.H > h {
			t.Fatalf("rect out of bounds: %+v (frame %dx%d)", r, w, h)
		}
		for y := r.Y; y < r.Y+r.H; y++ {
			for x := r.X; x < r.X+r.W; x++ {
				if grid[y*w+x] {
					t.Fatalf("rects overlap at %d,%d", x, y)
				}
				grid[y*w+x] = true
			}
		}
	}
	return grid
}

func TestFirstDiffCoversWholeFrame(t *testing.T) {
	// Deliberately not a multiple of the tile size.
	const w, h = 300, 170
	d := NewDiffer(64)
	rects := d.Diff(solidFrame(w, h, color.RGBA{1, 2, 3, 255}))
	for i, covered := range coverage(t, w, h, rects) {
		if !covered {
			t.Fatalf("pixel %d,%d not covered by the first frame", i%w, i/w)
		}
	}
	// Full-width strips are capped in height so they encode in parallel.
	for _, r := range rects {
		if r.H > maxMergeRows*64 {
			t.Fatalf("strip too tall: %+v", r)
		}
	}
}

func TestStaticFrameHasNoChanges(t *testing.T) {
	d := NewDiffer(64)
	f := solidFrame(256, 256, color.RGBA{9, 9, 9, 255})
	d.Diff(f)
	if rects := d.Diff(f); len(rects) != 0 {
		t.Fatalf("expected no changes, got %v", rects)
	}
}

func TestSinglePixelChangeMarksOneTile(t *testing.T) {
	d := NewDiffer(64)
	f := solidFrame(640, 480, color.RGBA{0, 0, 0, 255})
	d.Diff(f)
	setPixel(f, 200, 100, color.RGBA{255, 0, 0, 255})
	rects := d.Diff(f)
	want := Rect{X: 192, Y: 64, W: 64, H: 64}
	if len(rects) != 1 || rects[0] != want {
		t.Fatalf("got %v, want [%v]", rects, want)
	}
	// The change is now the baseline.
	if rects := d.Diff(f); len(rects) != 0 {
		t.Fatalf("baseline not updated: %v", rects)
	}
}

func TestHorizontalRunsMerge(t *testing.T) {
	d := NewDiffer(64)
	f := solidFrame(640, 128, color.RGBA{0, 0, 0, 255})
	d.Diff(f)
	for x := 10; x < 300; x++ { // touches tiles 0..4 on the first band
		setPixel(f, x, 5, color.RGBA{0, 255, 0, 255})
	}
	setPixel(f, 600, 5, color.RGBA{0, 255, 0, 255}) // separate run on tile 9
	rects := d.Diff(f)
	if len(rects) != 2 {
		t.Fatalf("want 2 merged runs, got %v", rects)
	}
	if rects[0] != (Rect{X: 0, Y: 0, W: 320, H: 64}) || rects[1] != (Rect{X: 576, Y: 0, W: 64, H: 64}) {
		t.Fatalf("unexpected rects %v", rects)
	}
}

func TestVerticalMergeAndEdgeTiles(t *testing.T) {
	d := NewDiffer(64)
	f := solidFrame(100, 150, color.RGBA{0, 0, 0, 255}) // edge tiles are 36 wide, 22 tall
	d.Diff(f)
	for y := 0; y < 150; y++ {
		setPixel(f, 99, y, color.RGBA{1, 1, 1, 255})
	}
	rects := d.Diff(f)
	if len(rects) != 1 || rects[0] != (Rect{X: 64, Y: 0, W: 36, H: 150}) {
		t.Fatalf("got %v", rects)
	}
}

func TestDiffHonoursStride(t *testing.T) {
	// Frames from DXGI have row padding: stride > width*4.
	const w, h, stride = 70, 70, 70*4 + 64
	f := &capture.Frame{Width: w, Height: h, Stride: stride, Pix: make([]byte, stride*h)}
	d := NewDiffer(64)
	d.Diff(f)
	f.Pix[10*stride+w*4+5] = 0xFF // padding byte: must be ignored
	if rects := d.Diff(f); len(rects) != 0 {
		t.Fatalf("padding change detected as dirty: %v", rects)
	}
	f.Pix[69*stride+69*4] = 0xFF
	if rects := d.Diff(f); len(rects) != 1 || rects[0] != (Rect{X: 64, Y: 64, W: 6, H: 6}) {
		t.Fatalf("got %v", rects)
	}
}

func TestResizeAndResetSendEverything(t *testing.T) {
	d := NewDiffer(64)
	d.Diff(solidFrame(128, 128, color.RGBA{}))
	if rects := d.Diff(solidFrame(256, 128, color.RGBA{})); len(rects) == 0 {
		t.Fatal("resize should produce a full frame")
	}
	d.Reset()
	f := solidFrame(256, 128, color.RGBA{})
	all := coverage(t, 256, 128, d.Diff(f))
	for _, c := range all {
		if !c {
			t.Fatal("reset should produce a full frame")
		}
	}
}

func TestRandomChangesAlwaysCovered(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	const w, h = 333, 277
	d := NewDiffer(32)
	f := solidFrame(w, h, color.RGBA{})
	d.Diff(f)
	for round := 0; round < 50; round++ {
		var changed [][2]int
		for i := 0; i < rng.Intn(20); i++ {
			x, y := rng.Intn(w), rng.Intn(h)
			setPixel(f, x, y, color.RGBA{byte(rng.Intn(255) + 1), 0, 0, 255})
			changed = append(changed, [2]int{x, y})
		}
		grid := coverage(t, w, h, d.Diff(f))
		for _, p := range changed {
			if !grid[p[1]*w+p[0]] {
				t.Fatalf("round %d: changed pixel %v not covered", round, p)
			}
		}
	}
}

func TestSwizzleBGRA(t *testing.T) {
	src := []byte{1, 2, 3, 0, 10, 20, 30, 0}
	dst := make([]byte, 8)
	SwizzleBGRA(dst, 8, src, 8, 2, 1)
	if !bytes.Equal(dst, []byte{3, 2, 1, 255, 30, 20, 10, 255}) {
		t.Fatalf("got %v", dst)
	}
}

func TestFlatness(t *testing.T) {
	flat := image.NewRGBA(image.Rect(0, 0, 64, 64))
	if f := Flatness(flat); f != 1 {
		t.Fatalf("solid image flatness = %v, want 1", f)
	}
	noisy := image.NewRGBA(image.Rect(0, 0, 64, 64))
	rand.New(rand.NewSource(2)).Read(noisy.Pix)
	if f := Flatness(noisy); f > 0.05 {
		t.Fatalf("noise flatness = %v, want ~0", f)
	}
}

func TestParseMode(t *testing.T) {
	for in, want := range map[string]Mode{"": ModeAuto, "AUTO": ModeAuto, "jpg": ModeJPEG, "jpeg": ModeJPEG, "png": ModePNG, "lossless": ModePNG} {
		got, err := ParseMode(in)
		if err != nil || got != want {
			t.Errorf("ParseMode(%q) = %v, %v", in, got, err)
		}
	}
	if _, err := ParseMode("webp"); err == nil {
		t.Error("unknown codec accepted")
	}
}

func decode(t *testing.T, tile protocol.Tile) image.Image {
	t.Helper()
	var img image.Image
	var err error
	switch tile.Codec {
	case protocol.CodecPNG:
		img, err = png.Decode(bytes.NewReader(tile.Data))
	case protocol.CodecJPEG:
		img, err = jpeg.Decode(bytes.NewReader(tile.Data))
	default:
		t.Fatalf("unknown codec %d", tile.Codec)
	}
	if err != nil {
		t.Fatal(err)
	}
	return img
}

func TestEncodeBGRALosslessRoundTrip(t *testing.T) {
	const w, h = 130, 70
	f := &capture.Frame{Width: w, Height: h, Stride: w * 4, Pix: make([]byte, w*h*4), BGRA: true}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := y*f.Stride + x*4
			// B, G, R, A(=0 like GDI)
			f.Pix[i], f.Pix[i+1], f.Pix[i+2], f.Pix[i+3] = byte(x), byte(y), byte(x+y), 0
		}
	}
	rects := NewDiffer(64).Diff(f)
	tiles, err := New(80, ModePNG).Encode(f, rects)
	if err != nil {
		t.Fatal(err)
	}
	for i, tile := range tiles {
		r := rects[i]
		if int(tile.X) != r.X || int(tile.Y) != r.Y || int(tile.W) != r.W || int(tile.H) != r.H {
			t.Fatalf("tile %d geometry %+v does not match rect %+v", i, tile, r)
		}
		img := decode(t, tile)
		for y := 0; y < r.H; y++ {
			for x := 0; x < r.W; x++ {
				got := color.RGBAModel.Convert(img.At(x, y)).(color.RGBA)
				gx, gy := r.X+x, r.Y+y
				want := color.RGBA{byte(gx + gy), byte(gy), byte(gx), 255}
				if got != want {
					t.Fatalf("pixel %d,%d = %v, want %v", gx, gy, got, want)
				}
			}
		}
	}
}

func TestAutoModePicksCodecByContent(t *testing.T) {
	const w, h = 128, 64
	f := capture.NewFrame(w, h)
	rng := rand.New(rand.NewSource(3))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := y*f.Stride + x*4
			if x < 64 { // left tile: flat "UI"
				f.Pix[i], f.Pix[i+1], f.Pix[i+2] = 240, 240, 240
			} else { // right tile: photo-like noise
				f.Pix[i], f.Pix[i+1], f.Pix[i+2] = byte(rng.Intn(256)), byte(rng.Intn(256)), byte(rng.Intn(256))
			}
			f.Pix[i+3] = 255
		}
	}
	rects := []Rect{{0, 0, 64, 64}, {64, 0, 64, 64}}
	tiles, err := New(80, ModeAuto).Encode(f, rects)
	if err != nil {
		t.Fatal(err)
	}
	if tiles[0].Codec != protocol.CodecPNG || tiles[1].Codec != protocol.CodecJPEG {
		t.Fatalf("codecs = %d,%d; want PNG for flat, JPEG for noisy", tiles[0].Codec, tiles[1].Codec)
	}
	for _, tile := range tiles {
		if b := decode(t, tile).Bounds(); b.Dx() != 64 || b.Dy() != 64 {
			t.Fatalf("decoded size %v", b)
		}
	}
}

func BenchmarkDiffStatic1080p(b *testing.B) {
	f := solidFrame(1920, 1080, color.RGBA{30, 30, 30, 255})
	d := NewDiffer(DefaultTileSize)
	d.Diff(f)
	b.SetBytes(int64(len(f.Pix)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		d.Diff(f)
	}
}

func BenchmarkEncodeKeyframe1080p(b *testing.B) {
	f := capture.NewSynthetic(1920, 1080)
	frame, _ := f.Capture()
	rects := NewDiffer(DefaultTileSize).Diff(frame)
	e := New(80, ModeAuto)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := e.Encode(frame, rects); err != nil {
			b.Fatal(err)
		}
	}
}
