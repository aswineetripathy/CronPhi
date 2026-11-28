import { useEffect, useState, type FormEvent } from "react";
import { Link, useNavigate, useParams } from "react-router-dom";
import { ApiError, errorMessage } from "../api/client";
import type { GuestTable, PickerArea, SeatRequest } from "../api/types";
import { ErrorAlert } from "../components/ui";
import { clearStoredSession, getStoredSession, setStoredSession } from "../lib/device";
import { useDebounced, useLive } from "../live/useLive";
import { ensureDevice, guest, guestProtocolAuth } from "./api";
import { ArrowIcon, Zigzag } from "./icons";
import { PinPad } from "./PinPad";

/** "/" — resume the table this phone is part of, or pick a table (C-02). */
export function Home() {
  const nav = useNavigate();
  const [areas, setAreas] = useState<PickerArea[] | null>(null);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    let cancelled = false;
    (async () => {
      try {
        await ensureDevice();
        const stored = getStoredSession();
        if (stored) {
          try {
            await guest.session(stored.id);
            if (!cancelled) nav(`/s/${stored.id}`, { replace: true });
            return;
          } catch (e) {
            if (e instanceof ApiError) clearStoredSession(); // ended, or this phone was removed
            else throw e;
          }
        }
        const t = await guest.tables();
        if (!cancelled) setAreas(t.areas);
      } catch (e) {
        if (!cancelled) setError(errorMessage(e));
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [nav]);

  return (
    <main className="page stack">
      <header className="g-hero">
        <h1>Choose your table</h1>
        <p className="muted">Or scan the QR code on your table.</p>
      </header>
      <ErrorAlert error={error} />
      {!areas && !error && <p aria-busy="true">Loading…</p>}
      {areas?.some((a) => a.tables.some((t) => t.session_active)) && (
        <section className="g-feature g-play-card" aria-labelledby="friends-h">
          <Zigzag className="g-zig" />
          <h2 id="friends-h">Here with friends?</h2>
          <p>
            Tap the table they&apos;re at and enter its PIN. You&apos;ll all be on one table: order together
            {areas.some((a) => a.tables.some((t) => t.games)) ? " and play games while you wait" : ""}.
          </p>
        </section>
      )}
      {areas?.map((a) => (
        <section key={a.name} className="stack">
          <h2>{a.name}</h2>
          <div className="g-tables">
            {a.tables.map((t) =>
              t.session_active ? (
                <Link key={t.id} className="btn g-table-busy" to={`/pick/${t.id}/join`} title="Join the friends at this table">
                  {t.number} <span className="small">{t.games ? "Join · Play" : "Join"}</span>
                </Link>
              ) : (
                <Link key={t.id} className="btn" to={`/pick/${t.id}`}>
                  {t.number}
                </Link>
              ),
            )}
          </div>
        </section>
      ))}
    </main>
  );
}

/** "/pick/:tableId/join" (and "/pick/:tableId/play"): join friends at an occupied table picked from
 *  the list. With no QR code, the table PIN comes first; the right PIN puts this phone on the table
 *  (verified), so it can see the table's orders, order and play. */
export function PickJoin({ play = false }: { play?: boolean }) {
  const { tableId } = useParams();
  const nav = useNavigate();
  const [number, setNumber] = useState<string | null>(null);
  const [free, setFree] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [pin, setPin] = useState<{ error: string | null; attemptsLeft: number | null; lockedUntil: string | null } | null>({
    error: null,
    attemptsLeft: null,
    lockedUntil: null,
  });

  useEffect(() => {
    (async () => {
      try {
        await ensureDevice();
        const t = (await guest.tables()).areas.flatMap((a) => a.tables).find((x) => x.id === tableId);
        if (!t) setError("This table isn't available.");
        else {
          setNumber(t.number);
          setFree(!t.session_active);
        }
      } catch (e) {
        setError(errorMessage(e));
      }
    })();
  }, [tableId]);

  const submit = async (p: string) => {
    if (!tableId) return;
    setBusy(true);
    try {
      const r = await guest.joinWithPIN(tableId, p);
      setStoredSession({ id: r.session_id, table_number: r.table_number });
      nav(play ? `/s/${r.session_id}/play` : `/s/${r.session_id}`, { replace: true });
      return;
    } catch (e) {
      if (e instanceof ApiError && e.code === "pin_incorrect") {
        setPin({ error: e.message, attemptsLeft: Number(e.details.attempts_left ?? 0), lockedUntil: null });
      } else if (e instanceof ApiError && e.code === "pin_locked") {
        setPin({ error: e.message, attemptsLeft: 0, lockedUntil: String(e.details.locked_until ?? "") || null });
      } else if (e instanceof ApiError && e.code === "no_session") {
        setPin(null);
        setFree(true);
      } else {
        setPin(null);
        setError(errorMessage(e));
      }
    }
    setBusy(false);
  };

  if (free) {
    return (
      <main className="page stack">
        <header className="g-hero">
          <h1>Table {number}</h1>
          <p className="muted">Nobody is seated here right now.</p>
        </header>
        <Link className="btn btn-primary btn-block" to={`/pick/${tableId}`}>
          Request this table
        </Link>
        <Link to="/">Back to tables</Link>
      </main>
    );
  }
  return (
    <main className="page stack">
      <header className="g-hero">
        <h1>{number ? `Join table ${number}` : "Join a table"}</h1>
        <p className="muted">
          Enter the table PIN to join your friends: you&apos;ll see the table&apos;s orders, can add your own and play games.
          Ask a friend at the table or your waiter for the PIN.
        </p>
      </header>
      <ErrorAlert error={error} />
      {!number && !error && <p aria-busy="true">Loading…</p>}
      {number && !error && !pin && (
        <button className="btn-primary btn-block" onClick={() => setPin({ error: null, attemptsLeft: null, lockedUntil: null })}>
          Enter the table PIN
        </button>
      )}
      <Link to="/">Back to tables</Link>
      {number && !error && pin && (
        <PinPad
          busy={busy}
          error={pin.error}
          attemptsLeft={pin.attemptsLeft}
          lockedUntil={pin.lockedUntil}
          onClose={() => setPin(null)}
          onSubmit={(p) => void submit(p)}
        />
      )}
    </main>
  );
}

/** "/t/:code" (QR scan, C-01) and "/pick/:tableId" (picker, C-02): request the table or join it. */
export function TableEntry() {
  const { code, tableId } = useParams();
  const nav = useNavigate();
  const [table, setTable] = useState<GuestTable | null>(null);
  const [party, setParty] = useState(2);
  const [name, setName] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  // PLAY GAME from the table page: join, then the table PIN, then the games hub.
  const [pin, setPin] = useState<{ sessionId: string; error: string | null; attemptsLeft: number | null; lockedUntil: string | null } | null>(null);

  useEffect(() => {
    (async () => {
      try {
        await ensureDevice(code);
        if (code) setTable(await guest.table(code));
      } catch (e) {
        setError(e instanceof ApiError && e.status === 404 ? "This QR code is not valid any more. Please ask staff." : errorMessage(e));
      }
    })();
  }, [code]);

  const join = async () => {
    if (!table?.session_id) return;
    setBusy(true);
    setError(null);
    try {
      const j = await guest.join(table.session_id);
      setStoredSession({ id: j.session.id, table_number: j.session.table_number });
      nav(`/s/${j.session.id}`, { replace: true });
    } catch (e) {
      setError(errorMessage(e));
      setBusy(false);
    }
  };

  const play = async () => {
    if (!table?.session_id) return;
    setBusy(true);
    setError(null);
    try {
      const j = await guest.join(table.session_id);
      setStoredSession({ id: j.session.id, table_number: j.session.table_number });
      if (j.verified) {
        nav(`/s/${j.session.id}/play`, { replace: true });
        return;
      }
      setPin({ sessionId: j.session.id, error: null, attemptsLeft: null, lockedUntil: null });
    } catch (e) {
      setError(errorMessage(e));
    }
    setBusy(false);
  };

  const verify = async (p: string) => {
    if (!pin) return;
    setBusy(true);
    try {
      await guest.verify(pin.sessionId, p);
      nav(`/s/${pin.sessionId}/play`, { replace: true });
      return;
    } catch (e) {
      if (e instanceof ApiError && e.code === "pin_incorrect") {
        setPin({ ...pin, error: e.message, attemptsLeft: Number(e.details.attempts_left ?? 0), lockedUntil: null });
      } else if (e instanceof ApiError && e.code === "pin_locked") {
        setPin({ ...pin, error: e.message, attemptsLeft: 0, lockedUntil: String(e.details.locked_until ?? "") || null });
      } else {
        setPin(null);
        setError(errorMessage(e));
      }
    }
    setBusy(false);
  };

  const request = async (ev: FormEvent) => {
    ev.preventDefault();
    setBusy(true);
    setError(null);
    try {
      const r = await guest.requestTable({
        ...(code ? { qr_code: code } : { table_id: tableId! }),
        party_size: party,
        guest_name: name.trim(),
      });
      nav(`/wait/${r.id}`, { replace: true });
    } catch (e) {
      if (e instanceof ApiError && e.code === "session_active" && code) {
        setTable(await guest.table(code)); // someone was seated meanwhile: offer to join
      }
      setError(errorMessage(e));
      setBusy(false);
    }
  };

  if (code && !table) {
    return (
      <main className="page stack">
        <ErrorAlert error={error} />
        {!error && <p aria-busy="true">Loading…</p>}
        {error && <Link to="/">Choose a table instead</Link>}
      </main>
    );
  }

  if (table?.session_active) {
    return (
      <main className="page stack">
        <header className="g-hero">
          <p className="g-eyebrow">{table.area}</p>
          <h1>Table {table.number}</h1>
        </header>
        <div className="card stack">
          <p style={{ margin: 0 }}>This table is already ordering. Join it to see the menu and add your own orders.</p>
          <p className="muted small" style={{ margin: 0 }}>
            You will enter the table PIN from your waiter when you place your first order.
          </p>
        </div>
        <ErrorAlert error={error} />
        <button className="btn-primary btn-block" onClick={join} disabled={busy}>
          Join this table
        </button>
        {table.games && (
          <section className="g-feature g-play-card" aria-labelledby="play-h">
            <Zigzag className="g-zig" />
            <h2 id="play-h">Just here to play?</h2>
            <p>Play quick games with your table and other tables here. Ask your waiter for the table PIN.</p>
            <button className="btn" onClick={play} disabled={busy}>
              PLAY GAME
              <ArrowIcon />
            </button>
          </section>
        )}
        {pin && (
          <PinPad
            busy={busy}
            error={pin.error}
            attemptsLeft={pin.attemptsLeft}
            lockedUntil={pin.lockedUntil}
            onClose={() => setPin(null)}
            onSubmit={(p) => void verify(p)}
          />
        )}
      </main>
    );
  }

  return (
    <main className="page stack">
      <header className="g-hero">
        {table && <p className="g-eyebrow">{table.area}</p>}
        <h1>{table ? `Table ${table.number}` : "Request this table"}</h1>
        <p className="muted">Tell us how many of you there are, and a waiter will seat you.</p>
      </header>
      <form onSubmit={request} className="card stack">
        <div className="field">
          <label id="party-label">How many people?</label>
          <div className="qty" role="group" aria-labelledby="party-label">
            <button type="button" onClick={() => setParty((p) => Math.max(1, p - 1))} aria-label="Fewer people">−</button>
            <output aria-live="polite">{party}</output>
            <button type="button" onClick={() => setParty((p) => Math.min(20, p + 1))} aria-label="More people">+</button>
          </div>
        </div>
        <div className="field">
          <label htmlFor="gname">Your name (optional)</label>
          <input id="gname" maxLength={60} value={name} onChange={(e) => setName(e.target.value)} autoComplete="given-name" />
        </div>
        <ErrorAlert error={error} />
        <button className="btn-primary btn-block" type="submit" disabled={busy}>
          Request table
        </button>
      </form>
    </main>
  );
}

/** "/wait/:id" — live status of a seat request (C-04, C-06). */
export function Waiting() {
  const { id } = useParams();
  const nav = useNavigate();
  const [req, setReq] = useState<SeatRequest | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);

  const load = async () => {
    try {
      const r = await guest.seatRequest(id!);
      setReq(r);
      if ((r.status === "confirmed" || r.status === "moved") && r.session_id) {
        setStoredSession({ id: r.session_id, table_number: r.table_number ?? "" });
        if (r.status === "confirmed") nav(`/s/${r.session_id}`, { replace: true });
      }
    } catch (e) {
      setError(errorMessage(e));
    }
  };
  const reload = useDebounced(load, 150);
  useEffect(() => {
    void load();
  }, [id]);

  const live = useLive({
    enabled: true,
    protocolAuth: guestProtocolAuth,
    poll: guest.poll,
    since: null,
    onEvent: (e) => {
      if (!e.type.startsWith("seat_request.")) return;
      const r = (e.data.request as SeatRequest | undefined) ?? null;
      if (r && r.id !== id) return;
      if (e.type === "seat_request.table_taken") setNotice(String(e.data.message ?? "Please see staff"));
      reload();
    },
    onResync: reload,
  });
  // Once subscribed, read the request again: a confirmation that happened between the first load
  // and the subscription is never delivered as an event (the stream starts at "now").
  useEffect(() => {
    if (live.status === "live") reload();
  }, [live.status, live.lastLiveAt]);
  // While offline, also poll the request itself.
  useEffect(() => {
    if (live.status === "live") return;
    const t = setInterval(() => void load(), 10_000);
    return () => clearInterval(t);
  }, [live.status]);

  if (!req) {
    return (
      <main className="page">
        <ErrorAlert error={error} />
        {!error && <p aria-busy="true">Loading…</p>}
      </main>
    );
  }
  const again = (
    <Link className="btn btn-primary btn-block" to="/">
      Request a table again
    </Link>
  );
  return (
    <main className="page stack">
      {req.status === "pending" && (
        <>
          <h1>Waiting for staff to confirm your table</h1>
          <div className="g-dots" aria-hidden="true">
            <span />
            <span />
            <span />
          </div>
          <div className="card stack">
            <p style={{ margin: 0, fontWeight: 800 }}>
              Table {req.table_number} · {req.party_size} {req.party_size === 1 ? "person" : "people"}
            </p>
            <p aria-live="polite" className="small muted" style={{ margin: 0 }}>
              This screen updates by itself.
            </p>
          </div>
          {notice && (
            <div className="alert alert-warn" role="status">
              {notice}
            </div>
          )}
        </>
      )}
      {req.status === "moved" && req.session_id && (
        <>
          <h1>Your table is {req.table_number}</h1>
          <p>Staff seated you at table {req.table_number}.</p>
          <Link className="btn btn-primary btn-block" to={`/s/${req.session_id}`}>
            Go to the menu
          </Link>
        </>
      )}
      {req.status === "rejected" && (
        <>
          <h1>We couldn’t confirm this table</h1>
          <div className="alert alert-warn" role="status">
            {req.reason ?? "Please see staff"}
          </div>
          {again}
        </>
      )}
      {req.status === "expired" && (
        <>
          <h1>No one confirmed in time</h1>
          <p>Your request expired. You can request again, or ask a member of staff.</p>
          {again}
        </>
      )}
      {live.status === "offline" && <p className="small muted">Reconnecting…</p>}
    </main>
  );
}
