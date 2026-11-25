import { createContext, useCallback, useContext, useEffect, useMemo, useState } from "react";
import { Link, NavLink, Outlet, useParams } from "react-router-dom";
import { ApiError, errorMessage } from "../api/client";
import type { GuestSession, Menu } from "../api/types";
import { ErrorAlert } from "../components/ui";
import { type Cart, emptyCart } from "../lib/cart";
import { clearStoredSession, setStoredSession } from "../lib/device";
import { kvDelete, kvGet, kvSet } from "../lib/kv";
import { useDebounced, useLive } from "../live/useLive";
import { guest, guestProtocolAuth } from "./api";

interface SessionCtx {
  sessionId: string;
  data: GuestSession;
  menu: Menu | null;
  cart: Cart;
  setCart: (c: Cart) => void;
  reload: () => void;
}

const Ctx = createContext<SessionCtx | null>(null);

export function useSession(): SessionCtx {
  const c = useContext(Ctx);
  if (!c) throw new Error("useSession outside SessionShell");
  return c;
}

const cartKey = (sid: string) => `cart:${sid}`;

/** "/s/:sid/*" — the table's session: menu, cart, my orders and bill, all live. */
export function SessionShell() {
  const { sid } = useParams();
  const sessionId = sid!;
  const [data, setData] = useState<GuestSession | null>(null);
  const [menu, setMenu] = useState<Menu | null>(null);
  const [cart, setCartState] = useState<Cart>(emptyCart);
  const [ended, setEnded] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const loadSession = useCallback(async () => {
    try {
      const s = await guest.session(sessionId);
      setData(s);
      setError(null);
      setStoredSession({ id: s.session.id, table_number: s.session.table_number });
      if (s.session.status === "closed") setEnded(true);
    } catch (e) {
      if (e instanceof ApiError && (e.status === 403 || e.status === 404)) {
        clearStoredSession();
        setEnded(true);
      } else setError(errorMessage(e));
    }
  }, [sessionId]);

  const loadMenu = useCallback(async () => {
    try {
      setMenu(await guest.menu());
    } catch {
      /* the service worker serves the cached menu when offline */
    }
  }, []);

  useEffect(() => {
    void loadSession();
    void loadMenu();
    void kvGet<Cart>(cartKey(sessionId)).then((c) => c && setCartState(c));
  }, [sessionId, loadSession, loadMenu]);

  const setCart = useCallback(
    (c: Cart) => {
      setCartState(c);
      void (c.entries.length ? kvSet(cartKey(sessionId), c) : kvDelete(cartKey(sessionId)));
    },
    [sessionId],
  );

  const reloadSession = useDebounced(loadSession, 200);
  const reloadMenu = useDebounced(loadMenu, 200);
  const live = useLive({
    enabled: !ended,
    protocolAuth: guestProtocolAuth,
    poll: guest.poll,
    since: null,
    onEvent: (e) => {
      if (e.type.startsWith("menu")) reloadMenu();
      else reloadSession();
    },
    onResync: () => {
      reloadMenu();
      reloadSession();
    },
  });

  const value = useMemo(
    () => (data ? { sessionId, data, menu, cart, setCart, reload: reloadSession } : null),
    [sessionId, data, menu, cart, setCart, reloadSession],
  );

  if (ended) {
    return (
      <main className="page stack">
        <h1>Thank you!</h1>
        <p>This table’s session has ended on this phone.</p>
        <Link className="btn btn-primary btn-block" to="/">
          Start again
        </Link>
      </main>
    );
  }
  if (!value) {
    return (
      <main className="page">
        <ErrorAlert error={error} />
        {!error && <p aria-busy="true">Loading…</p>}
      </main>
    );
  }
  const count = cart.entries.reduce((n, e) => n + e.qty, 0);
  return (
    <Ctx.Provider value={value}>
      {live.status === "offline" && (
        <div className="banner-offline" role="status">
          Reconnecting… order status may be out of date
        </div>
      )}
      <header className="topbar spread">
        <strong>Table {value.data.session.table_number}</strong>
        {!value.data.verified && <span className="small muted">PIN needed at your first order</span>}
      </header>
      <Outlet />
      <nav className="tabs" aria-label="Sections">
        <NavLink to={`/s/${sessionId}`} end>
          Menu
        </NavLink>
        <NavLink to={`/s/${sessionId}/cart`}>Cart{count > 0 ? ` (${count})` : ""}</NavLink>
        <NavLink to={`/s/${sessionId}/orders`}>My orders</NavLink>
        <NavLink to={`/s/${sessionId}/bill`}>Bill</NavLink>
      </nav>
    </Ctx.Provider>
  );
}
