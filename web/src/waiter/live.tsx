import { createContext, useContext, useEffect, useMemo, useRef, type ReactNode } from "react";
import type { LiveEvent } from "../api/types";
import { alertTone } from "../lib/alert";
import type { LiveStatus } from "../live/live";
import { useLive } from "../live/useLive";
import { waiterApi } from "./api";
import { useAuth } from "./auth";

type Listener = { onEvent: (e: LiveEvent) => void; onResync: () => void };

interface StaffLive {
  status: LiveStatus;
  lastLiveAt: number | null;
  subscribe: (l: Listener) => () => void;
}

const Ctx = createContext<StaffLive | null>(null);

/**
 * One live connection per waiter device, shared by every screen. It also raises the alerts a waiter
 * must notice wherever they are (W-31, W-22, 10.3): ready items, seat requests, PIN lockouts, recalls.
 */
export function StaffLiveProvider({ children }: { children: ReactNode }) {
  const auth = useAuth();
  const api = useMemo(() => waiterApi(auth.api), [auth.api]);
  const listeners = useRef(new Set<Listener>());
  const live = useLive({
    enabled: true,
    protocolAuth: auth.protocolAuth,
    poll: api.poll,
    since: null,
    onEvent: (e) => {
      switch (e.type) {
        case "seat_request.created":
        case "service_request.created":
          alertTone("info");
          break;
        case "order_item.status_changed":
          if (e.data.status === "ready") alertTone("info"); // ready to serve, with vibration
          break;
        case "session.pin_locked":
        case "order.recalled":
          alertTone("urgent");
          break;
        case "session.pin_regenerated":
          if (e.data.automatic) alertTone("urgent");
          break;
      }
      listeners.current.forEach((l) => l.onEvent(e));
    },
    onResync: () => listeners.current.forEach((l) => l.onResync()),
    onAuthExpired: auth.refresh,
  });
  const value = useMemo<StaffLive>(
    () => ({
      status: live.status,
      lastLiveAt: live.lastLiveAt,
      subscribe: (l) => {
        listeners.current.add(l);
        return () => void listeners.current.delete(l);
      },
    }),
    [live.status, live.lastLiveAt],
  );
  return <Ctx.Provider value={value}>{children}</Ctx.Provider>;
}

/** Subscribes a screen to live events (as hints to reload its snapshot) and returns the status. */
export function useStaffEvents(onEvent: (e: LiveEvent) => void, onResync: () => void): LiveStatus {
  const c = useContext(Ctx);
  if (!c) throw new Error("useStaffEvents outside StaffLiveProvider");
  const ref = useRef({ onEvent, onResync });
  ref.current = { onEvent, onResync };
  const { subscribe } = c;
  useEffect(() => subscribe({ onEvent: (e) => ref.current.onEvent(e), onResync: () => ref.current.onResync() }), [subscribe]);
  return c.status;
}
