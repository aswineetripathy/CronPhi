import { useCallback, useEffect, useMemo, useState } from "react";
import { Link, useParams } from "react-router-dom";
import { ApiError, NetworkError, errorMessage } from "../api/client";
import type { LineProblem, Menu, MenuItem, StaffSession } from "../api/types";
import { ItemChooser } from "../components/ItemChooser";
import { BillView, ErrorAlert, Modal, RoundCard, since, timeOf, useNow } from "../components/ui";
import { addEntry, emptyCart, problemsByUid, removeEntry, submissionKey, toInput, type Cart } from "../lib/cart";
import { formatMoney } from "../lib/money";
import { useDebounced, useLive } from "../live/useLive";
import { waiterApi } from "./api";
import { useAuth } from "./auth";

/** The waiter's table screen (W-20..W-23, W-30, W-32, W-40). */
export function SessionPage() {
  const { id } = useParams();
  const sid = id!;
  const auth = useAuth();
  const api = useMemo(() => waiterApi(auth.api), [auth.api]);
  const now = useNow();
  const [data, setData] = useState<StaffSession | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [hidePin, setHidePin] = useState(false);
  const [confirm, setConfirm] = useState<null | { title: string; body: string; run: () => Promise<void> }>(null);
  const [composing, setComposing] = useState(false);
  const [editAllergy, setEditAllergy] = useState(false);
  const [busy, setBusy] = useState(false);

  const load = useCallback(async () => {
    try {
      setData(await api.session(sid));
    } catch (e) {
      setError(errorMessage(e));
    }
  }, [api, sid]);
  useEffect(() => void load(), [load]);
  const reload = useDebounced(load, 200);
  const live = useLive({
    enabled: true,
    protocolAuth: auth.protocolAuth,
    poll: api.poll,
    since: null,
    onEvent: (e) => {
      const s = e.data.session_id ?? (e.data.request as { session_id?: string } | undefined)?.session_id;
      if (s === undefined || s === sid) reload();
    },
    onResync: reload,
    onAuthExpired: auth.refresh,
  });

  const run = async (fn: () => Promise<void>) => {
    setBusy(true);
    setError(null);
    try {
      await fn();
      reload();
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
      setConfirm(null);
    }
  };

  if (!data) {
    return (
      <main className="page">
        <ErrorAlert error={error} />
        {!error && <p aria-busy="true">Loading…</p>}
      </main>
    );
  }
  const s = data.session;
  return (
    <>
      {live.status !== "live" && (
        <div className="banner-offline" role="status">
          Reconnecting…
        </div>
      )}
      <main className="page wide stack">
        <Link to="/waiter">← Floor</Link>
        <div className="spread">
          <h1>Table {s.table_number}</h1>
          <span className="muted">
            {s.party_size} seated · {since(s.opened_at, now)} · {s.status === "bill_requested" ? "Bill requested" : "Active"}
          </span>
        </div>
        <ErrorAlert error={error} />
        {s.allergies ? (
          <div className="allergy-banner spread" role="alert">
            <span>ALLERGIES: {s.allergies}</span>
            <button onClick={() => setEditAllergy(true)}>Edit</button>
          </div>
        ) : (
          <button className="btn-link" onClick={() => setEditAllergy(true)}>
            Record allergies the guest told you
          </button>
        )}

        <section className="card stack" aria-labelledby="pin-h">
          <div className="spread">
            <h2 id="pin-h">Table PIN</h2>
            <div className="row">
              <button onClick={() => setHidePin((h) => !h)} aria-pressed={hidePin}>
                {hidePin ? "Show" : "Hide"}
              </button>
              <button
                disabled={busy}
                onClick={() =>
                  setConfirm({
                    title: "Regenerate PIN?",
                    body: "Phones already verified stay verified. Anyone else needs the new PIN.",
                    run: async () => void (await api.regeneratePIN(sid)),
                  })
                }
              >
                Regenerate
              </button>
            </div>
          </div>
          <div className="pin-big" aria-live="polite">
            {hidePin ? "••••" : s.pin}
          </div>
          <p className="small muted">Tell the guest in person. Never write it down at the table.</p>
        </section>

        <section className="card stack" aria-labelledby="dev-h">
          <h2 id="dev-h">Phones at this table ({s.devices?.filter((d) => d.verified).length ?? 0} verified)</h2>
          <ul className="list-plain">
            {s.devices?.map((d, i) => {
              const locked = d.locked_until && new Date(d.locked_until).getTime() > now;
              return (
                <li key={d.device_id} className="spread">
                  <div>
                    <strong>Phone {i + 1}</strong> · {d.verified ? "verified" : "not verified"}
                    {d.failed_pins > 0 && ` · ${d.failed_pins} wrong PIN${d.failed_pins === 1 ? "" : "s"}`}
                    {locked && <strong style={{ color: "var(--danger)" }}> · LOCKED until {timeOf(d.locked_until!)}</strong>}
                    <div className="small muted">joined {timeOf(d.joined_at)}</div>
                  </div>
                  <div className="row">
                    {locked && (
                      <button disabled={busy} onClick={() => void run(() => api.unlock(sid, d.device_id))}>
                        Unlock
                      </button>
                    )}
                    <button
                      disabled={busy}
                      onClick={() =>
                        setConfirm({
                          title: "Remove this phone?",
                          body: "It is signed out of the table and can’t order. Regenerate the PIN if it was overheard.",
                          run: () => api.removeDevice(sid, d.device_id),
                        })
                      }
                    >
                      Remove
                    </button>
                  </div>
                </li>
              );
            })}
          </ul>
        </section>

        {data.waiting_for_pin.length > 0 && (
          <section className="stack">
            <h2>Waiting for PIN ({data.waiting_for_pin.length})</h2>
            <p className="small muted">A guest is ready to order and needs the table PIN.</p>
            {data.waiting_for_pin.map((o) => (
              <RoundCard key={o.id} order={o} staff />
            ))}
          </section>
        )}

        <section className="stack">
          <div className="spread">
            <h2>Orders</h2>
            <button className="btn-primary" onClick={() => setComposing(true)} disabled={s.status === "closed"}>
              Add order
            </button>
          </div>
          {data.rounds.length === 0 && <p className="muted">No rounds yet.</p>}
          {[...data.rounds].reverse().map((o) => (
            <RoundCard key={o.id} order={o} staff />
          ))}
        </section>

        <section className="stack">
          <h2>Bill</h2>
          <BillView bill={data.bill} />
        </section>
      </main>

      {confirm && (
        <Modal title={confirm.title} onClose={() => setConfirm(null)}>
          <p>{confirm.body}</p>
          <div className="row">
            <button onClick={() => setConfirm(null)}>Cancel</button>
            <button className="btn-danger grow" disabled={busy} onClick={() => void run(confirm.run)}>
              Yes
            </button>
          </div>
        </Modal>
      )}
      {editAllergy && (
        <AllergyEditor
          initial={s.allergies ?? ""}
          onClose={() => setEditAllergy(false)}
          onSave={(t) =>
            run(async () => {
              await api.setAllergies(sid, t);
              setEditAllergy(false);
            })
          }
        />
      )}
      {composing && <OrderComposer sessionId={sid} onClose={() => setComposing(false)} onPlaced={() => { setComposing(false); reload(); }} />}
    </>
  );
}

function AllergyEditor(props: { initial: string; onClose: () => void; onSave: (t: string) => Promise<void> }) {
  const [t, setT] = useState(props.initial);
  return (
    <Modal title="Allergies" onClose={props.onClose}>
      <label htmlFor="al">Allergies at this table (shown to the kitchen word for word)</label>
      <textarea id="al" maxLength={200} value={t} onChange={(e) => setT(e.target.value)} />
      <button className="btn-primary btn-block" onClick={() => void props.onSave(t.trim())}>
        Save
      </button>
    </Modal>
  );
}

/** Order on the guest's behalf (W-32): same pricing, kitchen and bill as a guest order. */
function OrderComposer(props: { sessionId: string; onClose: () => void; onPlaced: () => void }) {
  const auth = useAuth();
  const api = useMemo(() => waiterApi(auth.api), [auth.api]);
  const [menu, setMenu] = useState<Menu | null>(null);
  const [cart, setCart] = useState<Cart>(emptyCart);
  const [open, setOpen] = useState<MenuItem | null>(null);
  const [problems, setProblems] = useState<Map<string, LineProblem>>(new Map());
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    api.menu().then(setMenu).catch((e) => setError(errorMessage(e)));
  }, [api]);

  const send = async () => {
    setBusy(true);
    setError(null);
    const { cart: keyed, key } = submissionKey(cart);
    setCart(keyed);
    try {
      await api.order(props.sessionId, toInput(keyed), key);
      props.onPlaced();
    } catch (e) {
      if (e instanceof ApiError && e.code === "order_rejected") {
        setProblems(problemsByUid(keyed, (e.details.lines as LineProblem[]) ?? []));
        setError("Some items changed or are not available; remove them and send again.");
      } else setError(e instanceof NetworkError ? "No connection — try again" : errorMessage(e));
      setBusy(false);
    }
  };

  return (
    <Modal title="Add order for the table" onClose={props.onClose}>
      {!menu && !error && <p aria-busy="true">Loading menu…</p>}
      {cart.entries.length > 0 && (
        <div className="card stack">
          <h3>To send</h3>
          <ul className="list-plain">
            {cart.entries.map((e) => (
              <li key={e.uid} className={"spread" + (problems.has(e.uid) ? " line-problem" : "")}>
                <div>
                  {e.qty} × {e.name}
                  {e.modifier_names.length > 0 && <div className="small muted">{e.modifier_names.join(", ")}</div>}
                  {e.note && <div className="small">Note: “{e.note}”</div>}
                  {problems.get(e.uid) && <div className="small"><strong>{problems.get(e.uid)!.message}</strong></div>}
                </div>
                <button className="btn-link" onClick={() => setCart(removeEntry(cart, e.uid))}>
                  Remove
                </button>
              </li>
            ))}
          </ul>
          <ErrorAlert error={error} />
          <button className="btn-primary btn-block" disabled={busy} onClick={() => void send()}>
            Send to kitchen
          </button>
        </div>
      )}
      {cart.entries.length === 0 && <ErrorAlert error={error} />}
      {menu?.categories.map((c) => (
        <section key={c.id} className="stack">
          <h3>{c.name}</h3>
          {c.items.map((it) => (
            <button key={it.id} className={"card item" + (it.available_now ? "" : " unavailable")} disabled={!it.available_now} onClick={() => setOpen(it)}>
              <span className="grow spread">
                <span>{it.name}{!it.available_now && " — not available"}</span>
                <span>{formatMoney(it.price)}</span>
              </span>
            </button>
          ))}
        </section>
      ))}
      {open && (
        <ItemChooser
          item={open}
          addLabel="Add"
          onClose={() => setOpen(null)}
          onAdd={(ch) => {
            setCart(addEntry(cart, { menu_item_id: open.id, name: open.name, price_version: open.price_version, ...ch }));
            setOpen(null);
          }}
        />
      )}
    </Modal>
  );
}
