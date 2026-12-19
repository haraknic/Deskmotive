// Game mode: receive the host's hardware-encoded H.264 over WebRTC.
//
// WebRTC runs over UDP, so a lost packet is re-sent on its own instead of
// stalling the stream the way TCP does, and the browser decodes in hardware.
// Every buffer that could add delay is asked to stay at zero.

/** Whether this browser can receive H.264 over WebRTC at all. */
export function canPlayH264() {
  if (typeof RTCPeerConnection === "undefined" || typeof RTCRtpReceiver === "undefined") return false;
  const caps = RTCRtpReceiver.getCapabilities?.("video");
  if (!caps) return true; // cannot tell; try anyway
  return caps.codecs.some((c) => c.mimeType.toLowerCase() === "video/h264");
}

/** Summarize one getStats() report pair into per-second numbers. */
export function summarize(prev, cur, dtMs) {
  const d = (k) => (cur[k] ?? 0) - (prev?.[k] ?? 0);
  const frames = d("framesDecoded");
  const emitted = d("jitterBufferEmittedCount");
  return {
    fps: cur.framesPerSecond ?? (dtMs > 0 ? (frames * 1000) / dtMs : 0),
    kbps: dtMs > 0 ? (d("bytesReceived") * 8) / dtMs : 0,
    decodeMs: frames > 0 ? (d("totalDecodeTime") * 1000) / frames : 0,
    jitterMs: emitted > 0 ? (d("jitterBufferDelay") * 1000) / emitted : 0,
    lost: Math.max(0, d("packetsLost")),
  };
}

export class GameStream {
  /**
   * @param {{video: HTMLVideoElement, send: (msg: object) => void,
   *          onFirstFrame: () => void, onError: (message: string) => void}} opts
   */
  constructor(opts) {
    this.opts = opts;
    this.pc = null;
    this.prev = null;
    this.prevAt = 0;
    this.rtt = 0;
    this.displayMs = 0;
    this.closed = false;
  }

  async start() {
    const pc = new RTCPeerConnection({ bundlePolicy: "max-bundle", rtcpMuxPolicy: "require" });
    this.pc = pc;
    const tr = pc.addTransceiver("video", { direction: "recvonly" });
    const caps = RTCRtpReceiver.getCapabilities?.("video");
    if (caps && tr.setCodecPreferences) {
      const h264 = caps.codecs.filter((c) => c.mimeType.toLowerCase() === "video/h264");
      const rest = caps.codecs.filter((c) => /rtx|red|ulpfec/i.test(c.mimeType));
      if (h264.length) tr.setCodecPreferences([...h264, ...rest]);
    }
    this.tune(tr.receiver);

    pc.ontrack = (ev) => {
      this.tune(ev.receiver);
      const v = this.opts.video;
      v.srcObject = new MediaStream([ev.track]);
      v.play().catch(() => {});
      this.watchFrames(v);
    };
    pc.onconnectionstatechange = () => {
      if (pc.connectionState === "failed" && !this.closed) {
        this.opts.onError("The video connection failed. UDP may be blocked by a firewall on the host.");
      }
    };

    const offer = await pc.createOffer();
    await pc.setLocalDescription(offer);
    this.opts.send({ type: "webrtc-offer", sdp: pc.localDescription.sdp });
  }

  /** Ask every buffer to be as small as the browser allows. */
  tune(receiver) {
    try { if ("jitterBufferTarget" in receiver) receiver.jitterBufferTarget = 0; } catch { /* unsupported */ }
    try { if ("playoutDelayHint" in receiver) receiver.playoutDelayHint = 0; } catch { /* unsupported */ }
  }

  async answer(sdp) {
    if (this.pc) await this.pc.setRemoteDescription({ type: "answer", sdp });
  }

  watchFrames(v) {
    let first = true;
    const onFrame = (_now, meta) => {
      if (this.closed) return;
      if (first) {
        first = false;
        this.opts.onFirstFrame();
      }
      this.opts.onFrame?.();
      // receiveTime → expectedDisplayTime: decode plus the wait for the
      // next screen refresh, as the browser itself measures it.
      if (meta && meta.receiveTime && meta.expectedDisplayTime) {
        const ms = meta.expectedDisplayTime - meta.receiveTime;
        if (ms >= 0 && ms < 1000) this.displayMs = this.displayMs ? this.displayMs * 0.9 + ms * 0.1 : ms;
      }
      v.requestVideoFrameCallback(onFrame);
    };
    // requestVideoFrameCallback only fires while the page is being painted;
    // "playing" covers background tabs and browsers without it.
    v.addEventListener("playing", () => {
      if (first && !this.closed) {
        first = false;
        this.opts.onFirstFrame();
      }
    }, { once: true });
    if ("requestVideoFrameCallback" in v) v.requestVideoFrameCallback(onFrame);
  }

  /** Collect per-second stats; also reported to the host dashboard. */
  async stats() {
    if (!this.pc) return null;
    const report = await this.pc.getStats();
    let inbound = null;
    report.forEach((s) => {
      if (s.type === "inbound-rtp" && s.kind === "video") inbound = s;
      if (s.type === "candidate-pair" && s.nominated && s.currentRoundTripTime !== undefined) {
        this.rtt = s.currentRoundTripTime * 1000;
      }
    });
    if (!inbound) return null;
    const now = performance.now();
    const sum = summarize(this.prev, inbound, this.prevAt ? now - this.prevAt : 0);
    this.prev = inbound;
    this.prevAt = now;
    const out = { ...sum, rttMs: this.rtt, displayMs: this.displayMs };
    this.opts.send({
      type: "client-stats",
      stats: { rttMs: out.rttMs, jitterMs: out.jitterMs, decodeMs: out.decodeMs, displayMs: out.displayMs, fps: out.fps, lost: out.lost },
    });
    return out;
  }

  close() {
    this.closed = true;
    this.pc?.close();
    this.pc = null;
    const v = this.opts.video;
    v.srcObject = null;
  }
}
