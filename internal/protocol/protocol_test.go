package protocol

import (
	"bytes"
	"encoding/hex"
	"errors"
	"testing"
)

// These golden vectors are shared with web/test/protocol.test.mjs so the Go
// encoder and the JavaScript decoder can never drift apart.
const (
	goldenFrame  = "0107000000d2040000010040008000200010000103000000010203"
	goldenCursor = "02fbff2c010201"
)

func TestFrameGolden(t *testing.T) {
	got := AppendFrame(nil, 7, 1234, []Tile{{X: 64, Y: 128, W: 32, H: 16, Codec: CodecJPEG, Data: []byte{1, 2, 3}}})
	if hex.EncodeToString(got) != goldenFrame {
		t.Fatalf("frame encoding changed:\n got  %x\n want %s", got, goldenFrame)
	}
}

func TestCursorGolden(t *testing.T) {
	got := AppendCursor(nil, Cursor{X: -5, Y: 300, Shape: 2, Visible: true})
	if hex.EncodeToString(got) != goldenCursor {
		t.Fatalf("cursor encoding changed:\n got  %x\n want %s", got, goldenCursor)
	}
}

func TestFrameRoundTrip(t *testing.T) {
	tiles := []Tile{
		{X: 0, Y: 0, W: 64, H: 64, Codec: CodecPNG, Data: bytes.Repeat([]byte{0xAB}, 1000)},
		{X: 1856, Y: 1016, W: 64, H: 64, Codec: CodecJPEG, Data: []byte("jpeg")},
		{X: 10, Y: 10, W: 1, H: 1, Codec: CodecJPEG, Data: nil},
	}
	b := AppendFrame(nil, 42, 99, tiles)
	if len(b) != FrameSize(tiles) {
		t.Fatalf("FrameSize = %d, encoded %d bytes", FrameSize(tiles), len(b))
	}
	f, err := ParseFrame(b)
	if err != nil {
		t.Fatal(err)
	}
	if f.ID != 42 || f.TimestampMs != 99 || len(f.Tiles) != len(tiles) {
		t.Fatalf("header mismatch: %+v", f)
	}
	for i, want := range tiles {
		got := f.Tiles[i]
		if got.X != want.X || got.Y != want.Y || got.W != want.W || got.H != want.H || got.Codec != want.Codec || !bytes.Equal(got.Data, want.Data) {
			t.Errorf("tile %d mismatch: got %+v want %+v", i, got, want)
		}
	}
}

func TestParseFrameRejectsBadInput(t *testing.T) {
	good := AppendFrame(nil, 1, 2, []Tile{{W: 1, H: 1, Codec: CodecJPEG, Data: []byte{9, 9, 9, 9}}})
	for n := 0; n < len(good); n++ {
		if _, err := ParseFrame(good[:n]); err == nil {
			t.Fatalf("truncated to %d bytes: expected an error", n)
		}
	}
	if _, err := ParseFrame(append(append([]byte{}, good...), 0)); err == nil {
		t.Fatal("trailing byte: expected an error")
	}
	bad := append([]byte{}, good...)
	bad[0] = MsgCursor
	if _, err := ParseFrame(bad); err == nil {
		t.Fatal("wrong type: expected an error")
	}
	if _, err := ParseFrame(nil); !errors.Is(err, ErrShort) {
		t.Fatalf("empty: got %v, want ErrShort", err)
	}
}

func TestCursorRoundTrip(t *testing.T) {
	for _, c := range []Cursor{
		{X: 0, Y: 0, Shape: 0, Visible: false},
		{X: -32768, Y: 32767, Shape: 10, Visible: true},
		{X: 1919, Y: 1079, Shape: 1, Visible: true},
	} {
		got, err := ParseCursor(AppendCursor(nil, c))
		if err != nil {
			t.Fatal(err)
		}
		if got != c {
			t.Errorf("got %+v want %+v", got, c)
		}
	}
	if _, err := ParseCursor([]byte{MsgCursor, 1, 2}); err == nil {
		t.Fatal("short cursor: expected an error")
	}
	if _, err := ParseCursor([]byte{MsgFrame, 0, 0, 0, 0, 0, 0}); err == nil {
		t.Fatal("wrong type: expected an error")
	}
}

func BenchmarkAppendFrame(b *testing.B) {
	tiles := make([]Tile, 20)
	for i := range tiles {
		tiles[i] = Tile{X: uint16(i * 64), W: 64, H: 64, Codec: CodecJPEG, Data: make([]byte, 4096)}
	}
	buf := make([]byte, 0, FrameSize(tiles))
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		buf = AppendFrame(buf[:0], uint32(i), 0, tiles)
	}
}
