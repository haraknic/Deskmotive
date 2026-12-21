// Host dashboard: polls /api/host/state (loopback only) once a second.
const $ = (id) => document.getElementById(id);
let selectedURL = 0;
let lastDisplaysKey = "";

function fmtKbps(k) {
  return k >= 1000 ? `${(k / 1000).toFixed(1)} Mb/s` : `${k.toFixed(0)} kb/s`;
}

function renderURLs(s) {
  if (!s.urls?.length) {
    $("url").textContent = `No network found. Is Wi-Fi or Ethernet connected?`;
    $("url").removeAttribute("href");
    $("qr").hidden = true;
    return;
  }
  selectedURL = Math.min(selectedURL, s.urls.length - 1);
  const url = s.urls[selectedURL];
  if ($("url").textContent !== url) {
    $("url").textContent = url;
    $("url").href = url;
    $("qr").src = `api/host/qr.png?i=${selectedURL}&v=${Date.now()}`;
  }
  $("qr").hidden = false;
  const alt = $("url-alt");
  alt.replaceChildren();
  if (s.urls.length > 1) {
    alt.append("Other addresses: ");
    s.urls.forEach((u, i) => {
      if (i === selectedURL) return;
      const b = document.createElement("button");
      b.type = "button";
      b.textContent = u.replace(/^http:\/\//, "").replace(/\/$/, "");
      b.onclick = () => { selectedURL = i; refresh(); };
      alt.append(b);
    });
  }
}

function renderDisplays(s) {
  const key = JSON.stringify([s.displays, s.display]);
  if (key === lastDisplaysKey) return;
  lastDisplaysKey = key;
  const box = $("monitors");
  box.replaceChildren();
  const ds = s.displays ?? [];
  if (!ds.length) {
    box.textContent = "No displays detected.";
    return;
  }
  const minX = Math.min(...ds.map((d) => d.x));
  const minY = Math.min(...ds.map((d) => d.y));
  const maxX = Math.max(...ds.map((d) => d.x + d.width));
  const maxY = Math.max(...ds.map((d) => d.y + d.height));
  const pad = 16;
  const bw = box.clientWidth - pad * 2;
  const bh = box.clientHeight - pad * 2;
  const scale = Math.min(bw / (maxX - minX), bh / (maxY - minY));
  const offX = pad + (bw - (maxX - minX) * scale) / 2;
  const offY = pad + (bh - (maxY - minY) * scale) / 2;
  for (const d of ds) {
    const el = document.createElement("button");
    el.type = "button";
    el.className = "monitor" + (d.index === s.display ? " active" : "");
    el.setAttribute("role", "radio");
    el.setAttribute("aria-checked", String(d.index === s.display));
    el.style.left = `${offX + (d.x - minX) * scale + 3}px`;
    el.style.top = `${offY + (d.y - minY) * scale + 3}px`;
    el.style.width = `${d.width * scale - 6}px`;
    el.style.height = `${d.height * scale - 6}px`;
    el.innerHTML = `<span><b>${d.index + 1}</b>${d.width}×${d.height}${d.primary ? "<br>primary" : ""}</span>`;
    el.onclick = () => choose(d.index);
    box.append(el);
  }
}

const ACTION_HEADERS = { "content-type": "application/json", "x-deskmotive": "1" };

async function choose(index) {
  await fetch("api/host/display", { method: "POST", headers: ACTION_HEADERS, body: JSON.stringify({ index }) });
  refresh();
}

$("btn-stop").addEventListener("click", async () => {
  if (!confirm("Stop Deskmotive? Connected viewers will be disconnected.")) return;
  await fetch("api/host/quit", { method: "POST", headers: ACTION_HEADERS }).catch(() => {});
  document.body.classList.add("stopped");
  $("live").textContent = "Stopped. You can close this tab.";
  $("live").classList.remove("on");
  clearInterval(timer);
});

function renderViewers(s) {
  const vs = s.viewers ?? [];
  $("viewers").hidden = vs.length === 0;
  $("no-viewers").hidden = vs.length !== 0;
  const live = $("live");
  live.classList.toggle("on", vs.length > 0);
  live.textContent = vs.length ? `Streaming to ${vs.length} viewer${vs.length > 1 ? "s" : ""}` : "Waiting for a viewer";
  const body = $("viewers").tBodies[0];
  body.replaceChildren(...vs.map((v) => {
    const tr = document.createElement("tr");
    for (const cell of [v.id, v.remote, v.fps.toFixed(0), `${v.latencyMs.toFixed(0)} ms`, fmtKbps(v.kbps), `${v.encodeMs.toFixed(1)} ms`, v.backend]) {
      const td = document.createElement("td");
      td.textContent = cell;
      tr.append(td);
    }
    return tr;
  }));
}

// ---------- updates ----------

let loadedVersion = "";
let installing = false;

function renderUpdate(u) {
  const box = $("update");
  const chip = $("version");
  chip.title = u?.state === "up-to-date" ? "Up to date" : "";
  const show = u && !["disabled", "idle", "checking", "up-to-date"].includes(u.state);
  box.hidden = !show && !installing;
  if (!show) return;
  const v = u.latest ? `v${u.latest}` : "";
  const notes = $("update-notes");
  notes.hidden = !u.notesUrl;
  if (u.notesUrl) notes.href = u.notesUrl;
  $("update-bar").hidden = u.state !== "downloading";
  $("update-fill").style.width = `${Math.round((u.progress || 0) * 100)}%`;
  $("update-install").hidden = u.state !== "ready";
  $("update-retry").hidden = u.state !== "error";
  box.dataset.state = u.state;
  const text = {
    downloading: [`Downloading Deskmotive ${v}…`, `${Math.round((u.progress || 0) * 100)}%, in the background. You can keep streaming.`],
    ready: [`Deskmotive ${v} is ready to install`, "Downloaded and verified. Viewers reconnect by themselves after the restart."],
    installing: [`Installing Deskmotive ${v}…`, u.kind === "installer" ? "Approve the Windows prompt. Deskmotive restarts when it is done." : "Deskmotive restarts in a moment."],
    available: [`Deskmotive ${v} is available`, "This copy cannot update itself. Download the new version from the release page."],
    error: [u.latest ? `Could not update to ${v}` : "Could not check for updates", u.error || ""],
  }[u.state] || ["", ""];
  $("update-title").textContent = text[0];
  $("update-detail").textContent = text[1];
}

$("update-install").addEventListener("click", async () => {
  $("update-install").disabled = true;
  const res = await fetch("api/host/update/install", { method: "POST", headers: ACTION_HEADERS }).catch(() => null);
  $("update-install").disabled = false;
  if (res?.ok) {
    installing = true;
    $("update-title").textContent = "Installing…";
    $("update-detail").textContent = "Deskmotive restarts in a moment. This page reloads by itself.";
    $("update-install").hidden = true;
  } else {
    $("update-detail").textContent = res ? await res.text() : "The host did not answer.";
  }
});

$("update-retry").addEventListener("click", () => {
  fetch("api/host/update/check", { method: "POST", headers: ACTION_HEADERS }).catch(() => {});
});

async function refresh() {
  let s;
  try {
    s = await (await fetch("api/host/state", { cache: "no-store" })).json();
  } catch {
    $("live").textContent = installing ? "Restarting with the new version…" : "Host stopped";
    $("live").classList.remove("on");
    return;
  }
  // A different version answering means an update just finished.
  if (loadedVersion && s.version !== loadedVersion) {
    location.reload();
    return;
  }
  loadedVersion = s.version;
  renderUpdate(s.update);
  $("version").textContent = `v${s.version}`;
  $("code-wrap").hidden = !s.authRequired;
  const tlsNote = $("tls-note");
  if (s.tls) {
    tlsNote.className = "tls-note on";
    tlsNote.textContent = "";
    const head = document.createElement("strong");
    head.textContent = "Encrypted (TLS). ";
    const fp = document.createElement("code");
    fp.textContent = s.fingerprint;
    tlsNote.append(head, "The first visit shows a certificate warning, because the certificate is self-signed. To be sure it is this PC, check the certificate's SHA-256 fingerprint in the browser matches: ", fp);
  } else {
    tlsNote.className = "tls-note off";
    tlsNote.textContent = "Not encrypted (--no-tls): anyone on this network can watch the stream.";
  }
  $("code").textContent = s.code.replace(/(\d{3})(?=\d)/g, "$1 ");
  renderURLs(s);
  renderDisplays(s);
  renderViewers(s);
}

addEventListener("resize", () => { lastDisplaysKey = ""; refresh(); });
refresh();
const timer = setInterval(refresh, 1000);
