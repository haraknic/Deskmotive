import {
  MSG_FRAME, MSG_CURSOR, parseFrame, parseCursor, messageType, mimeForCodec,
  fitRect, codeFromHash, backoffMs,
} from "./protocol.js";

const $ = (id) => document.getElementById(id);
const canvas = $("screen");
// desynchronized: lets Chromium skip the compositor queue (lower latency).
const ctx = canvas.getContext("2d", { alpha: false, desynchronized: true });
const cursorEl = $("cursor");

const state = {
  ws: null,
  code: "",
  width: 0,
  height: 0,
  attempt: 0,
  leaving: false,
  streaming: false,
  fit: { x: 0, y: 0, w: 0, h: 0, scale: 0 },
  cursor: { x: 0, y: 0, shape: "arrow", visible: false },
  drawChain: Promise.resolve(),
  decodeMs: 0,
  wakeLock: null,
};

// ---------- UI helpers ----------

function setStatus(text, tone = "") {
  const el = $("status");
  el.textContent = text;
  el.dataset.tone = tone;
}

function showCard(show) {
  $("connect").classList.toggle("gone", !show);
}

function showPairForm(error = "") {
  showCard(true);
  $("pair-form").hidden = false;
  $("btn-reconnect").hidden = true;
  setStatus(error || "Enter the code shown on the host.", error ? "error" : "");
  const input = $("code");
  input.value = "";
  input.focus();
}

function setStreaming(on) {
  state.streaming = on;
  document.body.classList.toggle("streaming", on);
  showCard(!on);
  if (on) {
    $("pair-form").hidden = true;
    requestWakeLock();
    pokeToolbar();
  } else {
    cursorEl.hidden = true;
  }
}

// ---------- connection ----------

async function boot() {
  state.leaving = false;
  $("btn-reconnect").hidden = true;
  let info;
  try {
    const res = await fetch("api/info", { cache: "no-store" });
    info = await res.json();
  } catch {
    setStatus("Can't reach the host. Retrying…", "warn");
    return retry();
  }
  $("version").textContent = `v${info.version}`;
  state.code = codeFromHash(location.hash) || sessionStorage.getItem("dm-code") || "";
  if (location.hash) history.replaceState(null, "", location.pathname);
  if (info.authRequired) {
    if (!state.code) return showPairForm();
    if (!(await pair(state.code))) return;
  }
  connect();
}

async function pair(code) {
  setStatus("Pairing…");
  let res;
  try {
    res = await fetch("api/pair", {
      method: "POST",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({ code }),
    });
  } catch {
    setStatus("Can't reach the host. Retrying…", "warn");
    retry();
    return false;
  }
  if (res.ok) {
    sessionStorage.setItem("dm-code", code);
    state.code = code;
    return true;
  }
  sessionStorage.removeItem("dm-code");
  showPairForm(res.status === 429
    ? "Too many wrong codes. Wait a minute and try again."
    : "That code didn't match. Check the host window.");
  return false;
}

function retry() {
  state.attempt++;
  setTimeout(boot, backoffMs(state.attempt));
}

function connect() {
  const proto = location.protocol === "https:" ? "wss" : "ws";
  const ws = new WebSocket(`${proto}://${location.host}/ws?code=${encodeURIComponent(state.code)}`);
  ws.binaryType = "arraybuffer";
  state.ws = ws;
  setStatus("Connecting…");

  ws.onopen = () => {
    state.attempt = 0;
    setStatus("Connected. Waiting for the first frame…", "ok");
  };
  ws.onmessage = (ev) => {
    if (typeof ev.data === "string") onControl(JSON.parse(ev.data));
    else onBinary(ev.data);
  };
  ws.onclose = () => {
    if (state.ws !== ws) return;
    state.ws = null;
    setStreaming(false);
    if (state.leaving) {
      setStatus("Disconnected.");
      $("btn-reconnect").hidden = false;
      return;
    }
    setStatus("Connection lost. Reconnecting…", "warn");
    retry();
  };
}

function send(msg) {
  if (state.ws?.readyState === WebSocket.OPEN) state.ws.send(JSON.stringify(msg));
}

// ---------- messages ----------

function onControl(msg) {
  if (msg.type === "hello") {
    state.width = msg.width;
    state.height = msg.height;
    canvas.width = msg.width;
    canvas.height = msg.height;
    ctx.fillStyle = "#000";
    ctx.fillRect(0, 0, msg.width, msg.height);
    $("res").textContent = `Display ${msg.display + 1} · ${msg.width}×${msg.height}`;
    layout();
  } else if (msg.type === "stats") {
    $("s-fps").textContent = msg.fps.toFixed(0);
    $("s-lat").textContent = `${msg.latencyMs.toFixed(0)} ms`;
    $("s-kbps").textContent = msg.kbps >= 1000 ? `${(msg.kbps / 1000).toFixed(1)} Mb/s` : `${msg.kbps.toFixed(0)} kb/s`;
    $("s-enc").textContent = `${msg.encodeMs.toFixed(1)} ms`;
    $("s-dec").textContent = `${state.decodeMs.toFixed(1)} ms`;
  }
}

function onBinary(buf) {
  const type = messageType(buf);
  if (type === MSG_FRAME) onFrame(buf);
  else if (type === MSG_CURSOR) onCursor(parseCursor(buf));
}

function onFrame(buf) {
  const frame = parseFrame(buf);
  const t0 = performance.now();
  // Decode every tile in parallel (off the main thread), but paint frames
  // strictly in arrival order, all tiles of a frame at once: no tearing.
  const decoded = Promise.all(frame.tiles.map((t) =>
    createImageBitmap(new Blob([t.data], { type: mimeForCodec(t.codec) }))
      .then((bmp) => ({ t, bmp }))));
  state.drawChain = state.drawChain.then(async () => {
    let items;
    try {
      items = await decoded;
    } catch (err) {
      console.warn("deskmotive: tile decode failed, requesting keyframe", err);
      send({ type: "keyframe" });
      send({ type: "ack", id: frame.id });
      return;
    }
    for (const { t, bmp } of items) {
      ctx.drawImage(bmp, t.x, t.y);
      bmp.close();
    }
    state.decodeMs = state.decodeMs ? state.decodeMs * 0.85 + (performance.now() - t0) * 0.15 : performance.now() - t0;
    send({ type: "ack", id: frame.id, ts: frame.ts });
    if (!state.streaming) setStreaming(true);
  });
}

// ---------- remote cursor ----------

const CURSORS = {
  arrow: { hx: 3, hy: 2, svg: '<path d="M3 2v22l6-6 4 9 4-2-4-8.5h8.5z" fill="#fff" stroke="#000" stroke-width="1.6" stroke-linejoin="round"/>' },
  text: { hx: 16, hy: 16, svg: '<path d="M11 5h4l1 1 1-1h4M16 6v20M11 27h4l1-1 1 1h4" fill="none" stroke="#000" stroke-width="4" stroke-linecap="round"/><path d="M11 5h4l1 1 1-1h4M16 6v20M11 27h4l1-1 1 1h4" fill="none" stroke="#fff" stroke-width="1.8" stroke-linecap="round"/>' },
  hand: { hx: 12, hy: 3, svg: '<path d="M10 4.5a2 2 0 0 1 4 0V14l1-.2V11a2 2 0 0 1 4 .2v3l1 .1V13a2 2 0 0 1 4 .3V20c0 5-3 9-8 9h-1.5c-3 0-5-1.6-6.7-4.2L4.5 19a2 2 0 0 1 3.3-2.3L10 19.5z" fill="#fff" stroke="#000" stroke-width="1.6" stroke-linejoin="round"/>' },
  wait: { hx: 3, hy: 2, svg: '<path d="M3 2v22l6-6 4 9 4-2-4-8.5h8.5z" fill="#fff" stroke="#000" stroke-width="1.6" stroke-linejoin="round"/><circle cx="24" cy="24" r="5" fill="none" stroke="#000" stroke-width="3.5"/><circle cx="24" cy="24" r="5" fill="none" stroke="#ff7a45" stroke-width="2" stroke-dasharray="20 12"/>' },
  "ew-resize": { hx: 16, hy: 16, svg: '<path d="M3 16l6-6v4h14v-4l6 6-6 6v-4H9v4z" fill="#fff" stroke="#000" stroke-width="1.6" stroke-linejoin="round"/>' },
  "ns-resize": { hx: 16, hy: 16, svg: '<path d="M16 3l6 6h-4v14h4l-6 6-6-6h4V9h-4z" fill="#fff" stroke="#000" stroke-width="1.6" stroke-linejoin="round"/>' },
  "nwse-resize": { hx: 16, hy: 16, svg: '<g transform="rotate(45 16 16)"><path d="M3 16l6-6v4h14v-4l6 6-6 6v-4H9v4z" fill="#fff" stroke="#000" stroke-width="1.6" stroke-linejoin="round"/></g>' },
  "nesw-resize": { hx: 16, hy: 16, svg: '<g transform="rotate(-45 16 16)"><path d="M3 16l6-6v4h14v-4l6 6-6 6v-4H9v4z" fill="#fff" stroke="#000" stroke-width="1.6" stroke-linejoin="round"/></g>' },
  move: { hx: 16, hy: 16, svg: '<path d="M16 2l5 5h-3.5v7.5H25V11l5 5-5 5v-3.5h-7.5V25H21l-5 5-5-5h3.5v-7.5H7V21l-5-5 5-5v3.5h7.5V7H11z" fill="#fff" stroke="#000" stroke-width="1.4" stroke-linejoin="round"/>' },
  crosshair: { hx: 16, hy: 16, svg: '<path d="M16 3v26M3 16h26" stroke="#000" stroke-width="3.5"/><path d="M16 3v26M3 16h26" stroke="#fff" stroke-width="1.5"/>' },
  "not-allowed": { hx: 16, hy: 16, svg: '<circle cx="16" cy="16" r="10" fill="none" stroke="#000" stroke-width="5"/><circle cx="16" cy="16" r="10" fill="none" stroke="#fff" stroke-width="2.5"/><path d="M9 9l14 14" stroke="#000" stroke-width="5"/><path d="M9 9l14 14" stroke="#fff" stroke-width="2.5"/>' },
};

let cursorShape = "";

function onCursor(c) {
  state.cursor = c;
  if (c.shape !== cursorShape) {
    const def = CURSORS[c.shape] ?? CURSORS.arrow;
    cursorEl.innerHTML = `<svg viewBox="0 0 32 32" width="32" height="32" aria-hidden="true">${def.svg}</svg>`;
    cursorShape = c.shape;
  }
  placeCursor();
}

function placeCursor() {
  const c = state.cursor;
  const f = state.fit;
  cursorEl.hidden = !(c.visible && state.streaming && f.scale > 0);
  if (cursorEl.hidden) return;
  const def = CURSORS[c.shape] ?? CURSORS.arrow;
  const size = Math.max(0.6, f.scale);
  const x = f.x + c.x * f.scale - def.hx * size;
  const y = f.y + c.y * f.scale - def.hy * size;
  cursorEl.style.transform = `translate3d(${x}px, ${y}px, 0) scale(${size})`;
}

// ---------- layout ----------

function layout() {
  const f = fitRect(state.width, state.height, window.innerWidth, window.innerHeight);
  state.fit = f;
  Object.assign(canvas.style, {
    width: `${f.w}px`,
    height: `${f.h}px`,
    left: `${f.x}px`,
    top: `${f.y}px`,
  });
  placeCursor();
}

addEventListener("resize", layout);

// ---------- controls ----------

let toolbarTimer = 0;
function pokeToolbar() {
  document.body.classList.add("show-toolbar");
  document.body.classList.remove("idle");
  clearTimeout(toolbarTimer);
  toolbarTimer = setTimeout(() => {
    if (!state.streaming) return;
    if ($("toolbar").matches(":hover")) return pokeToolbar();
    document.body.classList.remove("show-toolbar");
    document.body.classList.add("idle");
  }, 2500);
}
addEventListener("pointermove", pokeToolbar);

async function toggleFullscreen() {
  try {
    if (document.fullscreenElement) await document.exitFullscreen();
    else await document.documentElement.requestFullscreen({ navigationUI: "hide" });
  } catch (err) {
    console.warn("deskmotive: fullscreen refused", err);
  }
}

function toggleStats() {
  $("hud").hidden = !$("hud").hidden;
}

$("btn-full").addEventListener("click", toggleFullscreen);
$("btn-stats").addEventListener("click", toggleStats);
$("btn-leave").addEventListener("click", () => {
  state.leaving = true;
  state.ws?.close(1000, "viewer left");
});
$("btn-reconnect").addEventListener("click", boot);
canvas.addEventListener("dblclick", toggleFullscreen);
document.addEventListener("fullscreenchange", layout);

addEventListener("keydown", (ev) => {
  if (ev.target instanceof HTMLInputElement) return;
  if (ev.key === "f" || ev.key === "F") toggleFullscreen();
  else if (ev.key === "s" || ev.key === "S") toggleStats();
});

$("pair-form").addEventListener("submit", async (ev) => {
  ev.preventDefault();
  const code = $("code").value.trim();
  if (!code) return;
  if (await pair(code)) {
    $("pair-form").hidden = true;
    connect();
  }
});

// Keep the laptop screen awake while streaming (secure contexts only; on
// plain-HTTP LAN pages browsers refuse, so we fail quietly).
async function requestWakeLock() {
  try {
    if (!state.wakeLock && "wakeLock" in navigator) {
      state.wakeLock = await navigator.wakeLock.request("screen");
      state.wakeLock.addEventListener("release", () => { state.wakeLock = null; });
    }
  } catch { /* not available */ }
}
document.addEventListener("visibilitychange", () => {
  if (document.visibilityState === "visible" && state.streaming) {
    requestWakeLock();
    send({ type: "keyframe" });
  }
});

boot();
