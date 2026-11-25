import { useEffect, useRef, useState } from "react";
import type { LiveEvent } from "../api/types";
import { LiveClient, type LiveStatus, type PollResult } from "./live";

export interface UseLiveArgs {
  enabled: boolean;
  protocolAuth: () => string | null;
  poll: (since: number | null) => Promise<PollResult>;
  /** Cursor of the snapshot the screen loaded (null: only new events). */
  since: number | null;
  onEvent: (e: LiveEvent) => void;
  onResync: () => void;
  onAuthExpired?: () => Promise<boolean>;
}

/** Keeps one live connection for the screen's lifetime and reports its status. */
export function useLive(args: UseLiveArgs): { status: LiveStatus; lastLiveAt: number | null } {
  const ref = useRef(args);
  ref.current = args;
  const [state, setState] = useState<{ status: LiveStatus; lastLiveAt: number | null }>({ status: "connecting", lastLiveAt: null });
  const clientRef = useRef<LiveClient | null>(null);

  useEffect(() => {
    if (!args.enabled) return;
    const c = new LiveClient({
      protocolAuth: () => ref.current.protocolAuth(),
      poll: (s) => ref.current.poll(s),
      onEvent: (e) => ref.current.onEvent(e),
      onResync: () => ref.current.onResync(),
      onAuthExpired: () => (ref.current.onAuthExpired ? ref.current.onAuthExpired() : Promise.resolve(false)),
      onStatus: (status, lastLiveAt) => setState({ status, lastLiveAt }),
    });
    clientRef.current = c;
    c.start(ref.current.since);
    return () => {
      c.stop();
      clientRef.current = null;
    };
  }, [args.enabled]);

  // A reloaded snapshot moves the cursor forward.
  useEffect(() => {
    if (args.since !== null && clientRef.current) clientRef.current.setCursor(args.since);
  }, [args.since]);

  return state;
}

/** Debounces bursts of events into one reload. */
export function useDebounced(fn: () => void, ms = 250): () => void {
  const fnRef = useRef(fn);
  fnRef.current = fn;
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null);
  useEffect(() => () => {
    if (timer.current) clearTimeout(timer.current);
  }, []);
  return useRef(() => {
    if (timer.current) clearTimeout(timer.current);
    timer.current = setTimeout(() => fnRef.current(), ms);
  }).current;
}
