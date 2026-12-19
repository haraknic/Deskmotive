// Run with: node --test web/test
import { test } from "node:test";
import assert from "node:assert/strict";
import {
  parseFrame, parseCursor, encodeFrame, messageType, mimeForCodec, fitRect,
  codeFromHash, backoffMs, MSG_FRAME, MSG_CURSOR, CODEC_JPEG, CODEC_PNG, ProtocolError,
} from "../static/protocol.js";

// Shared with internal/protocol/protocol_test.go.
const GOLDEN_FRAME = "0107000000d2040000010040008000200010000103000000010203";
const GOLDEN_CURSOR = "02fbff2c010201";

const fromHex = (h) => new Uint8Array(h.match(/../g).map((b) => parseInt(b, 16))).buffer;
const toHex = (buf) => Buffer.from(buf).toString("hex");

test("decodes the golden frame produced by the Go host", () => {
  const f = parseFrame(fromHex(GOLDEN_FRAME));
  assert.equal(f.id, 7);
  assert.equal(f.ts, 1234);
  assert.equal(f.tiles.length, 1);
  const t = f.tiles[0];
  assert.deepEqual([t.x, t.y, t.w, t.h, t.codec], [64, 128, 32, 16, CODEC_JPEG]);
  assert.deepEqual([...t.data], [1, 2, 3]);
});

test("encodes byte-for-byte what the Go host encodes", () => {
  const buf = encodeFrame(7, 1234, [{ x: 64, y: 128, w: 32, h: 16, codec: CODEC_JPEG, data: new Uint8Array([1, 2, 3]) }]);
  assert.equal(toHex(buf), GOLDEN_FRAME);
});

test("decodes the golden cursor with negative coordinates", () => {
  assert.deepEqual(parseCursor(fromHex(GOLDEN_CURSOR)), { x: -5, y: 300, shape: "hand", visible: true });
});

test("round-trips many tiles", () => {
  const tiles = Array.from({ length: 40 }, (_, i) => ({
    x: i * 64, y: (i % 7) * 64, w: 64, h: 64,
    codec: i % 2 ? CODEC_PNG : CODEC_JPEG,
    data: new Uint8Array(i * 3).fill(i),
  }));
  const f = parseFrame(encodeFrame(0xfffffffe, 0xffffffff, tiles));
  assert.equal(f.id, 0xfffffffe);
  assert.equal(f.ts, 0xffffffff);
  f.tiles.forEach((t, i) => {
    assert.equal(t.x, tiles[i].x);
    assert.equal(t.codec, tiles[i].codec);
    assert.deepEqual([...t.data], [...tiles[i].data]);
  });
});

test("rejects truncated, padded and mistyped messages", () => {
  const good = fromHex(GOLDEN_FRAME);
  for (let n = 0; n < good.byteLength; n++) {
    assert.throws(() => parseFrame(good.slice(0, n)), ProtocolError, `length ${n}`);
  }
  const padded = new Uint8Array(good.byteLength + 1);
  padded.set(new Uint8Array(good));
  assert.throws(() => parseFrame(padded.buffer), ProtocolError);
  assert.throws(() => parseFrame(fromHex(GOLDEN_CURSOR)), ProtocolError);
  assert.throws(() => parseCursor(good), ProtocolError);
});

test("messageType peeks at the first byte", () => {
  assert.equal(messageType(fromHex(GOLDEN_FRAME)), MSG_FRAME);
  assert.equal(messageType(fromHex(GOLDEN_CURSOR)), MSG_CURSOR);
  assert.equal(messageType(new ArrayBuffer(0)), 0);
});

test("unknown cursor shapes fall back to the arrow", () => {
  const buf = fromHex("02000000006301");
  assert.equal(parseCursor(buf).shape, "arrow");
});

test("mimeForCodec", () => {
  assert.equal(mimeForCodec(CODEC_JPEG), "image/jpeg");
  assert.equal(mimeForCodec(CODEC_PNG), "image/png");
  assert.throws(() => mimeForCodec(9), ProtocolError);
});

test("fitRect letterboxes and pillarboxes", () => {
  // 16:9 display on a 16:10 laptop: bars top and bottom.
  const a = fitRect(1920, 1080, 1440, 900);
  assert.equal(a.scale, 0.75);
  assert.deepEqual([a.x, a.y, a.w, a.h], [0, 45, 1440, 810]);
  // Tall source in a wide box: bars left and right.
  const b = fitRect(1000, 2000, 1000, 1000);
  assert.deepEqual([b.x, b.y, b.w, b.h, b.scale], [250, 0, 500, 1000, 0.5]);
  assert.equal(fitRect(0, 0, 100, 100).scale, 0);
});

test("codeFromHash", () => {
  assert.equal(codeFromHash("#code=123456"), "123456");
  assert.equal(codeFromHash("#foo=1&code=987654"), "987654");
  assert.equal(codeFromHash("#code=12ab"), "");
  assert.equal(codeFromHash(""), "");
  assert.equal(codeFromHash(undefined), "");
});

test("backoffMs grows exponentially and caps", () => {
  assert.equal(backoffMs(0), 250);
  assert.equal(backoffMs(1), 500);
  assert.equal(backoffMs(3), 2000);
  assert.equal(backoffMs(30), 4000);
});
