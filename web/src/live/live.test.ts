import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { LiveClient, type LiveOptions } from "./live";
import type { LiveEvent } from "../api/types";

class FakeWS {
  static all: FakeWS[] = [];
  readyState = 1;
  sent: string[] = [];
  onmessage: ((m: { data: string }) => void) | null = null;
  onclose: ((e: { code: number }) => void) | null = null;
  onerror: (() => void) | null = null;
  constructor(
    readonly url: string,
    readonly protocols: string[],
  ) {
    FakeWS.all.push(this);
  }
  send(s: string) {
    this.sent.push(s);
  }
  close(code = 1000) {
    this.readyState = 3;
    this.onclose?.({ code });
  }
  emit(obj: unknown) {
    this.onmessage?.({ data: JSON.stringify(obj) });
  }
  serverClose(code: number) {
    this.readyState = 3;
    this.onclose?.({ code });
  }
}

const ev = (seq: number, type = "menu.updated"): LiveEvent => ({ type, seq, topic: "t", data: {}, ts: "" });
const last = () => FakeWS.all[FakeWS.all.length - 1]!;

function make(extra: Partial<LiveOptions> = {}) {
  const events: number[] = [];
  const resyncs: number[] = [];
  const opts: LiveOptions = {
    protocolAuth: () => "device.gst_abc",
    poll: vi.fn(async () => ({ events: [], resync_required: false, seq: 0 })),
    onEvent: (e) => events.push(e.seq),
    onResync: () => resyncs.push(1),
    url: "ws://test/ws",
    WebSocketImpl: FakeWS as unknown as typeof WebSocket,
    ...extra,
  };
  return { client: new LiveClient(opts), events, resyncs, opts };
}

beforeEach(() => {
  FakeWS.all = [];
  vi.useFakeTimers();
});
afterEach(() => vi.useRealTimers());

describe("LiveClient", () => {
  it("connects with the subprotocol credential and the snapshot cursor", () => {
    const { client } = make();
    client.start(41);
    expect(last().url).toBe("ws://test/ws?since=41");
    expect(last().protocols).toEqual(["cronphi.v1", "device.gst_abc"]);
  });

  it("applies each seq once, in order, and ignores replays at or below the cursor", () => {
    const { client, events } = make();
    client.start(10);
    last().emit(ev(9));
    last().emit(ev(11));
    last().emit(ev(11));
    last().emit({ type: "ready", seq: 11 });
    last().emit(ev(12));
    expect(events).toEqual([11, 12]);
    expect(client.cursor).toBe(12);
  });

  it("reconnects immediately with since after 4003 (subscriptions changed)", () => {
    const { client } = make();
    client.start(5);
    last().emit(ev(7, "subscriptions.changed"));
    last().serverClose(4003);
    expect(FakeWS.all).toHaveLength(2);
    expect(last().url).toBe("ws://test/ws?since=7");
  });

  it("refreshes the credential on 4002 and stops if that fails", async () => {
    const onAuthExpired = vi.fn(async () => false);
    const { client } = make({ onAuthExpired });
    client.start(1);
    last().serverClose(4002);
    await vi.runAllTimersAsync();
    expect(onAuthExpired).toHaveBeenCalledOnce();
    expect(FakeWS.all).toHaveLength(1);
    client.stop();
  });

  it("asks for a snapshot reload on resync_required", () => {
    const { client, resyncs } = make();
    client.start(1);
    last().emit({ type: "resync_required", seq: 900 });
    expect(resyncs).toHaveLength(1);
    expect(client.cursor).toBe(900);
  });

  it("polls every 10 s while disconnected and backs off between reconnects", async () => {
    const poll = vi.fn(async () => ({ events: [ev(3), ev(4)], resync_required: false, seq: 4 }));
    const { client, events } = make({ poll });
    client.start(2);
    last().serverClose(1006);
    await vi.advanceTimersByTimeAsync(10_000);
    expect(poll).toHaveBeenCalledWith(2);
    expect(events).toEqual([3, 4]);
    expect(FakeWS.all.length).toBeGreaterThan(1); // reconnect attempted after ~1 s
    expect(last().url).toContain("since=");
    client.stop();
  });

  it("closes a silent socket and reconnects (browsers hide pings from JS)", async () => {
    const { client } = make();
    client.start(0);
    const first = last();
    await vi.advanceTimersByTimeAsync(20_000);
    expect(first.sent).toContain('{"type":"ping"}');
    await vi.advanceTimersByTimeAsync(40_000); // silent for 60 s > 45 s limit
    expect(first.readyState).toBe(3);
    await vi.advanceTimersByTimeAsync(1_500); // first reconnect after ~1 s backoff
    expect(FakeWS.all.length).toBeGreaterThan(1);
    client.stop();
  });
});
