import { useEffect, useId, useRef, useState, type ReactNode } from "react";
import type { Bill, Diet, ItemStatus, Order } from "../api/types";
import { formatMoney, formatRate } from "../lib/money";

export function Modal(props: { title: string; onClose: () => void; children: ReactNode; closeLabel?: string }) {
  const titleId = useId();
  const ref = useRef<HTMLDivElement>(null);
  const { onClose } = props;
  useEffect(() => {
    const prev = document.activeElement as HTMLElement | null;
    ref.current?.focus();
    const onKey = (e: KeyboardEvent) => e.key === "Escape" && onClose();
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("keydown", onKey);
      prev?.focus?.();
    };
  }, [onClose]);
  return (
    <div className="modal-backdrop" onMouseDown={(e) => e.target === e.currentTarget && onClose()}>
      <div className="modal stack" role="dialog" aria-modal="true" aria-labelledby={titleId} tabIndex={-1} ref={ref}>
        <div className="spread">
          <h2 id={titleId}>{props.title}</h2>
          <button className="btn-link" onClick={onClose} aria-label={props.closeLabel ?? "Close"}>
            ✕
          </button>
        </div>
        {props.children}
      </div>
    </div>
  );
}

export function ErrorAlert({ error }: { error: string | null }) {
  if (!error) return null;
  return (
    <div className="alert alert-danger" role="alert">
      {error}
    </div>
  );
}

const dietLabel: Record<Diet, string> = { veg: "Veg", non_veg: "Non-veg", vegan: "Vegan", egg: "Contains egg" };

export function DietMark({ diet }: { diet: Diet }) {
  return <span className={`diet diet-${diet}`}>{dietLabel[diet]}</span>;
}

export function Spice({ level }: { level: number }) {
  if (level <= 0) return null;
  return (
    <span className="small" aria-label={`Spice level ${level} of 5`} title={`Spice level ${level} of 5`}>
      {"🌶".repeat(level)}
    </span>
  );
}

const statusLabel: Record<ItemStatus, string> = {
  pending: "Waiting for PIN",
  sent: "Sent",
  preparing: "Preparing",
  ready: "Ready",
  served: "Served",
  voided: "Cancelled",
};

export function StatusChip({ status, waitingFor }: { status: ItemStatus | "expired"; waitingFor?: Order["status"] }) {
  let label = status === "expired" ? "Expired" : statusLabel[status];
  // An item not yet sent is waiting for whatever its round waits for (B-04: the waiter, not a PIN).
  if (status === "pending" && waitingFor === "pending_approval") label = "Awaiting approval";
  if (status === "pending" && waitingFor === "rejected") label = "Declined";
  return <span className={`chip chip-${status}`}>{label}</span>;
}

/** One round with its items, modifiers, notes and live status (C-40, W-30). */
export function RoundCard({
  order,
  staff,
  actions,
  header,
}: {
  order: Order;
  staff?: boolean;
  /** Per-item buttons (waiter: Served, Void). */
  actions?: (item: Order["items"][number]) => ReactNode;
  header?: ReactNode;
}) {
  const title = order.round_no
    ? `Round ${order.round_no}`
    : order.status === "pending_approval"
      ? "Waiting for approval"
      : order.status === "rejected"
        ? "Declined"
        : "Waiting for PIN";
  return (
    <div className="card stack">
      <div className="spread">
        <h3>
          {title}
          {order.add_on && <span className="chip chip-sent" style={{ marginLeft: 8 }}>ADD-ON</span>}
        </h3>
        <span className="small muted">
          {order.source === "waiter" ? "by waiter" : "from a phone"}
          {staff && order.first_from_device && order.source === "guest" ? " · first from this phone" : ""}
          {order.confirmed_at ? " · " + timeOf(order.confirmed_at) : ""}
        </span>
      </div>
      {header}
      {order.tags?.length > 0 && (
        <div className="small">
          Whole order: <Tags tags={order.tags} />
        </div>
      )}
      <ul className="list-plain">
        {order.items.map((it) => (
          <li key={it.id} className="spread">
            <div>
              <div className={it.status === "voided" ? "struck" : ""}>
                <strong>{it.qty} ×</strong> {it.name}
              </div>
              {it.modifiers.length > 0 && <div className="small muted">{it.modifiers.map((m) => m.name).join(", ")}</div>}
              {it.note && <div className="small">Note: “{it.note}”</div>}
              <Tags tags={it.tags} />
              {it.void_reason && <div className="small">Cancelled: {it.void_reason}</div>}
            </div>
            <div className="row">
              <StatusChip status={it.status} waitingFor={order.status} />
              {actions?.(it)}
            </div>
          </li>
        ))}
      </ul>
    </div>
  );
}

/** The running bill exactly as computed by the server (C-41, W-40). */
export function BillView({ bill }: { bill: Bill }) {
  return (
    <div className="card stack">
      <ul className="list-plain">
        {bill.lines.map((l) => (
          <li key={l.order_item_id} className="spread">
            <div className={l.voided ? "struck" : ""}>
              {l.qty} × {l.name}
              {l.modifiers.length > 0 && <div className="small muted">{l.modifiers.join(", ")}</div>}
              {l.voided && <div className="small">Cancelled{l.void_reason ? `: ${l.void_reason}` : ""}</div>}
            </div>
            <span className={l.voided ? "struck" : ""}>{formatMoney(l.total)}</span>
          </li>
        ))}
      </ul>
      {bill.lines.length === 0 && <p className="muted">Nothing ordered yet.</p>}
      <div className="totals">
        <span>Subtotal</span>
        <span>{formatMoney(bill.subtotal)}</span>
        {bill.discounts.map((d, i) => (
          <DiscountRow key={i} reason={d.reason} amount={d.amount} />
        ))}
        {bill.taxes.map((t) => (
          <TaxRow key={t.tax_class_id + t.rate_bp} name={t.name} rate={t.rate_bp} amount={t.amount} />
        ))}
        {bill.round_off !== 0 && (
          <>
            <span>Round-off</span>
            <span>{formatMoney(bill.round_off)}</span>
          </>
        )}
        <span className="grand">Total</span>
        <span className="grand">{formatMoney(bill.grand_total)}</span>
        {bill.paid > 0 && (
          <>
            <span>Paid</span>
            <span>{formatMoney(bill.paid)}</span>
            <span>Balance</span>
            <span>{formatMoney(bill.balance)}</span>
          </>
        )}
      </div>
    </div>
  );
}

function DiscountRow({ reason, amount }: { reason: string; amount: number }) {
  return (
    <>
      <span>Discount ({reason})</span>
      <span>{formatMoney(-amount)}</span>
    </>
  );
}

function TaxRow({ name, rate, amount }: { name: string; rate: number; amount: number }) {
  return (
    <>
      <span>
        {name} tax {formatRate(rate)}
      </span>
      <span>{formatMoney(amount)}</span>
    </>
  );
}

export function timeOf(iso: string): string {
  return new Date(iso).toLocaleTimeString("en-IN", { hour: "2-digit", minute: "2-digit" });
}

/** "4 min", "1 h 05 min" since iso, refreshed by the caller's clock. */
export function since(iso: string, now: number): string {
  const mins = Math.max(0, Math.floor((now - new Date(iso).getTime()) / 60_000));
  if (mins < 60) return `${mins} min`;
  return `${Math.floor(mins / 60)} h ${String(mins % 60).padStart(2, "0")} min`;
}

/** A clock that ticks every `ms` for elapsed-time labels. */
export function useNow(ms = 15_000): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const t = setInterval(() => setNow(Date.now()), ms);
    return () => clearInterval(t);
  }, [ms]);
  return now;
}

/** Tags shown on a line, a round or a kitchen ticket. */
export function Tags({ tags }: { tags?: string[] }) {
  if (!tags?.length) return null;
  return (
    <span className="diet-tags">
      {tags.map((t) => (
        <span key={t} className="diet-tag">
          {t}
        </span>
      ))}
    </span>
  );
}
