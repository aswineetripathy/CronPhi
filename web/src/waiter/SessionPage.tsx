import { useCallback, useEffect, useMemo, useState } from "react";
import { Link, useParams } from "react-router-dom";
import { ApiError, NetworkError, errorMessage } from "../api/client";
import type { BillDoc, LineProblem, Menu, MenuItem, Order, PaymentMethod, StaffSession } from "../api/types";
import { ItemChooser } from "../components/ItemChooser";
import { BillView, ErrorAlert, Modal, RoundCard, since, timeOf, useNow } from "../components/ui";
import { addEntry, emptyCart, problemsByUid, removeEntry, submissionKey, toInput, type Cart } from "../lib/cart";
import { downloadFile } from "../lib/download";
import { randomId } from "../lib/uuid";
import { formatMoney } from "../lib/money";
import { parseRupees, toRupeeInput } from "../lib/rupees";
import { useDebounced } from "../live/useLive";
import { waiterApi, type Approval } from "./api";
import { useAuth } from "./auth";
import { ManagerApproval } from "./ManagerApproval";
import { DiscountDialog, MoveOrMergeDialog, RemoveDiscountDialog, SplitDialog, type SplitPlan } from "./TableTools";
import { useStaffEvents } from "./live";

type OrderItem = Order["items"][number];

/** The waiter's table screen (W-20..W-23, W-30..W-33, W-40..W-43). */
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
  const [voiding, setVoiding] = useState<OrderItem | null>(null);
  const [paying, setPaying] = useState(false);
  const [closing, setClosing] = useState(false);
  const [tool, setTool] = useState<null | "discount" | "split" | "move" | "merge">(null);
  const [declining, setDeclining] = useState<string | null>(null);
  const [removing, setRemoving] = useState<StaffSession["bill"]["discounts"][number] | null>(null);
  const [payPreset, setPayPreset] = useState<{ amount: number; reference: string; index: number } | null>(null);
  // The split the waiter is collecting, share by share (W-44); kept until every share is paid.
  const [plan, setPlan] = useState<(SplitPlan & { paid: number[] }) | null>(null);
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
  const liveStatus = useStaffEvents((e) => {
    const s = e.data.session_id ?? (e.data.request as { session_id?: string } | undefined)?.session_id;
    if (s === undefined || s === sid) reload();
  }, reload);

  const run = async (fn: () => Promise<unknown>) => {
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
  const closed = s.status === "closed";
  const ready = data.rounds.flatMap((o) => o.items.filter((i) => i.status === "ready"));
  const print = () =>
    void downloadFile(`/api/v1/staff/sessions/${sid}/bill.pdf`, auth.header(), `bill-${s.table_number}.pdf`).catch((e) => setError(errorMessage(e)));

  const itemActions = (it: OrderItem) =>
    closed ? null : (
      <>
        {it.status === "ready" && (
          <button className="btn-primary" disabled={busy} onClick={() => void run(() => api.serve([it.id]))}>
            Served
          </button>
        )}
        {(it.status === "sent" || it.status === "preparing" || it.status === "ready") && (
          <button disabled={busy} onClick={() => setVoiding(it)} aria-label={`Void ${it.name}`}>
            Void
          </button>
        )}
      </>
    );

  return (
    <>
      {liveStatus !== "live" && (
        <div className="banner-offline" role="status">
          Reconnecting…
        </div>
      )}
      <main className="page wide stack">
        <Link className="btn" to="/waiter" style={{ alignSelf: "flex-start" }}>
          ← Floor
        </Link>
        <div className="spread">
          <h1>Table {s.table_number}</h1>
          <span className="muted">
            {s.party_size} seated · {since(s.opened_at, now)} ·{" "}
            {closed ? `Closed · Bill ${data.bill_number}` : s.status === "bill_requested" ? "Bill requested" : "Active"}
          </span>
        </div>
        <ErrorAlert error={error} />
        {s.allergies ? (
          <div className="allergy-banner spread" role="alert">
            <span>ALLERGIES: {s.allergies}</span>
            {!closed && <button onClick={() => setEditAllergy(true)}>Edit</button>}
          </div>
        ) : (
          !closed && (
            <button className="btn-link" onClick={() => setEditAllergy(true)}>
              Record allergies the guest told you
            </button>
          )
        )}

        {data.merged_into && (
          <div className="alert alert-info">
            This table was merged into another. <Link to={`/waiter/sessions/${data.merged_into}`}>Open the merged table</Link>
          </div>
        )}
        {!closed && (
          <div className="row">
            <button onClick={() => setTool("move")}>Move table…</button>
            <button onClick={() => setTool("merge")}>Merge another table in…</button>
            {s.status === "bill_requested" ? (
              <button disabled={busy} onClick={() => void run(() => api.billRequested(sid, false))}>
                Resume ordering
              </button>
            ) : (
              <button disabled={busy} onClick={() => void run(() => api.billRequested(sid, true))}>
                Request bill for the table
              </button>
            )}
          </div>
        )}
        {s.status === "bill_requested" && !closed && (
          <div className="alert alert-info" role="status">
            The bill has been requested: anything more the guests order waits for your approval until you resume ordering.
          </div>
        )}
        {data.awaiting_approval.map((o) => (
          <RoundCard
            key={o.id}
            order={o}
            staff
            header={
              <div className="alert alert-warn stack" role="status">
                <strong>The table ordered this after asking for the bill. Send it to the kitchen?</strong>
                <div className="row">
                  <button className="btn-primary" disabled={busy} onClick={() => void run(() => api.approveRound(o.id))}>
                    Approve and send<span className="sr-only"> this order</span>
                  </button>
                  <button disabled={busy} onClick={() => setDeclining(o.id)}>
                    Decline<span className="sr-only"> this order</span>
                  </button>
                </div>
              </div>
            }
          />
        ))}
        {data.requests.map((r) => (
          <div key={r.id} className="alert alert-warn spread" role="status">
            <strong>
              {r.kind === "call_waiter" ? "The table is calling for a waiter" : "The table asked for the bill"} · {timeOf(r.created_at)}
            </strong>
            <button disabled={busy} onClick={() => void run(() => api.resolveRequest(r.id))}>
              Done
            </button>
          </div>
        ))}

        {ready.length > 0 && !closed && (
          <div className="alert alert-ok spread" role="status">
            <strong>
              {ready.length} item{ready.length === 1 ? "" : "s"} ready to serve
            </strong>
            <button className="btn-primary" disabled={busy} onClick={() => void run(() => api.serve(ready.map((i) => i.id)))}>
              Serve all ready
            </button>
          </div>
        )}

        {!closed && (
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
        )}

        {!closed && (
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
        )}

        {data.waiting_for_pin.length > 0 && !closed && (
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
            {!closed && (
              <button className="btn-primary" onClick={() => setComposing(true)}>
                Add order
              </button>
            )}
          </div>
          {data.rounds.length === 0 && <p className="muted">No rounds yet.</p>}
          {[...data.rounds].reverse().map((o) => (
            <RoundCard key={o.id} order={o} staff actions={itemActions} />
          ))}
        </section>

        <section className="stack">
          <div className="spread">
            <h2>Bill{data.bill_number ? ` ${data.bill_number}` : ""}</h2>
            <button onClick={print}>Print bill</button>
          </div>
          <BillView bill={data.bill} />
          {!closed && data.bill.discounts.length > 0 && (
            <ul className="list-plain card">
              {data.bill.discounts.map((d) => (
                <li key={d.id} className="spread">
                  <span>
                    Discount: {d.reason} ({d.kind === "percent" ? `${d.value / 100}%` : formatMoney(d.value)})
                  </span>
                  <button onClick={() => setRemoving(d)}>Remove</button>
                </li>
              ))}
            </ul>
          )}
          {data.payments.length > 0 && (
            <div className="card">
              <h3>Payments</h3>
              <ul className="list-plain">
                {data.payments.map((p) => (
                  <li key={p.id} className="spread">
                    <span>
                      {p.method.toUpperCase()}
                      {p.reference ? ` · ${p.reference}` : ""} · {timeOf(p.at)}
                    </span>
                    <strong>{formatMoney(p.amount)}</strong>
                  </li>
                ))}
              </ul>
            </div>
          )}
          {plan && !closed && data.bill.balance > 0 && (
            <section className="card stack" aria-label="Split shares">
              <div className="spread">
                <h3>Split: collect each share</h3>
                <button className="btn-link" onClick={() => setPlan(null)}>
                  Clear split
                </button>
              </div>
              <ul className="list-plain">
                {plan.shares.map((sh, i) => (
                  <li key={sh.label} className="spread">
                    <span>
                      <strong>{sh.label}</strong>
                      {sh.items && <span className="small muted"> · {sh.items.join(", ")}</span>}
                    </span>
                    <span className="row">
                      <strong>{formatMoney(sh.amount)}</strong>
                      {plan.paid.includes(i) ? (
                        <span className="chip chip-served">Paid</span>
                      ) : (
                        <button
                          onClick={() => {
                            setPayPreset({ amount: sh.amount, reference: sh.label, index: i });
                            setPaying(true);
                          }}
                        >
                          Record {sh.label.toLowerCase()}
                        </button>
                      )}
                    </span>
                  </li>
                ))}
              </ul>
            </section>
          )}
          {!closed && (
            <div className="row">
              <button className="btn-primary" disabled={data.bill.balance <= 0} onClick={() => setPaying(true)}>
                Record payment
              </button>
              <button onClick={() => setTool("discount")}>Discount…</button>
              <button disabled={data.bill.lines.length === 0} onClick={() => setTool("split")}>
                Split bill…
              </button>
              <button className={data.bill.balance === 0 ? "btn-primary" : ""} onClick={() => setClosing(true)}>
                {data.bill.balance === 0 ? "Close bill" : "Close unpaid…"}
              </button>
            </div>
          )}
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
      {voiding && <VoidDialog item={voiding} onClose={() => setVoiding(null)} onDone={() => { setVoiding(null); reload(); }} />}
      {declining && (
        <DeclineDialog
          onClose={() => setDeclining(null)}
          onDecline={(reason) =>
            run(async () => {
              await api.rejectRound(declining, reason);
              setDeclining(null);
            })
          }
        />
      )}
      {tool === "discount" && <DiscountDialog sessionId={sid} onClose={() => setTool(null)} onDone={() => { setTool(null); reload(); }} />}
      {removing && <RemoveDiscountDialog sessionId={sid} discount={removing} onClose={() => setRemoving(null)} onDone={() => { setRemoving(null); reload(); }} />}
      {tool === "split" && (
        <SplitDialog
          data={data}
          onClose={() => setTool(null)}
          onPayShare={(p, i) => {
            setTool(null);
            setPlan({ ...p, paid: [] });
            setPayPreset({ amount: p.shares[i]!.amount, reference: p.shares[i]!.label, index: i });
            setPaying(true);
          }}
        />
      )}
      {(tool === "move" || tool === "merge") && (
        <MoveOrMergeDialog data={data} mode={tool} onClose={() => setTool(null)} onDone={() => { setTool(null); reload(); }} />
      )}
      {paying && (
        <PaymentDialog
          sessionId={sid}
          balance={data.bill.balance}
          presetAmount={payPreset ? Math.min(payPreset.amount, data.bill.balance) : undefined}
          presetReference={payPreset?.reference}
          onClose={() => {
            setPaying(false);
            setPayPreset(null);
          }}
          onDone={(doc) => {
            // Apply the server's bill at once, so the next payment starts from the new balance.
            setData((d) => (d ? { ...d, bill: doc.bill, payments: doc.payments } : d));
            if (payPreset && plan) setPlan({ ...plan, paid: [...plan.paid, payPreset.index] });
            setPaying(false);
            setPayPreset(null);
            reload();
          }}
        />
      )}
      {closing && (
        <CloseDialog
          sessionId={sid}
          balance={data.bill.balance}
          onClose={() => setClosing(false)}
          onDone={() => {
            setClosing(false);
            reload();
          }}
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

const VOID_REASONS = ["Guest changed mind", "Ordered by mistake", "Took too long", "Dish sent back"];

function VoidDialog(props: { item: OrderItem; onClose: () => void; onDone: () => void }) {
  const auth = useAuth();
  const api = useMemo(() => waiterApi(auth.api), [auth.api]);
  const [reason, setReason] = useState("");
  const [approval, setApproval] = useState<Approval | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const cooking = props.item.status !== "sent";
  const needsApproval = cooking && !(auth.staff?.roles.includes("manager") ?? false);
  const submit = async () => {
    setBusy(true);
    setError(null);
    try {
      await api.void(props.item.id, reason.trim(), cooking ? (approval ?? undefined) : undefined);
      props.onDone();
    } catch (e) {
      setError(errorMessage(e));
      setBusy(false);
    }
  };
  return (
    <Modal title={`Void ${props.item.qty} × ${props.item.name}`} onClose={props.onClose}>
      {cooking && <div className="alert alert-warn">The kitchen has started this item: a manager must approve.</div>}
      <div className="row">
        {VOID_REASONS.map((r) => (
          <button key={r} aria-pressed={reason === r} className={reason === r ? "btn-primary" : ""} onClick={() => setReason(r)}>
            {r}
          </button>
        ))}
      </div>
      <div className="field">
        <label htmlFor="vr">Reason (required)</label>
        <input id="vr" maxLength={200} value={reason} onChange={(e) => setReason(e.target.value)} />
      </div>
      {cooking && <ManagerApproval value={approval} onChange={setApproval} />}
      <ErrorAlert error={error} />
      <button className="btn-danger btn-block" disabled={busy || !reason.trim() || (needsApproval && !approval)} onClick={() => void submit()}>
        Void item
      </button>
      <p className="small muted">It stays on the bill at ₹0 with the reason, and the kitchen sees VOID.</p>
    </Modal>
  );
}

const METHODS: PaymentMethod[] = ["cash", "card", "upi", "other"];

export function PaymentDialog(props: {
  sessionId: string;
  balance: number;
  onClose: () => void;
  onDone: (doc: BillDoc) => void;
  /** Preset from a split share. */
  presetAmount?: number;
  presetReference?: string;
}) {
  const auth = useAuth();
  const api = useMemo(() => waiterApi(auth.api), [auth.api]);
  const [method, setMethod] = useState<PaymentMethod>("cash");
  const [amount, setAmount] = useState(toRupeeInput(props.presetAmount ?? props.balance));
  const [edited, setEdited] = useState(props.presetAmount !== undefined);
  const [reference, setReference] = useState(props.presetReference ?? "");
  // Follow the balance while the waiter hasn't typed an amount (it can change live, e.g. a void).
  useEffect(() => {
    if (!edited) setAmount(toRupeeInput(props.balance));
  }, [props.balance, edited]);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  // One key per payment the waiter is entering, so a retry after a dropped connection can't charge twice.
  const [key] = useState(() => randomId());
  const paise = parseRupees(amount);
  const submit = async () => {
    if (paise === null) return;
    setBusy(true);
    setError(null);
    try {
      props.onDone(await api.pay(props.sessionId, { method, amount: paise, reference: reference.trim() }, key));
    } catch (e) {
      setError(e instanceof NetworkError ? "No connection — try again (it won’t be recorded twice)" : errorMessage(e));
      setBusy(false);
    }
  };
  return (
    <Modal title="Record payment" onClose={props.onClose}>
      <p>
        Balance due: <strong>{formatMoney(props.balance)}</strong>
      </p>
      <div className="row" role="radiogroup" aria-label="Method">
        {METHODS.map((m) => (
          <button key={m} role="radio" aria-checked={method === m} className={method === m ? "btn-primary" : ""} onClick={() => setMethod(m)}>
            {m.toUpperCase()}
          </button>
        ))}
      </div>
      <div className="field">
        <label htmlFor="amt">Amount (₹)</label>
        <input
          id="amt"
          inputMode="decimal"
          value={amount}
          onChange={(e) => {
            setEdited(true);
            setAmount(e.target.value);
          }}
        />
        {paise === null && <div className="hint" style={{ color: "var(--danger)" }}>Enter an amount like 348 or 348.50</div>}
        {paise !== null && paise < props.balance && <div className="hint">Partial payment: {formatMoney(props.balance - paise)} will remain.</div>}
      </div>
      <div className="field">
        <label htmlFor="ref">Reference (card slip, UPI ID…)</label>
        <input id="ref" maxLength={120} value={reference} onChange={(e) => setReference(e.target.value)} />
      </div>
      <ErrorAlert error={error} />
      <button className="btn-primary btn-block" disabled={busy || paise === null || paise <= 0} onClick={() => void submit()}>
        Record {paise !== null ? formatMoney(paise) : ""}
      </button>
    </Modal>
  );
}

function CloseDialog(props: { sessionId: string; balance: number; onClose: () => void; onDone: () => void }) {
  const auth = useAuth();
  const api = useMemo(() => waiterApi(auth.api), [auth.api]);
  const [reason, setReason] = useState("");
  const [approval, setApproval] = useState<Approval | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [done, setDone] = useState<string | null>(null);
  const settled = props.balance === 0;
  const isManager = auth.staff?.roles.includes("manager") ?? false;
  const submit = async () => {
    setBusy(true);
    setError(null);
    try {
      const d = await api.close(props.sessionId, settled ? {} : { reason: reason.trim(), ...(approval ?? {}) });
      setDone(d.number ?? "");
    } catch (e) {
      setError(errorMessage(e));
      setBusy(false);
    }
  };
  if (done !== null) {
    return (
      <Modal title="Bill closed" onClose={props.onDone}>
        <p>
          Bill <strong>{done}</strong> is closed. The table is now Empty and its phones have the final bill.
        </p>
        <Link className="btn btn-primary btn-block" to="/waiter">
          Back to the floor
        </Link>
      </Modal>
    );
  }
  return (
    <Modal title={settled ? "Close the bill?" : "Close an unpaid bill"} onClose={props.onClose}>
      {settled ? (
        <p>The bill is paid in full. Closing writes the bill number, frees the table and signs the table’s phones out.</p>
      ) : (
        <>
          <div className="alert alert-warn">
            {formatMoney(Math.abs(props.balance))} {props.balance > 0 ? "is still due" : "was overpaid"}. Only a manager can close it, with a reason.
          </div>
          <div className="row">
            {["walkout", "comp approved by manager"].map((r) => (
              <button key={r} aria-pressed={reason === r} className={reason === r ? "btn-primary" : ""} onClick={() => setReason(r)}>
                {r}
              </button>
            ))}
          </div>
          <div className="field">
            <label htmlFor="cr">Reason (required)</label>
            <input id="cr" maxLength={200} value={reason} onChange={(e) => setReason(e.target.value)} />
          </div>
          <ManagerApproval value={approval} onChange={setApproval} />
        </>
      )}
      <ErrorAlert error={error} />
      <button
        className={settled ? "btn-primary btn-block" : "btn-danger btn-block"}
        disabled={busy || (!settled && (!reason.trim() || (!isManager && !approval)))}
        onClick={() => void submit()}
      >
        {settled ? "Close bill" : "Close as unpaid"}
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
                  {problems.get(e.uid) && (
                    <div className="small">
                      <strong>{problems.get(e.uid)!.message}</strong>
                    </div>
                  )}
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
                <span>
                  {it.name}
                  {!it.available_now && " — not available"}
                </span>
                <span>{formatMoney(it.price)}</span>
              </span>
            </button>
          ))}
        </section>
      ))}
      {open && (
        <ItemChooser
          item={open}
          dietaryTags={menu?.dietary_tags}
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

/** B-04: decline a round placed after Request bill; the guest's phone shows the reason. */
function DeclineDialog(props: { onClose: () => void; onDecline: (reason: string) => Promise<unknown> }) {
  const [reason, setReason] = useState("");
  const [busy, setBusy] = useState(false);
  return (
    <Modal title="Decline this order?" onClose={props.onClose}>
      <div className="field">
        <label htmlFor="drs">Reason for the guest (optional)</label>
        <input id="drs" maxLength={200} placeholder="e.g. The kitchen has closed" value={reason} onChange={(e) => setReason(e.target.value)} />
      </div>
      <div className="row">
        <button onClick={props.onClose}>Cancel</button>
        <button
          className="btn-danger grow"
          disabled={busy}
          onClick={() => {
            setBusy(true);
            void props.onDecline(reason.trim()).finally(() => setBusy(false));
          }}
        >
          Decline order
        </button>
      </div>
    </Modal>
  );
}
