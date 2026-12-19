// Deskmotive wire format, viewer side. Mirrors internal/protocol/protocol.go.
// Kept free of DOM APIs so it runs unchanged under `node --test`.

export const MSG_FRAME = 1;
export const MSG_CURSOR = 2;

export const CODEC_JPEG = 1;
export const CODEC_PNG = 2;

export const PROTOCOL_VERSION = 1;

const FRAME_HEADER = 1 + 4 + 4 + 2;
const TILE_HEADER = 2 * 4 + 1 + 4;
const CURSOR_SIZE = 7;

export const CURSOR_SHAPES = [
  "arrow", "text", "hand", "wait", "ew-resize", "ns-resize",
  "nwse-resize", "nesw-resize", "move", "crosshair", "not-allowed",
];

export class ProtocolError extends Error {}

export function mimeForCodec(codec) {
  if (codec === CODEC_JPEG) return "image/jpeg";
  if (codec === CODEC_PNG) return "image/png";
  throw new ProtocolError(`unknown codec ${codec}`);
}

/**
 * Decode a binary frame message.
 * @param {ArrayBuffer} buf
 * @returns {{id:number, ts:number, tiles:{x:number,y:number,w:number,h:number,codec:number,data:Uint8Array}[]}}
 */
export function parseFrame(buf) {
  const view = new DataView(buf);
  if (buf.byteLength < FRAME_HEADER) throw new ProtocolError("frame truncated");
  if (view.getUint8(0) !== MSG_FRAME) throw new ProtocolError("not a frame message");
  const id = view.getUint32(1, true);
  const ts = view.getUint32(5, true);
  const count = view.getUint16(9, true);
  const tiles = new Array(count);
  let off = FRAME_HEADER;
  for (let i = 0; i < count; i++) {
    if (buf.byteLength - off < TILE_HEADER) throw new ProtocolError("tile header truncated");
    const x = view.getUint16(off, true);
    const y = view.getUint16(off + 2, true);
    const w = view.getUint16(off + 4, true);
    const h = view.getUint16(off + 6, true);
    const codec = view.getUint8(off + 8);
    const len = view.getUint32(off + 9, true);
    off += TILE_HEADER;
    if (buf.byteLength - off < len) throw new ProtocolError("tile data truncated");
    tiles[i] = { x, y, w, h, codec, data: new Uint8Array(buf, off, len) };
    off += len;
  }
  if (off !== buf.byteLength) throw new ProtocolError(`${buf.byteLength - off} trailing bytes`);
  return { id, ts, tiles };
}

/**
 * Decode a binary cursor message.
 * @param {ArrayBuffer} buf
 */
export function parseCursor(buf) {
  if (buf.byteLength !== CURSOR_SIZE) throw new ProtocolError("cursor message has wrong size");
  const view = new DataView(buf);
  if (view.getUint8(0) !== MSG_CURSOR) throw new ProtocolError("not a cursor message");
  const shape = view.getUint8(5);
  return {
    x: view.getInt16(1, true),
    y: view.getInt16(3, true),
    shape: CURSOR_SHAPES[shape] ?? "arrow",
    visible: view.getUint8(6) === 1,
  };
}

/** Peek at the message type of a binary message. */
export function messageType(buf) {
  return buf.byteLength ? new Uint8Array(buf, 0, 1)[0] : 0;
}

/** Build an encoded frame (used by tests and the self-check). */
export function encodeFrame(id, ts, tiles) {
  let size = FRAME_HEADER;
  for (const t of tiles) size += TILE_HEADER + t.data.byteLength;
  const buf = new ArrayBuffer(size);
  const view = new DataView(buf);
  const bytes = new Uint8Array(buf);
  view.setUint8(0, MSG_FRAME);
  view.setUint32(1, id, true);
  view.setUint32(5, ts, true);
  view.setUint16(9, tiles.length, true);
  let off = FRAME_HEADER;
  for (const t of tiles) {
    view.setUint16(off, t.x, true);
    view.setUint16(off + 2, t.y, true);
    view.setUint16(off + 4, t.w, true);
    view.setUint16(off + 6, t.h, true);
    view.setUint8(off + 8, t.codec);
    view.setUint32(off + 9, t.data.byteLength, true);
    off += TILE_HEADER;
    bytes.set(t.data, off);
    off += t.data.byteLength;
  }
  return buf;
}

/**
 * Fit a source size into a box while keeping its aspect ratio (letterbox).
 * Returns the CSS rectangle and the scale factor.
 */
export function fitRect(srcW, srcH, boxW, boxH) {
  if (!srcW || !srcH || !boxW || !boxH) return { x: 0, y: 0, w: 0, h: 0, scale: 0 };
  const scale = Math.min(boxW / srcW, boxH / srcH);
  const w = srcW * scale;
  const h = srcH * scale;
  return { x: (boxW - w) / 2, y: (boxH - h) / 2, w, h, scale };
}

/** Parse "#code=123456" style fragments. */
export function codeFromHash(hash) {
  const m = /(?:^#|&)code=(\d{4,12})(?:&|$)/.exec(hash || "");
  return m ? m[1] : "";
}

/** Exponential reconnect backoff with a ceiling. */
export function backoffMs(attempt, base = 250, cap = 4000) {
  return Math.min(cap, base * 2 ** Math.max(0, attempt));
}
