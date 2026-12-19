import { test } from "node:test";
import assert from "node:assert/strict";
import { summarize, canPlayH264 } from "../static/game.js";
import { decodeStrip, elapsed, summarizeSamples } from "../static/selftest.js";

test("summarize turns cumulative WebRTC stats into per-second numbers", () => {
  const prev = { framesDecoded: 100, bytesReceived: 1_000_000, totalDecodeTime: 0.4, jitterBufferDelay: 1.0, jitterBufferEmittedCount: 100, packetsLost: 3 };
  const cur = { framesDecoded: 220, bytesReceived: 4_750_000, totalDecodeTime: 0.88, jitterBufferDelay: 1.6, jitterBufferEmittedCount: 220, packetsLost: 5, framesPerSecond: 119 };
  const s = summarize(prev, cur, 1000);
  assert.equal(s.fps, 119);
  assert.equal(Math.round(s.kbps), 30000); // 3.75 MB in 1 s
  const near = (a, b) => assert.ok(Math.abs(a - b) < 1e-9, `${a} != ${b}`);
  near(s.decodeMs, 4); // 0.48 s over 120 frames
  near(s.jitterMs, 5); // 0.6 s over 120 frames
  assert.equal(s.lost, 2);
});

test("summarize copes with the first report and no frames", () => {
  const s = summarize(null, { framesDecoded: 0, bytesReceived: 0 }, 0);
  assert.deepEqual([s.fps, s.kbps, s.decodeMs, s.jitterMs, s.lost], [0, 0, 0, 0, 0]);
});

test("canPlayH264 is false without WebRTC (Node)", () => {
  assert.equal(canPlayH264(), false);
});

function stripPixels(value, width = 1536, height = 160) {
  const d = new Uint8ClampedArray(width * height * 4);
  const set = (x, y, r, g, b) => { const i = (y * width + x) * 4; d[i] = r; d[i + 1] = g; d[i + 2] = b; d[i + 3] = 255; };
  for (let x = 0; x < width; x++) for (let y = 140; y < 148; y++) set(x, y, 255, 122, 69);
  for (let i = 0; i < 24; i++) {
    if (Math.floor(value / 2 ** (23 - i)) % 2) set(i * 64 + 32, 64, 255, 255, 255);
  }
  return d;
}

test("decodeStrip reads the 24-bit timestamp back", () => {
  for (const v of [0, 1, 12345, 16777215, 9876543]) {
    assert.equal(decodeStrip(stripPixels(v), 1536), v);
  }
});

test("decodeStrip rejects frames without the marker", () => {
  const d = stripPixels(42);
  d[(144 * 1536 + 700) * 4] = 0;
  assert.equal(decodeStrip(d, 1536), -1);
});

test("elapsed handles the 24-bit wrap", () => {
  assert.equal(elapsed(1000, 1050), 50);
  assert.equal(elapsed(16777200, 16777216 + 30), 46);
});

test("summarizeSamples gives percentiles", () => {
  const r = summarizeSamples([5, 1, 4, 2, 3, 10, 6, 7, 8, 9]);
  assert.equal(r.n, 10);
  assert.equal(r.min, 1);
  assert.equal(r.max, 10);
  assert.equal(r.p50, 6);
  assert.equal(r.mean, 5.5);
});
