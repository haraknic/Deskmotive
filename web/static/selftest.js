// Latency self-test (open the viewer with ?selftest).
//
// Only meaningful when the viewer runs ON the display it is watching (for
// example a viewer window on the host's virtual display): the page paints
// Date.now() as 24 black/white blocks in its corner, that strip is captured,
// encoded, sent and decoded like everything else, and the page reads it
// back out of what it receives. now - decoded = glass-to-glass latency:
// paint → compositor → capture → encode → network → decode → display.

const BITS = 24;
const CELL = 64;
const STRIP_H = 160;
const MOD = 1 << BITS;

/** Decode a strip timestamp from RGBA pixels (width = BITS*CELL). */
export function decodeStrip(data, width) {
  const m = (144 * width + 700) * 4; // orange marker row proves alignment
  const marker = data[m] > 180 && data[m + 1] > 70 && data[m + 1] < 170 && data[m + 2] < 120;
  if (!marker) return -1;
  let t = 0;
  for (let i = 0; i < BITS; i++) {
    const p = (64 * width + i * CELL + CELL / 2) * 4;
    const lum = (data[p] + data[p + 1] + data[p + 2]) / 3;
    t = (t * 2) + (lum > 128 ? 1 : 0);
  }
  return t;
}

/** Milliseconds from an encoded timestamp to now, modulo the 24-bit wrap. */
export function elapsed(encoded, nowMs) {
  let d = (nowMs % MOD) - encoded;
  if (d < 0) d += MOD;
  return d;
}

/** Percentile summary of samples. */
export function summarizeSamples(samples) {
  const s = [...samples].sort((a, b) => a - b);
  const q = (p) => s[Math.min(s.length - 1, Math.floor(p * s.length))];
  const mean = s.reduce((a, b) => a + b, 0) / (s.length || 1);
  return { n: s.length, min: s[0], p50: q(0.5), p90: q(0.9), p99: q(0.99), max: s[s.length - 1], mean: Math.round(mean * 10) / 10 };
}

export function startSelfTest({ source, report, target = 600 }) {
  const strip = document.createElement("canvas");
  strip.width = BITS * CELL;
  strip.height = STRIP_H;
  Object.assign(strip.style, { position: "fixed", left: "0", top: "0", zIndex: "99999", pointerEvents: "none" });
  document.body.append(strip);
  const g = strip.getContext("2d", { alpha: false });
  const paint = () => {
    const t = Date.now() % MOD;
    g.fillStyle = "#000";
    g.fillRect(0, 0, strip.width, STRIP_H);
    for (let i = 0; i < BITS; i++) {
      g.fillStyle = Math.floor(t / 2 ** (BITS - 1 - i)) % 2 ? "#fff" : "#000";
      g.fillRect(i * CELL + 8, 16, CELL - 16, 96);
    }
    g.fillStyle = "#ff7a45";
    g.fillRect(0, 140, strip.width, 8);
    requestAnimationFrame(paint);
  };
  paint();

  const read = new OffscreenCanvas(BITS * CELL, STRIP_H);
  const rg = read.getContext("2d", { willReadFrequently: true });
  const samples = [];
  let last = -1;
  let done = false;
  let calls = 0;
  let misses = 0;
  const progress = setInterval(() => {
    if (done) return clearInterval(progress);
    report({ progress: 1, n: samples.length, calls, misses, ...(samples.length ? summarizeSamples(samples) : {}) });
  }, 3000);
  // Called by the viewer after each frame it receives is ready to show.
  return function sample() {
    if (done) return;
    calls++;
    const now = Date.now();
    rg.drawImage(source(), 0, 0, BITS * CELL, STRIP_H, 0, 0, BITS * CELL, STRIP_H);
    const t = decodeStrip(rg.getImageData(0, 0, BITS * CELL, STRIP_H).data, BITS * CELL);
    if (t < 0) misses++;
    if (t < 0 || t === last) return;
    last = t;
    const ms = elapsed(t, now);
    if (ms < 2000) samples.push(ms);
    if (samples.length >= target) {
      done = true;
      report(summarizeSamples(samples));
    }
  };
}
