import { useEffect, useMemo, useState } from "react";
import { useNavigate } from "react-router-dom";
import { ApiError, errorMessage } from "../api/client";
import type { Bill, FloorSnapshot, SplitResult, StaffSession } from "../api/types";
import { ErrorAlert, Modal } from "../components/ui";
import { formatMoney } from "../lib/money";
import { parseRupees } from "../lib/rupees";
import { waiterApi, type Approval } from "./api";
import { useAuth } from "./auth";
import { ManagerApproval } from "./ManagerApproval";

function useWaiterApi() {
  const auth = useAuth();
  return useMemo(() => waiterApi(auth.api), [auth.api]);
}

const isManager = (roles: string[] | undefined) => roles?.includes("manager") ?? false;

/** "12.5" (%) → 1250 basis points, or null. */
function parsePercent(s: string): number | null {
  const m = /^(\d{1,3})(?:\.(\d{1,2}))?$/.exec(s.trim().replace("%", ""));
  if (!m) return null;
  const bp = Number(m[1]) * 100 + Number((m[2] ?? "").padEnd(2, "0"));
  return bp >= 1 && bp <= 10_000 ? bp : null;
}

/** W-41: discount by amount or %, reason required, manager only. */
export function DiscountDialog(props: { sessionId: string; onClose: () => void; onDone: () => void }) {
  const api = useWaiterApi();
  const { staff } = useAuth();
  const [kind, setKind] = useState<"percent" | "amount">("percent");
  const [value, setValue] = useState("");
  const [reason, setReason] = useState("");
  const [approval, setApproval] = useState<Approval | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const parsed = kind === "percent" ? parsePercent(value) : parseRupees(value);
  const needsApproval = !isManager(staff?.roles);
  const submit = async () => {
    if (parsed === null) return;
    setBusy(true);
    setError(null);
    try {
      await api.discount(props.sessionId, { kind, value: parsed, reason: reason.trim(), ...(approval ?? {}) });
      props.onDone();
    } catch (e) {
      setError(errorMessage(e));
      setBusy(false);
    }
  };
  return (
    <Modal title="Add a discount" onClose={props.onClose}>
      <div className="row" role="radiogroup" aria-label="Discount type">
        <button role="radio" aria-checked={kind === "percent"} className={kind === "percent" ? "btn-primary" : ""} onClick={() => setKind("percent")}>
          Percent (%)
        </button>
        <button role="radio" aria-checked={kind === "amount"} className={kind === "amount" ? "btn-primary" : ""} onClick={() => setKind("amount")}>
          Amount (₹)
        </button>
      </div>
      <div className="field">
        <label htmlFor="dv">{kind === "percent" ? "Percent off" : "Amount off (₹)"}</label>
        <input id="dv" inputMode="decimal" value={value} onChange={(e) => setValue(e.target.value)} placeholder={kind === "percent" ? "10" : "100"} />
        {value !== "" && parsed === null && <div className="hint" style={{ color: "var(--danger)" }}>{kind === "percent" ? "Enter 0.01 to 100" : "Enter an amount like 100 or 99.50"}</div>}
      </div>
      <div className="field">
        <label htmlFor="dr">Reason (required)</label>
        <input id="dr" maxLength={200} value={reason} onChange={(e) => setReason(e.target.value)} />
      </div>
      <ManagerApproval value={approval} onChange={setApproval} />
      <ErrorAlert error={error} />
      <button className="btn-primary btn-block" disabled={busy || parsed === null || !reason.trim() || (needsApproval && !approval)} onClick={() => void submit()}>
        Apply discount
      </button>
    </Modal>
  );
}

/** A manager takes a discount off again (the record is kept). */
export function RemoveDiscountDialog(props: { sessionId: string; discount: Bill["discounts"][number]; onClose: () => void; onDone: () => void }) {
  const api = useWaiterApi();
  const { staff } = useAuth();
  const [approval, setApproval] = useState<Approval | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  return (
    <Modal title="Remove discount?" onClose={props.onClose}>
      <p>
        {props.discount.reason}: {formatMoney(-props.discount.amount)}
      </p>
      <ManagerApproval value={approval} onChange={setApproval} />
      <ErrorAlert error={error} />
      <button
        className="btn-danger btn-block"
        disabled={busy || (!isManager(staff?.roles) && !approval)}
        onClick={() => {
          setBusy(true);
          api
            .removeDiscount(props.sessionId, props.discount.id, approval ?? undefined)
            .then(props.onDone)
            .catch((e) => {
              setError(errorMessage(e));
              setBusy(false);
            });
        }}
      >
        Remove discount
      </button>
    </Modal>
  );
}

/** W-44: split equally (what is still due) or by item (the full total). */
export interface SplitPlan {
  shares: { label: string; amount: number; items?: string[] }[];
}

export function SplitDialog(props: { data: StaffSession; onClose: () => void; onPayShare: (plan: SplitPlan, index: number) => void }) {
  const api = useWaiterApi();
  const sid = props.data.session.id;
  const [mode, setMode] = useState<"equal" | "items">("equal");
  const [ways, setWays] = useState(2);
  const lines = props.data.bill.lines.filter((l) => !l.voided);
  const [assign, setAssign] = useState<Record<string, number>>(() => Object.fromEntries(lines.map((l) => [l.order_item_id, 1])));
  const [result, setResult] = useState<SplitResult | null>(null);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    setError(null);
    const body =
      mode === "equal"
        ? { mode, ways }
        : { mode, groups: Array.from({ length: ways }, (_, g) => lines.filter((l) => (assign[l.order_item_id] ?? 1) === g + 1).map((l) => l.order_item_id)) };
    let cancelled = false;
    api
      .split(sid, body as never)
      .then((r) => !cancelled && setResult(r))
      .catch((e) => {
        if (cancelled) return;
        setResult(null);
        setError(e instanceof ApiError && e.code === "bad_split" ? "Give every share at least one item." : errorMessage(e));
      });
    return () => {
      cancelled = true;
    };
  }, [api, sid, mode, ways, JSON.stringify(assign)]);

  return (
    <Modal title="Split the bill" onClose={props.onClose}>
      <div className="row" role="radiogroup" aria-label="How to split">
        <button role="radio" aria-checked={mode === "equal"} className={mode === "equal" ? "btn-primary" : ""} onClick={() => setMode("equal")}>
          Equally
        </button>
        <button role="radio" aria-checked={mode === "items"} className={mode === "items" ? "btn-primary" : ""} onClick={() => setMode("items")}>
          By item
        </button>
      </div>
      <div className="qty" role="group" aria-label="Number of shares">
        <button onClick={() => setWays((w) => Math.max(2, w - 1))} aria-label="Fewer shares">−</button>
        <output>{ways} shares</output>
        <button onClick={() => setWays((w) => Math.min(mode === "items" ? Math.max(2, lines.length) : 20, w + 1))} aria-label="More shares">+</button>
      </div>
      {mode === "items" && (
        <ul className="list-plain card">
          {lines.map((l) => (
            <li key={l.order_item_id} className="spread">
              <span>
                {l.qty} × {l.name} <span className="muted small">{formatMoney(l.total)}</span>
              </span>
              <label className="row" style={{ margin: 0, fontWeight: 400 }}>
                <span className="sr-only">Share for {l.name}</span>
                <select
                  value={assign[l.order_item_id] ?? 1}
                  onChange={(e) => setAssign((a) => ({ ...a, [l.order_item_id]: Number(e.target.value) }))}
                  style={{ width: 120 }}
                >
                  {Array.from({ length: ways }, (_, g) => (
                    <option key={g} value={g + 1}>
                      Share {g + 1}
                    </option>
                  ))}
                </select>
              </label>
            </li>
          ))}
        </ul>
      )}
      <ErrorAlert error={error} />
      {result && (
        <div className="card stack">
          <p className="small muted">
            {mode === "equal" ? `Splitting what is still due: ${formatMoney(result.balance)}` : `Splitting the full total: ${formatMoney(result.grand_total)}`}
          </p>
          {result.note && <div className="alert alert-warn">{result.note}</div>}
          <ul className="list-plain">
            {result.shares.map((s, i) => (
              <li key={s.label} className="spread">
                <span>
                  <strong>{s.label}</strong>
                  {s.items && <span className="small muted"> · {s.items.join(", ")}</span>}
                </span>
                <span className="row">
                  <strong>{formatMoney(s.amount)}</strong>
                  <button onClick={() => props.onPayShare({ shares: result.shares }, i)}>Record this share</button>
                </span>
              </li>
            ))}
          </ul>
        </div>
      )}
    </Modal>
  );
}

/** W-35 / 10.5: move the party to a free table, or merge another table's session into this one. */
export function MoveOrMergeDialog(props: { data: StaffSession; mode: "move" | "merge"; onClose: () => void; onDone: () => void }) {
  const api = useWaiterApi();
  const nav = useNavigate();
  const [floor, setFloor] = useState<FloorSnapshot | null>(null);
  const [confirmReserved, setConfirmReserved] = useState<{ id: string; number: string } | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    api.floor().then(setFloor).catch((e) => setError(errorMessage(e)));
  }, [api]);
  const sid = props.data.session.id;
  const tiles = floor?.areas.flatMap((a) => a.tables) ?? [];
  const choices =
    props.mode === "move"
      ? tiles.filter((t) => t.state !== "booked")
      : tiles.filter((t) => t.session && t.session.id !== sid && t.session.status !== "closed");

  const run = async (fn: () => Promise<unknown>) => {
    setBusy(true);
    setError(null);
    try {
      await fn();
      props.onDone();
    } catch (e) {
      if (e instanceof ApiError && e.code === "reserved_table") {
        setBusy(false);
        return;
      }
      setError(errorMessage(e));
      setBusy(false);
    }
  };

  return (
    <Modal title={props.mode === "move" ? `Move table ${props.data.session.table_number}` : `Merge into table ${props.data.session.table_number}`} onClose={props.onClose}>
      <p className="muted">
        {props.mode === "move"
          ? "Orders, the bill, the guests’ phones and the PIN move with the party. This table becomes Empty."
          : "The other table’s orders, phones and allergies join this bill; that table becomes Empty. Tables that have already paid part of their bill can’t be merged."}
      </p>
      {!floor && !error && <p aria-busy="true">Loading tables…</p>}
      {floor && choices.length === 0 && <p>{props.mode === "move" ? "No free tables." : "No other occupied tables."}</p>}
      <div className="row">
        {choices.map((t) => (
          <button
            key={t.id}
            disabled={busy}
            onClick={() =>
              props.mode === "move"
                ? t.state === "reserved"
                  ? setConfirmReserved({ id: t.id, number: t.number })
                  : void run(() => api.moveSession(sid, t.id))
                : void run(() => api.merge(sid, t.session!.id))
            }
          >
            {t.number}{" "}
            <span className="small">
              ({t.state === "reserved" ? "reserved" : props.mode === "merge" ? `${t.session!.party_size} seated` : `seats ${t.capacity}`})
            </span>
          </button>
        ))}
      </div>
      {confirmReserved && (
        <div className="alert alert-warn stack">
          <span>Table {confirmReserved.number} is reserved. Move this party there anyway?</span>
          <div className="row">
            <button onClick={() => setConfirmReserved(null)}>No</button>
            <button className="btn-primary" disabled={busy} onClick={() => void run(() => api.moveSession(sid, confirmReserved.id, true))}>
              Yes, move here
            </button>
          </div>
        </div>
      )}
      <ErrorAlert error={error} />
      <button className="btn-link" onClick={() => nav("/waiter")}>
        Back to the floor
      </button>
    </Modal>
  );
}
