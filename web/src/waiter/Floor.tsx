import { useCallback, useEffect, useMemo, useState } from "react";
import { useNavigate } from "react-router-dom";
import { ApiError, errorMessage } from "../api/client";
import type { ActionItem, FloorSnapshot, SeatRequest, SessionView, TableTile } from "../api/types";
import { ErrorAlert, Modal, since, timeOf, useNow } from "../components/ui";
import { useDebounced } from "../live/useLive";
import { useStaffEvents } from "./live";
import { waiterApi } from "./api";
import { useAuth } from "./auth";

type Dialog =
  | { kind: "seated"; session: SessionView }
  | { kind: "reserved"; req: SeatRequest; message: string; tableId?: string }
  | { kind: "reject"; req: SeatRequest }
  | { kind: "move"; req: SeatRequest }
  | { kind: "table"; tile: TableTile }
  | null;

const stateLabel = { empty: "Empty", reserved: "Reserved", booked: "Booked" } as const;

/** W-04: area and "My tables" filters, remembered on this device. */
interface FloorFilter {
  area: string | null;
  mine: boolean;
}
const FILTER_KEY = "cronphi.floor.filter";
function loadFilter(): FloorFilter {
  try {
    const f = JSON.parse(localStorage.getItem(FILTER_KEY) ?? "") as Partial<FloorFilter>;
    return { area: typeof f.area === "string" ? f.area : null, mine: f.mine === true };
  } catch {
    return { area: null, mine: false };
  }
}

export function Floor() {
  const auth = useAuth();
  const api = useMemo(() => waiterApi(auth.api), [auth.api]);
  const nav = useNavigate();
  const now = useNow(10_000);
  const [snap, setSnap] = useState<FloorSnapshot | null>(null);
  const [loadedAt, setLoadedAt] = useState<number | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [dialog, setDialog] = useState<Dialog>(null);
  const [busy, setBusy] = useState(false);
  const [filter, setFilterState] = useState<FloorFilter>(loadFilter);
  const setFilter = (f: FloorFilter) => {
    setFilterState(f);
    localStorage.setItem(FILTER_KEY, JSON.stringify(f));
  };

  const load = useCallback(async () => {
    try {
      const s = await api.floor();
      setSnap(s);
      setLoadedAt(Date.now());
    } catch (e) {
      setError(errorMessage(e));
    }
  }, [api]);
  useEffect(() => void load(), [load]);
  const reload = useDebounced(load, 200);

  const liveStatus = useStaffEvents(reload, reload);
  // Kitchen presence and elapsed times have no events of their own: refresh every 30 s.
  useEffect(() => {
    const t = setInterval(reload, 30_000);
    return () => clearInterval(t);
  }, [reload]);

  /** Runs a floor action; a conflict (W-13) shows its message and refreshes the floor. */
  const act = async (fn: () => Promise<void>) => {
    setBusy(true);
    setError(null);
    try {
      await fn();
    } catch (e) {
      setError(errorMessage(e));
      if (e instanceof ApiError && e.status === 409) reload();
    } finally {
      setBusy(false);
    }
  };

  const confirm = (req: SeatRequest, reservedParty = false) =>
    act(async () => {
      try {
        const r = await api.confirm(req.id, reservedParty);
        setDialog(r.session ? { kind: "seated", session: r.session } : null);
      } catch (e) {
        if (e instanceof ApiError && e.code === "reserved_table") {
          setDialog({ kind: "reserved", req, message: e.message });
          return;
        }
        throw e;
      }
      reload();
    });

  if (!snap) {
    return (
      <main className="page">
        <ErrorAlert error={error} />
        {!error && <p aria-busy="true">Loading the floor…</p>}
      </main>
    );
  }

  const requests = new Map(snap.seat_requests.map((r) => [r.id, r]));
  const tiles = snap.areas.flatMap((a) => a.tables);
  const tileById = new Map(tiles.map((t) => [t.id, t]));
  const me = auth.staff?.id;
  // An area that no longer exists (archived) stops filtering.
  const area = filter.area && snap.areas.some((a) => a.id === filter.area) ? filter.area : null;
  const shownTile = (t: TableTile) => !filter.mine || t.assigned_to?.id === me;
  const areas = snap.areas
    .filter((a) => area === null || a.id === area)
    .map((a) => ({ ...a, tables: a.tables.filter(shownTile) }));
  const visible = new Set(areas.flatMap((a) => a.tables.map((t) => t.id)));
  const filtering = area !== null || filter.mine;
  const actions = filtering ? snap.needs_action.filter((a) => visible.has(a.table_id)) : snap.needs_action;
  const hidden = snap.needs_action.length - actions.length;
  const myCount = tiles.filter((t) => t.assigned_to?.id === me).length;

  return (
    <>
      {liveStatus !== "live" && (
        <div className="banner-offline" role="status">
          Reconnecting… showing data from {loadedAt ? timeOf(new Date(loadedAt).toISOString()) : "—"}
          {loadedAt ? ` (${Math.round((now - loadedAt) / 1000)} s ago)` : ""}
        </div>
      )}
      <main className="page wide stack">
        <ErrorAlert error={error} />
        {!snap.kitchen.online && (
          <div className="alert alert-danger" role="alert">
            <strong>Kitchen screen offline</strong>
            {snap.kitchen.last_seen ? ` since ${timeOf(snap.kitchen.last_seen)}` : ""} — orders may not be seen. Read new orders to the kitchen.
          </div>
        )}
        <nav className="row floor-filter" aria-label="Filter tables">
          <button aria-pressed={filter.mine} className={filter.mine ? "btn-primary" : ""} onClick={() => setFilter({ ...filter, mine: !filter.mine })}>
            My tables ({myCount})
          </button>
          <span className="filter-sep" aria-hidden="true" />
          <button aria-pressed={area === null} className={area === null ? "btn-primary" : ""} onClick={() => setFilter({ ...filter, area: null })}>
            All areas
          </button>
          {snap.areas.map((a) => (
            <button key={a.id} aria-pressed={area === a.id} className={area === a.id ? "btn-primary" : ""} onClick={() => setFilter({ ...filter, area: a.id })}>
              {a.name}
            </button>
          ))}
          <span className="grow" />
          <button onClick={() => nav("/waiter/assign")}>Assign tables</button>
        </nav>
        {filter.mine && myCount === 0 && (
          <div className="alert alert-info">
            No tables are assigned to you yet. <button className="btn-link" onClick={() => nav("/waiter/assign")}>Assign tables</button>
          </div>
        )}
        <section aria-labelledby="needs" className="stack">
          <h2 id="needs">Needs action ({actions.length})</h2>
          {actions.length === 0 && <p className="muted">Nothing waiting{filtering ? " at these tables" : ""}.</p>}
          {hidden > 0 && (
            <p className="small" role="status">
              {hidden} more at other tables.{" "}
              <button className="btn-link" onClick={() => setFilter({ area: null, mine: false })}>
                Show all tables
              </button>
            </p>
          )}
          <ul className="list-plain card">
            {actions.map((a) => (
              <ActionRow
                key={a.kind + a.id}
                action={a}
                request={requests.get(a.id)}
                now={now}
                busy={busy}
                onConfirm={(r) => void confirm(r)}
                onReject={(r) => setDialog({ kind: "reject", req: r })}
                onMove={(r) => setDialog({ kind: "move", req: r })}
                onOpen={(sid) => nav(`/waiter/sessions/${sid}`)}
                sessionOfTable={(tid) => tileById.get(tid)?.session?.id}
              />
            ))}
          </ul>
        </section>

        {areas.map((area) => (
          <section key={area.id} className="stack" aria-label={area.name}>
            <h2>{area.name}</h2>
            {area.tables.length === 0 && <p className="small muted">None of your tables here.</p>}
            <div className="grid-tables">
              {area.tables.map((t) => (
                <button
                  key={t.id}
                  className={`tile tile-${t.state}`}
                  onClick={() => (t.session ? nav(`/waiter/sessions/${t.session.id}`) : setDialog({ kind: "table", tile: t }))}
                >
                  <div className="spread">
                    <span className="num">{t.number}</span>
                    <strong>{stateLabel[t.state]}</strong>
                  </div>
                  <div className="small">
                    {t.session
                      ? `${t.session.party_size} seated · ${since(t.session.seated_at, now)}`
                      : t.state === "reserved"
                        ? `${t.reservation?.name ?? "Reserved"}${t.reservation?.party_size ? ` · ${t.reservation.party_size}` : ""}`
                        : `Seats ${t.capacity}`}
                    {t.session?.has_allergies && <strong> · ALLERGY</strong>}
                  </div>
                  {t.assigned_to && <div className="small assigned">{t.assigned_to.id === me ? "Yours" : t.assigned_to.name}</div>}
                  <div className="badges">
                    {t.badges.ready_items > 0 && <span className="badge">{t.badges.ready_items} ready</span>}
                    {t.badges.call_waiter > 0 && <span className="badge">Calling</span>}
                    {t.badges.seat_requests > 0 && <span className="badge badge-info">{t.badges.seat_requests} request</span>}
                    {t.badges.pin_lockouts > 0 && <span className="badge">PIN lock</span>}
                    {t.badges.pending_pin_orders > 0 && <span className="badge badge-warn">waiting PIN</span>}
                    {t.badges.awaiting_approval > 0 && <span className="badge badge-warn">Approve order</span>}
                    {t.badges.bill_requested && <span className="badge badge-info">Bill</span>}
                  </div>
                </button>
              ))}
            </div>
          </section>
        ))}
      </main>

      {dialog?.kind === "seated" && (
        <Modal title={`Table ${dialog.session.table_number} seated`} onClose={() => setDialog(null)}>
          <p>Tell the guest the table PIN in person:</p>
          <div className="pin-big center" aria-label={`PIN ${dialog.session.pin?.split("").join(" ")}`}>
            {dialog.session.pin}
          </div>
          <button className="btn-primary btn-block" onClick={() => nav(`/waiter/sessions/${dialog.session.id}`)}>
            Open table
          </button>
        </Modal>
      )}
      {dialog?.kind === "reserved" && (
        <Modal title="Reserved table" onClose={() => setDialog(null)}>
          <p>{dialog.message}</p>
          <div className="row">
            <button onClick={() => setDialog({ kind: "move", req: dialog.req })}>No, seat elsewhere</button>
            <button
              className="btn-primary grow"
              disabled={busy}
              onClick={() =>
                void (dialog.tableId
                  ? act(async () => {
                      const r = await api.move(dialog.req.id, dialog.tableId!, true);
                      setDialog(r.session ? { kind: "seated", session: r.session } : null);
                      reload();
                    })
                  : confirm(dialog.req, true))
              }
            >
              Yes, it’s the reserved party
            </button>
          </div>
        </Modal>
      )}
      {dialog?.kind === "reject" && (
        <RejectDialog
          req={dialog.req}
          busy={busy}
          onClose={() => setDialog(null)}
          onReject={(reason) =>
            void act(async () => {
              await api.reject(dialog.req.id, reason);
              setDialog(null);
              reload();
            })
          }
        />
      )}
      {dialog?.kind === "move" && (
        <Modal title={`Seat at another table`} onClose={() => setDialog(null)}>
          <p className="muted">Party of {dialog.req.party_size}. Choose a free table:</p>
          <div className="row">
            {tiles
              .filter((t) => t.state !== "booked" && t.id !== dialog.req.table_id)
              .map((t) => (
                <button
                  key={t.id}
                  disabled={busy}
                  onClick={() =>
                    void act(async () => {
                      try {
                        const r = await api.move(dialog.req.id, t.id);
                        setDialog(r.session ? { kind: "seated", session: r.session } : null);
                        reload();
                      } catch (e) {
                        if (e instanceof ApiError && e.code === "reserved_table") {
                          setDialog({ kind: "reserved", req: dialog.req, message: e.message, tableId: t.id });
                          return;
                        }
                        throw e;
                      }
                    })
                  }
                >
                  {t.number} <span className="small">({stateLabel[t.state]}, seats {t.capacity})</span>
                </button>
              ))}
          </div>
        </Modal>
      )}
      {dialog?.kind === "table" && (
        <TableDialog
          tile={tileById.get(dialog.tile.id) ?? dialog.tile}
          requests={snap.seat_requests.filter((r) => r.table_id === dialog.tile.id && r.status === "pending")}
          now={now}
          busy={busy}
          onClose={() => setDialog(null)}
          onConfirm={(r) => void confirm(r)}
          onReject={(r) => setDialog({ kind: "reject", req: r })}
          onApply={(body) =>
            void act(async () => {
              const r = await api.setState(tileById.get(dialog.tile.id) ?? dialog.tile, body);
              setDialog(r.session ? { kind: "seated", session: r.session } : null);
              reload();
            })
          }
        />
      )}
    </>
  );
}

function ActionRow(props: {
  action: ActionItem;
  request?: SeatRequest;
  now: number;
  busy: boolean;
  onConfirm: (r: SeatRequest) => void;
  onReject: (r: SeatRequest) => void;
  onMove: (r: SeatRequest) => void;
  onOpen: (sessionId: string) => void;
  sessionOfTable: (tableId: string) => string | undefined;
}) {
  const { action: a, request: r } = props;
  const wait = since(a.since, props.now);
  if (a.kind === "seat_request" && r) {
    return (
      <li className="spread">
        <div>
          <strong>Seat request · {a.table_number}</strong>
          <div className="small">
            {r.party_size} {r.party_size === 1 ? "person" : "people"}
            {r.guest_name ? ` · ${r.guest_name}` : ""} · waiting {wait}
          </div>
        </div>
        <div className="row">
          <button className="btn-primary" disabled={props.busy} onClick={() => props.onConfirm(r)}>
            Confirm
          </button>
          <button disabled={props.busy} onClick={() => props.onMove(r)}>
            Seat elsewhere
          </button>
          <button disabled={props.busy} onClick={() => props.onReject(r)}>
            Reject
          </button>
        </div>
      </li>
    );
  }
  const text = {
    items_ready: "Food ready to serve",
    call_waiter: "Calling the waiter",
    pin_lockout: "Phone locked after wrong PINs",
    pending_pin: "Order waiting for the PIN",
    round_approval: "Order waiting for your approval",
    bill_requested: "Bill requested",
    open_after_closing: "Still open after closing time",
    seat_request: "Seat request",
  }[a.kind];
  const sessionId = a.session_id ?? (a.kind === "items_ready" ? props.sessionOfTable(a.table_id) : undefined);
  return (
    <li className="spread">
      <div>
        <strong>
          {a.table_number} · {text}
        </strong>
        <div className="small">{wait} ago</div>
      </div>
      {sessionId && <button onClick={() => props.onOpen(sessionId)}>Open table</button>}
    </li>
  );
}

const REASONS = ["Table is reserved, please see staff", "Please see staff", "Wrong table selected"];

function RejectDialog(props: { req: SeatRequest; busy: boolean; onClose: () => void; onReject: (reason: string) => void }) {
  const [reason, setReason] = useState(REASONS[0]!);
  return (
    <Modal title="Reject seat request" onClose={props.onClose}>
      <fieldset className="stack" style={{ border: 0, padding: 0 }}>
        <legend className="sr-only">Reason</legend>
        {REASONS.map((r) => (
          <label key={r} className="toggle-row" style={{ fontWeight: 400 }}>
            {r}
            <input type="radio" name="reason" checked={reason === r} onChange={() => setReason(r)} style={{ width: 24, minHeight: 24 }} />
          </label>
        ))}
      </fieldset>
      <div className="field">
        <label htmlFor="reason">Reason shown to the guest</label>
        <input id="reason" maxLength={200} value={reason} onChange={(e) => setReason(e.target.value)} required />
      </div>
      <button className="btn-danger btn-block" disabled={props.busy || !reason.trim()} onClick={() => props.onReject(reason.trim())}>
        Reject request
      </button>
    </Modal>
  );
}

function TableDialog(props: {
  tile: TableTile;
  /** Requests from guests' phones waiting for this table: they come first. */
  requests: SeatRequest[];
  now: number;
  busy: boolean;
  onClose: () => void;
  onConfirm: (r: SeatRequest) => void;
  onReject: (r: SeatRequest) => void;
  onApply: (body: { state: string; party_size?: number; reservation?: { name?: string; party_size?: number; time?: string } }) => void;
}) {
  const t = props.tile;
  return (
    <Modal title={`Table ${t.number} · ${stateLabel[t.state]}`} onClose={props.onClose}>
      {props.requests.length > 0 ? (
        <>
          {props.requests.map((r) => (
            <section key={r.id} className="card stack" aria-label={`Seat request from a phone at ${t.number}`}>
              <h3>A guest at this table is waiting on their phone</h3>
              <p style={{ margin: 0 }}>
                {r.party_size} {r.party_size === 1 ? "person" : "people"}
                {r.guest_name ? ` · ${r.guest_name}` : ""} · waiting {since(r.created_at, props.now)}
              </p>
              <div className="row">
                <button className="btn-primary" disabled={props.busy} onClick={() => props.onConfirm(r)}>
                  Confirm their request
                </button>
                <button disabled={props.busy} onClick={() => props.onReject(r)}>
                  Reject
                </button>
              </div>
            </section>
          ))}
          <p className="small muted">To seat someone else here, reject the request first.</p>
        </>
      ) : (
        <TableActions {...props} />
      )}
    </Modal>
  );
}

function TableActions(props: {
  tile: TableTile;
  busy: boolean;
  onApply: (body: { state: string; party_size?: number; reservation?: { name?: string; party_size?: number; time?: string } }) => void;
}) {
  const t = props.tile;
  const [party, setParty] = useState(t.reservation?.party_size ?? 2);
  const [name, setName] = useState("");
  const [resSize, setResSize] = useState(4);
  const [time, setTime] = useState("");
  const timeISO = () => {
    if (!time) return undefined;
    const [h, m] = time.split(":").map(Number);
    const d = new Date();
    d.setHours(h!, m!, 0, 0);
    return d.toISOString();
  };
  return (
    <>
      <section className="card stack">
        <h3>{t.state === "reserved" ? "Seat the reserved party" : "Seat a walk-in"}</h3>
        <div className="qty" role="group" aria-label="Party size">
          <button onClick={() => setParty((p) => Math.max(1, p - 1))} aria-label="Fewer">−</button>
          <output>{party}</output>
          <button onClick={() => setParty((p) => Math.min(20, p + 1))} aria-label="More">+</button>
        </div>
        <button className="btn-primary" disabled={props.busy} onClick={() => props.onApply({ state: "booked", party_size: party })}>
          Seat {party} and open the table
        </button>
      </section>
      {t.state === "empty" && (
        <section className="card stack">
          <h3>Reserve</h3>
          <div className="field">
            <label htmlFor="rname">Name (optional)</label>
            <input id="rname" maxLength={60} value={name} onChange={(e) => setName(e.target.value)} />
          </div>
          <div className="row">
            <div className="field grow">
              <label htmlFor="rsize">Party size</label>
              <input id="rsize" type="number" min={1} max={50} value={resSize} onChange={(e) => setResSize(Number(e.target.value))} />
            </div>
            <div className="field grow">
              <label htmlFor="rtime">Time (optional)</label>
              <input id="rtime" type="time" value={time} onChange={(e) => setTime(e.target.value)} />
            </div>
          </div>
          <button
            disabled={props.busy}
            onClick={() => props.onApply({ state: "reserved", reservation: { ...(name.trim() ? { name: name.trim() } : {}), party_size: resSize, ...(timeISO() ? { time: timeISO() } : {}) } })}
          >
            Mark reserved
          </button>
        </section>
      )}
      {t.state === "reserved" && (
        <button disabled={props.busy} onClick={() => props.onApply({ state: "empty" })}>
          Clear reservation
        </button>
      )}
    </>
  );
}
