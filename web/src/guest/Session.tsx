import { createContext, useCallback, useContext, useEffect, useMemo, useState } from "react";
import { Link, NavLink, Outlet, useMatch, useNavigate, useParams } from "react-router-dom";
import { ApiError, NetworkError, errorMessage } from "../api/client";
import type { GuestSession, Menu } from "../api/types";
import { BillView, ErrorAlert } from "../components/ui";
import { type Cart, emptyCart } from "../lib/cart";
import { clearAllergyAsked, clearStoredSession, getStoredSession, setStoredSession } from "../lib/device";
import { downloadFile } from "../lib/download";
import { kvDelete, kvGet, kvSet } from "../lib/kv";
import { useDebounced, useLive } from "../live/useLive";
import { guest, guestApi, guestHeader, guestProtocolAuth } from "./api";
import { TrainingBanner } from "../components/TrainingBanner";
import type { BillDoc } from "../api/types";
import { BellIcon, BillIcon, CartIcon, GameIcon, MenuIcon, OrdersIcon } from "./icons";

interface SessionCtx {
  sessionId: string;
  data: GuestSession;
  menu: Menu | null;
  cart: Cart;
  setCart: (c: Cart) => void;
  reload: () => void;
  /** The café's name, for the welcome line (empty until loaded). */
  outletName: string;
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
  const nav = useNavigate();
  const sessionId = sid!;
  const [data, setData] = useState<GuestSession | null>(null);
  const [menu, setMenu] = useState<Menu | null>(null);
  const [cart, setCartState] = useState<Cart>(emptyCart);
  const [ended, setEnded] = useState<null | "closed" | "gone">(null);
  const [offline, setOffline] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [outletName, setOutletName] = useState("");
  const playing = useMatch("/s/:sid/play") !== null;
  const [checkoutSeen, setCheckoutSeen] = useState(false);
  useEffect(() => {
    guest
      .outlet()
      .then((o) => setOutletName(o.name))
      .catch(() => undefined); // only decoration
  }, []);

  const loadSession = useCallback(async () => {
    try {
      const s = await guest.session(sessionId);
      if (s.merged_into) {
        // This table was merged into another (W-35): the phone belongs there now.
        setStoredSession({ id: s.merged_into, table_number: "" });
        nav(`/s/${s.merged_into}`, { replace: true });
        return;
      }
      setData(s);
      setError(null);
      setOffline(false);
      setStoredSession({ id: s.session.id, table_number: s.session.table_number });
      if (s.session.status === "closed") setEnded("closed");
    } catch (e) {
      if (e instanceof ApiError && (e.status === 403 || e.status === 404)) {
        clearStoredSession();
        setEnded("gone");
      } else if (e instanceof NetworkError) {
        // Weak Wi-Fi (5.6): keep showing what we had, or at least the cached menu for this table.
        setOffline(true);
        setData((prev) => prev ?? offlinePlaceholder(sessionId));
      } else setError(errorMessage(e));
    }
  }, [sessionId, nav]);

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
    enabled: ended === null,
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

  // Each time the stream is (re)subscribed, read the session again: anything that changed between
  // the last load and the subscription is never delivered as an event (the stream starts at
  // "now"). This also refreshes everything after showing the saved menu offline.
  useEffect(() => {
    if (live.status === "live") {
      reloadSession();
      reloadMenu();
    }
  }, [live.status, live.lastLiveAt, reloadSession, reloadMenu]);

  const value = useMemo(
    () => (data ? { sessionId, data, menu, cart, setCart, reload: reloadSession, outletName } : null),
    [sessionId, data, menu, cart, setCart, reloadSession, outletName],
  );

  if (ended === "closed" && playing && !checkoutSeen) {
    // G-52: the table checked out mid-game; the game server removes the player too.
    return (
      <main className="page stack">
        <h1>Your table has checked out</h1>
        <p className="muted">Thanks for playing! Your final bill is ready.</p>
        <button className="btn-primary btn-block" onClick={() => setCheckoutSeen(true)}>
          See your bill
        </button>
      </main>
    );
  }
  if (ended === "closed") return <ThankYou sessionId={sessionId} />;
  if (ended === "gone") {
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
  // PLAY GAME is always one tap away at a seated table (no need to order first); the game screen
  // asks for the table PIN if this phone hasn't entered it yet.
  const canPlay = value.data.games.enabled && value.data.session.status !== "closed";
  return (
    <Ctx.Provider value={value}>
      {(live.status === "offline" || offline) && (
        <div className="banner-offline" role="status">
          {offline ? "No connection — showing the saved menu. Orders can’t be sent until you’re back online." : "Reconnecting… order status may be out of date"}
        </div>
      )}
      <TrainingBanner api={guestApi} />
      {!playing && (
        <header className="topbar spread">
        <strong className="g-table-pill">Table {value.data.session.table_number}</strong>
        {!value.data.verified ? (
          <span className="small muted">PIN needed at your first order</span>
        ) : value.data.open_requests.includes("call_waiter") ? (
          <span className="small" role="status">
            A waiter is on the way
          </span>
        ) : (
          <CallWaiter sessionId={sessionId} onDone={reloadSession} />
        )}
        </header>
      )}
      <Outlet />
      {!playing && (
      <nav className={"tabs" + (canPlay ? " tabs-5" : "")} aria-label="Sections">
        <NavLink to={`/s/${sessionId}`} end>
          <MenuIcon />
          Menu
        </NavLink>
        <NavLink to={`/s/${sessionId}/cart`}>
          <CartIcon />
          Cart
          {count > 0 && (
            <>
              <span className="sr-only"> ({count})</span>
              <span className="g-count" aria-hidden="true">
                {count}
              </span>
            </>
          )}
        </NavLink>
        <NavLink to={`/s/${sessionId}/orders`}>
          <OrdersIcon />
          My orders
        </NavLink>
        <NavLink to={`/s/${sessionId}/bill`}>
          <BillIcon />
          Bill
        </NavLink>
        {canPlay && (
          <NavLink to={`/s/${sessionId}/play`}>
            <GameIcon />
            Play
          </NavLink>
        )}
      </nav>
      )}
    </Ctx.Provider>
  );
}

/** C-43: after closing, the final bill (downloadable as PDF), and this phone forgets the table. */
function ThankYou({ sessionId }: { sessionId: string }) {
  const [doc, setDoc] = useState<BillDoc | null>(null);
  const [error, setError] = useState<string | null>(null);
  useEffect(() => {
    guest
      .finalBill(sessionId)
      .then(setDoc)
      .catch((e) => setError(errorMessage(e)))
      .finally(() => {
        // Clear local data for the closed session: cart, the remembered table, the allergy prompt flag.
        void kvDelete(cartKey(sessionId));
        clearStoredSession();
        clearAllergyAsked(sessionId);
      });
  }, [sessionId]);
  const download = () =>
    void downloadFile(`/api/v1/guest/sessions/${sessionId}/bill.pdf`, guestHeader(), `bill-${doc?.number?.replace("/", "-") ?? "final"}.pdf`).catch((e) =>
      setError(errorMessage(e)),
    );
  return (
    <main className="page stack">
      <div className="g-hero">
        <h1>Thank you!</h1>
        <p className="muted">Your table’s bill is closed. We hope to see you again.</p>
      </div>
      <ErrorAlert error={error} />
      {doc && (
        <>
          <div className="spread">
            <h2>Bill {doc.number}</h2>
            <span className="muted">Table {doc.table}</span>
          </div>
          <BillView bill={doc.bill} />
          <button className="btn-primary btn-block" onClick={download}>
            Download bill (PDF)
          </button>
        </>
      )}
      <Link className="btn btn-block" to="/">
        Done
      </Link>
    </main>
  );
}

/** What we know about this table without the network: enough to browse the cached menu. */
function offlinePlaceholder(sessionId: string): GuestSession {
  const stored = getStoredSession();
  return {
    session: {
      id: sessionId,
      table_id: "",
      table_number: stored?.id === sessionId ? stored.table_number : "",
      party_size: 0,
      status: "active",
      opened_at: new Date().toISOString(),
      allergies: null,
    },
    verified: false,
    rounds: [],
    bill: null,
    my_pending: [],
    open_requests: [],
    games: { enabled: false },
    guest_name: "",
  };
}

/** C-42: one tap; repeated taps within a minute are merged by the server. */
function CallWaiter({ sessionId, onDone }: { sessionId: string; onDone: () => void }) {
  const [busy, setBusy] = useState(false);
  return (
    <button
      className="btn g-call"
      disabled={busy}
      onClick={() => {
        setBusy(true);
        guest
          .serviceRequest(sessionId, "call_waiter")
          .then(onDone)
          .catch(() => undefined)
          .finally(() => setBusy(false));
      }}
    >
      <BellIcon />
      Call waiter
    </button>
  );
}
