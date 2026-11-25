import type { LiveEvent } from "../api/types";

export type LiveStatus = "connecting" | "live" | "offline";

export interface PollResult {
  events: LiveEvent[];
  resync_required: boolean;
  seq: number;
}

export interface LiveOptions {
  /** Subprotocol carrying the credential: "bearer.<jwt>" or "device.<token>". */
  protocolAuth: () => string | null;
  /** HTTP fallback while the socket is down (GET /api/v1/events?since=). */
  poll: (since: number | null) => Promise<PollResult>;
  onEvent: (e: LiveEvent) => void;
  /** Events were missed beyond the replay window: reload the snapshot. */
  onResync: () => void;
  onStatus?: (status: LiveStatus, lastLiveAt: number | null) => void;
  /** Close code 4002: refresh the credential. Resolve true to reconnect, false to stop. */
  onAuthExpired?: () => Promise<boolean>;
  url?: string;
  WebSocketImpl?: typeof WebSocket;
}

const PING_EVERY = 20_000;
const SILENT_LIMIT = 45_000;
const POLL_EVERY = 10_000;
const MAX_BACKOFF = 30_000;

const CLOSE_AUTH_EXPIRED = 4002;
const CLOSE_RESUBSCRIBE = 4003;

/**
 * Live updates over WebSocket, falling back to polling every 10 s (PRD 5.6). Events are hints: the
 * client applies each seq at most once, in order, and asks for a snapshot reload when it can't
 * replay what it missed.
 */
export class LiveClient {
  private ws: WebSocket | null = null;
  private since: number | null = null;
  private stopped = true;
  private attempts = 0;
  private status: LiveStatus = "connecting";
  private lastLiveAt: number | null = null;
  private lastMessageAt = 0;
  private reconnectTimer: ReturnType<typeof setTimeout> | null = null;
  private pingTimer: ReturnType<typeof setInterval> | null = null;
  private pollTimer: ReturnType<typeof setInterval> | null = null;
  private polling = false;

  constructor(private readonly opts: LiveOptions) {}

  /** Start from a snapshot's cursor (its seq), or null to receive only what happens from now on. */
  start(since: number | null): void {
    this.since = since;
    this.stopped = false;
    this.connect();
  }

  stop(): void {
    this.stopped = true;
    this.clearTimers();
    const ws = this.ws;
    this.ws = null;
    if (ws && ws.readyState <= 1) ws.close(1000);
  }

  /** After reloading a snapshot, continue from its cursor. */
  setCursor(seq: number): void {
    if (this.since === null || seq > this.since) this.since = seq;
  }

  get cursor(): number | null {
    return this.since;
  }

  private setStatus(s: LiveStatus): void {
    if (s === "live") this.lastLiveAt = Date.now();
    if (s !== this.status || s === "live") {
      this.status = s;
      this.opts.onStatus?.(s, this.lastLiveAt);
    }
  }

  private wsURL(): string {
    if (this.opts.url) return this.opts.url;
    const loc = globalThis.location;
    const proto = loc.protocol === "https:" ? "wss:" : "ws:";
    return `${proto}//${loc.host}/ws`;
  }

  private connect(): void {
    if (this.stopped) return;
    const auth = this.opts.protocolAuth();
    if (!auth) {
      this.setStatus("offline");
      return;
    }
    const url = this.wsURL() + (this.since === null ? "" : `?since=${this.since}`);
    const WS = this.opts.WebSocketImpl ?? WebSocket;
    let ws: WebSocket;
    try {
      ws = new WS(url, ["cronphi.v1", auth]);
    } catch {
      this.scheduleReconnect();
      return;
    }
    this.ws = ws;
    this.lastMessageAt = Date.now();
    ws.onmessage = (m) => {
      if (this.ws !== ws) return;
      this.lastMessageAt = Date.now();
      this.handle(typeof m.data === "string" ? m.data : "");
    };
    ws.onclose = (e) => {
      if (this.ws !== ws) return;
      this.ws = null;
      this.onClosed(e.code);
    };
    ws.onerror = () => {
      /* onclose follows */
    };
    this.clearPing();
    this.pingTimer = setInterval(() => this.heartbeat(ws), PING_EVERY);
  }

  private heartbeat(ws: WebSocket): void {
    if (this.ws !== ws) return;
    if (Date.now() - this.lastMessageAt > SILENT_LIMIT) {
      // Browsers hide WebSocket pings from JS, so liveness is our own ping/pong.
      this.ws = null;
      ws.close(4000);
      this.onClosed(4000);
      return;
    }
    if (ws.readyState === 1) ws.send('{"type":"ping"}');
  }

  private handle(raw: string): void {
    let msg: { type?: string; seq?: number } & Partial<LiveEvent>;
    try {
      msg = JSON.parse(raw);
    } catch {
      return;
    }
    switch (msg.type) {
      case "ready":
        this.attempts = 0;
        this.stopPolling();
        if (typeof msg.seq === "number") this.setCursor(msg.seq);
        this.setStatus("live");
        return;
      case "resync_required":
        if (typeof msg.seq === "number") this.since = msg.seq;
        this.opts.onResync();
        return;
      case "pong":
        return;
    }
    this.apply(msg as LiveEvent);
  }

  private apply(e: LiveEvent): void {
    if (typeof e.seq !== "number" || !e.type) return;
    if (this.since !== null && e.seq <= this.since) return; // already applied
    this.since = e.seq;
    this.opts.onEvent(e);
  }

  private onClosed(code: number): void {
    this.clearPing();
    if (this.stopped) return;
    this.setStatus("offline");
    if (code === CLOSE_AUTH_EXPIRED && this.opts.onAuthExpired) {
      void this.opts.onAuthExpired().then((ok) => {
        if (ok) this.connect();
        else this.stop();
      });
      return;
    }
    if (code === CLOSE_RESUBSCRIBE) {
      this.connect(); // our topics changed; replay from the cursor right away
      return;
    }
    this.startPolling();
    this.scheduleReconnect();
  }

  private scheduleReconnect(): void {
    if (this.stopped || this.reconnectTimer) return;
    const delay = Math.min(MAX_BACKOFF, 1000 * 2 ** this.attempts) * (0.75 + Math.random() * 0.5);
    this.attempts++;
    this.reconnectTimer = setTimeout(() => {
      this.reconnectTimer = null;
      this.connect();
    }, delay);
  }

  private startPolling(): void {
    if (this.pollTimer || this.stopped) return;
    const tick = async () => {
      if (this.polling || this.status === "live") return;
      this.polling = true;
      try {
        const r = await this.opts.poll(this.since);
        if (r.resync_required) {
          this.since = r.seq;
          this.opts.onResync();
        } else {
          for (const e of r.events) this.apply(e);
          this.setCursor(r.seq);
        }
      } catch {
        /* still offline */
      } finally {
        this.polling = false;
      }
    };
    this.pollTimer = setInterval(() => void tick(), POLL_EVERY);
  }

  private stopPolling(): void {
    if (this.pollTimer) clearInterval(this.pollTimer);
    this.pollTimer = null;
  }

  private clearPing(): void {
    if (this.pingTimer) clearInterval(this.pingTimer);
    this.pingTimer = null;
  }

  private clearTimers(): void {
    this.clearPing();
    this.stopPolling();
    if (this.reconnectTimer) clearTimeout(this.reconnectTimer);
    this.reconnectTimer = null;
  }
}
