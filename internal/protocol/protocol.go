// Package protocol defines the Deskmotive wire format.
//
// Control messages are small JSON text frames. Pixels and cursor updates are
// binary WebSocket frames, little-endian:
//
//	Frame  (type 1): u8 type | u32 id | u32 timestampMs | u16 count | count × Tile
//	Tile           : u16 x | u16 y | u16 w | u16 h | u8 codec | u32 len | len bytes
//	Cursor (type 2): u8 type | i16 x | i16 y | u8 shape | u8 visible
//
// The same layout is decoded by web/protocol.js; the tests on both sides pin it.
package protocol

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// Version is bumped whenever the wire format changes incompatibly.
const Version = 1

// Binary message types.
const (
	MsgFrame  byte = 1
	MsgCursor byte = 2
)

// Tile codecs.
const (
	CodecJPEG byte = 1
	CodecPNG  byte = 2
)

const (
	frameHeaderSize = 1 + 4 + 4 + 2
	tileHeaderSize  = 2*4 + 1 + 4
	cursorSize      = 1 + 2 + 2 + 1 + 1
)

// Tile is one encoded rectangle of the screen.
type Tile struct {
	X, Y, W, H uint16
	Codec      byte
	Data       []byte
}

// FrameSize returns the exact encoded size of a frame message.
func FrameSize(tiles []Tile) int {
	n := frameHeaderSize
	for _, t := range tiles {
		n += tileHeaderSize + len(t.Data)
	}
	return n
}

// AppendFrame encodes a frame message onto dst.
func AppendFrame(dst []byte, id, timestampMs uint32, tiles []Tile) []byte {
	if len(tiles) > 0xFFFF {
		panic("protocol: too many tiles in one frame")
	}
	dst = append(dst, MsgFrame)
	dst = binary.LittleEndian.AppendUint32(dst, id)
	dst = binary.LittleEndian.AppendUint32(dst, timestampMs)
	dst = binary.LittleEndian.AppendUint16(dst, uint16(len(tiles)))
	for _, t := range tiles {
		dst = binary.LittleEndian.AppendUint16(dst, t.X)
		dst = binary.LittleEndian.AppendUint16(dst, t.Y)
		dst = binary.LittleEndian.AppendUint16(dst, t.W)
		dst = binary.LittleEndian.AppendUint16(dst, t.H)
		dst = append(dst, t.Codec)
		dst = binary.LittleEndian.AppendUint32(dst, uint32(len(t.Data)))
		dst = append(dst, t.Data...)
	}
	return dst
}

// Frame is a decoded frame message.
type Frame struct {
	ID          uint32
	TimestampMs uint32
	Tiles       []Tile
}

// ErrShort means the buffer ended before the message did.
var ErrShort = errors.New("protocol: message truncated")

// ParseFrame decodes a frame message. Tile data aliases b.
func ParseFrame(b []byte) (Frame, error) {
	if len(b) < frameHeaderSize {
		return Frame{}, ErrShort
	}
	if b[0] != MsgFrame {
		return Frame{}, fmt.Errorf("protocol: not a frame message (type %d)", b[0])
	}
	f := Frame{
		ID:          binary.LittleEndian.Uint32(b[1:]),
		TimestampMs: binary.LittleEndian.Uint32(b[5:]),
	}
	count := int(binary.LittleEndian.Uint16(b[9:]))
	f.Tiles = make([]Tile, 0, count)
	off := frameHeaderSize
	for i := 0; i < count; i++ {
		if len(b)-off < tileHeaderSize {
			return Frame{}, ErrShort
		}
		t := Tile{
			X:     binary.LittleEndian.Uint16(b[off:]),
			Y:     binary.LittleEndian.Uint16(b[off+2:]),
			W:     binary.LittleEndian.Uint16(b[off+4:]),
			H:     binary.LittleEndian.Uint16(b[off+6:]),
			Codec: b[off+8],
		}
		n := int(binary.LittleEndian.Uint32(b[off+9:]))
		off += tileHeaderSize
		if n < 0 || len(b)-off < n {
			return Frame{}, ErrShort
		}
		t.Data = b[off : off+n]
		off += n
		f.Tiles = append(f.Tiles, t)
	}
	if off != len(b) {
		return Frame{}, fmt.Errorf("protocol: %d trailing bytes", len(b)-off)
	}
	return f, nil
}

// Cursor is a pointer update relative to the shared display.
type Cursor struct {
	X, Y    int16
	Shape   byte
	Visible bool
}

// AppendCursor encodes a cursor message onto dst.
func AppendCursor(dst []byte, c Cursor) []byte {
	dst = append(dst, MsgCursor)
	dst = binary.LittleEndian.AppendUint16(dst, uint16(c.X))
	dst = binary.LittleEndian.AppendUint16(dst, uint16(c.Y))
	v := byte(0)
	if c.Visible {
		v = 1
	}
	return append(dst, c.Shape, v)
}

// ParseCursor decodes a cursor message.
func ParseCursor(b []byte) (Cursor, error) {
	if len(b) != cursorSize {
		return Cursor{}, ErrShort
	}
	if b[0] != MsgCursor {
		return Cursor{}, fmt.Errorf("protocol: not a cursor message (type %d)", b[0])
	}
	return Cursor{
		X:       int16(binary.LittleEndian.Uint16(b[1:])),
		Y:       int16(binary.LittleEndian.Uint16(b[3:])),
		Shape:   b[5],
		Visible: b[6] == 1,
	}, nil
}

// Hello is the first message a viewer receives, and is re-sent whenever the
// shared display changes size.
type Hello struct {
	Type     string `json:"type"` // "hello"
	Version  int    `json:"version"`
	App      string `json:"app"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
	Display  int    `json:"display"`
	ViewerID int    `json:"viewerId"`
	Mode     string `json:"mode"` // "desktop" or "game"
	Encoder  string `json:"encoder,omitempty"`
}

// Stats is sent to viewers about once a second.
type Stats struct {
	Type      string  `json:"type"` // "stats"
	FPS       float64 `json:"fps"`
	Kbps      float64 `json:"kbps"`
	LatencyMs float64 `json:"latencyMs"`
	EncodeMs  float64 `json:"encodeMs"`
}

// ClientMessage is anything a viewer sends to the host.
type ClientMessage struct {
	Type        string `json:"type"` // "ack" | "keyframe" | "settings"
	ID          uint32 `json:"id,omitempty"`
	TimestampMs uint32 `json:"ts,omitempty"`
	Quality     int    `json:"quality,omitempty"`
	FPS         int    `json:"fps,omitempty"`
	// SDP carries a WebRTC offer ("webrtc-offer").
	SDP string `json:"sdp,omitempty"`
	// Stats is the viewer's own measurement ("client-stats", Game mode).
	Stats *ClientStats `json:"stats,omitempty"`
	// Report is a latency self-test result ("selftest").
	Report map[string]float64 `json:"report,omitempty"`
}

// ClientStats is what a Game mode viewer measures on its side.
type ClientStats struct {
	RTTMs     float64 `json:"rttMs"`
	JitterMs  float64 `json:"jitterMs"`
	DecodeMs  float64 `json:"decodeMs"`
	DisplayMs float64 `json:"displayMs"` // receive → on screen
	FPS       float64 `json:"fps"`
	Lost      int     `json:"lost"`
}

// Answer is the host's reply to a WebRTC offer.
type Answer struct {
	Type string `json:"type"` // "webrtc-answer"
	SDP  string `json:"sdp"`
}

// ErrorMessage tells the viewer something failed (for example, Game mode
// is unavailable) so it can fall back.
type ErrorMessage struct {
	Type    string `json:"type"` // "error"
	Code    string `json:"code"`
	Message string `json:"message"`
}
