import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { createClient, type ApiClient } from "../api/client";
import type { StaffLogin } from "../api/types";

// The access token lives only in memory; the 12 h refresh token is an httpOnly cookie the browser
// sends to /api/v1/staff/auth/refresh (10.2). A reload therefore re-authenticates via refresh.

interface AuthState {
  staff: StaffLogin["staff"] | null;
  /** Signed in with a second factor (admin screens need it). */
  mfa: boolean;
  ready: boolean;
  api: ApiClient;
  login: (body: Record<string, string>) => Promise<void>;
  logout: () => Promise<void>;
  /** Refreshes the access token; false when the session is gone. */
  refresh: () => Promise<boolean>;
  protocolAuth: () => string | null;
  /** Authorization header value, for downloads. */
  header: () => string | null;
}

const Ctx = createContext<AuthState | null>(null);

export function useAuth(): AuthState {
  const c = useContext(Ctx);
  if (!c) throw new Error("useAuth outside AuthProvider");
  return c;
}

const plain = createClient({ auth: () => null });

export function AuthProvider({ children }: { children: ReactNode }) {
  const token = useRef<string | null>(null);
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const inflight = useRef<Promise<boolean> | null>(null);
  const [staff, setStaff] = useState<StaffLogin["staff"] | null>(null);
  const [mfa, setMfa] = useState(false);
  const [ready, setReady] = useState(false);

  const apply = useCallback((s: StaffLogin | null) => {
    if (timer.current) clearTimeout(timer.current);
    token.current = s?.access_token ?? null;
    setStaff(s?.staff ?? null);
    setMfa(s?.mfa ?? false);
    if (s) {
      // Refresh a minute before the 15-minute token expires.
      const ms = Math.max(10_000, new Date(s.expires_at).getTime() - Date.now() - 60_000);
      timer.current = setTimeout(() => void refreshRef.current(), ms);
    }
  }, []);

  const refresh = useCallback(async (): Promise<boolean> => {
    if (inflight.current) return inflight.current; // the cookie rotates: never refresh twice at once
    inflight.current = (async () => {
      try {
        apply(await plain.post<StaffLogin>("/api/v1/staff/auth/refresh"));
        return true;
      } catch {
        apply(null);
        return false;
      } finally {
        inflight.current = null;
      }
    })();
    return inflight.current;
  }, [apply]);
  const refreshRef = useRef(refresh);
  refreshRef.current = refresh;

  useEffect(() => {
    void refresh().finally(() => setReady(true));
    return () => {
      if (timer.current) clearTimeout(timer.current);
    };
  }, [refresh]);

  const api = useMemo(
    () =>
      createClient({
        auth: () => (token.current ? `Bearer ${token.current}` : null),
        onUnauthorized: () => refreshRef.current(),
      }),
    [],
  );

  const value = useMemo<AuthState>(
    () => ({
      staff,
      mfa,
      ready,
      api,
      refresh,
      protocolAuth: () => (token.current ? `bearer.${token.current}` : null),
      header: () => (token.current ? `Bearer ${token.current}` : null),
      login: async (body) => apply(await plain.post<StaffLogin>("/api/v1/staff/auth/login", body)),
      logout: async () => {
        try {
          await plain.post("/api/v1/staff/auth/logout");
        } finally {
          apply(null);
        }
      },
    }),
    [staff, mfa, ready, api, refresh, apply],
  );
  return <Ctx.Provider value={value}>{children}</Ctx.Provider>;
}
