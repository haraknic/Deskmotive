package capture

import (
	"image"
	"testing"
)

func TestNewDisplay(t *testing.T) {
	d := NewDisplay(1, image.Rect(-1920, 0, 0, 1080))
	if d.Width != 1920 || d.Height != 1080 || d.X != -1920 || d.Primary {
		t.Fatalf("unexpected display %+v", d)
	}
	if p := NewDisplay(0, image.Rect(0, 0, 2560, 1440)); !p.Primary {
		t.Fatal("display at origin should be primary")
	}
	if s := d.String(); s != "#1  1920x1080 at -1920,0" {
		t.Fatalf("String() = %q", s)
	}
}

func TestSyntheticAnimates(t *testing.T) {
	s := NewSynthetic(200, 100)
	f1, err := s.Capture()
	if err != nil {
		t.Fatal(err)
	}
	snap := append([]byte(nil), f1.Pix...)
	f2, _ := s.Capture()
	changed := 0
	for i := range snap {
		if snap[i] != f2.Pix[i] {
			changed++
		}
	}
	if changed == 0 {
		t.Fatal("synthetic display did not change between frames")
	}
	if changed > len(snap)/4 {
		t.Fatalf("too much changed (%d bytes); expected a small moving square", changed)
	}
	for i := 3; i < len(f2.Pix); i += 4 {
		if f2.Pix[i] != 255 {
			t.Fatal("synthetic frames must be opaque")
		}
	}
	if Backend(s) != "synthetic" || s.Display().Width != 200 {
		t.Fatal("synthetic metadata wrong")
	}
}

func TestOpenRejectsMissingDisplay(t *testing.T) {
	if _, err := Open(-1); err == nil {
		t.Fatal("Open(-1) should fail")
	}
	if _, err := Open(1 << 20); err == nil {
		t.Fatal("Open(huge) should fail")
	}
}
