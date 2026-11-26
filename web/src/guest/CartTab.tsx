import { useEffect, useState } from "react";
import { useNavigate } from "react-router-dom";
import { ApiError, NetworkError, errorMessage } from "../api/client";
import type { LineProblem, MenuItem, PricedLine, Quote } from "../api/types";
import { TagPicker } from "../components/ItemChooser";
import { ErrorAlert, Tags } from "../components/ui";
import {
  acceptCurrent,
  emptyCart,
  fingerprint,
  problemsByUid,
  pruneTags,
  removeEntry,
  roundTags,
  setRoundTags,
  submissionKey,
  toInput,
  updateQty,
} from "../lib/cart";
import { allergyAsked, markAllergyAsked } from "../lib/device";
import { formatMoney } from "../lib/money";
import { guest } from "./api";
import { AllergyModal } from "./AllergyModal";
import { PinPad } from "./PinPad";
import { useSession } from "./Session";

interface PinState {
  error: string | null;
  attemptsLeft: number | null;
  lockedUntil: string | null;
}

export function CartTab() {
  const { sessionId, data, menu, cart, setCart, reload } = useSession();
  const nav = useNavigate();
  const [quote, setQuote] = useState<Quote | null>(null);
  const [problems, setProblems] = useState<Map<string, LineProblem>>(new Map());
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [askAllergy, setAskAllergy] = useState(false);
  const [pin, setPin] = useState<PinState | null>(null);
  const fp = fingerprint(cart);
  const offered = menu?.dietary_tags ?? [];

  // An admin can change the tag list: drop tags that are no longer offered (C-24).
  useEffect(() => {
    if (!menu) return;
    const pruned = pruneTags(cart, menu.dietary_tags);
    if (pruned !== cart) setCart(pruned);
  }, [menu, cart, setCart]);

  // Server-priced preview (C-15): re-quoted whenever the cart or the menu changes.
  useEffect(() => {
    if (cart.entries.length === 0) {
      setQuote(null);
      setProblems(new Map());
      return;
    }
    let cancelled = false;
    guest
      .quote(sessionId, toInput(cart))
      .then((q) => {
        if (cancelled) return;
        setQuote(q);
        setProblems(problemsByUid(cart, q.problems));
      })
      .catch(() => !cancelled && setQuote(null));
    return () => {
      cancelled = true;
    };
  }, [fp, menu?.generated_at, sessionId]);

  const priced = new Map<number, PricedLine>((quote?.lines ?? []).map((l) => [l.index, l]));
  const findItem = (id: string): MenuItem | undefined =>
    menu?.categories.flatMap((c) => c.items).find((i) => i.id === id);

  const place = async (pinValue?: string) => {
    setBusy(true);
    setError(null);
    const { cart: keyed, key } = submissionKey(cart);
    if (keyed !== cart) setCart(keyed);
    try {
      const r = await guest.place(sessionId, toInput(keyed), key, pinValue, roundTags(keyed));
      if (r.status === "pin_required") {
        setPin({ error: null, attemptsLeft: null, lockedUntil: null });
      } else if (r.status === "awaiting_approval") {
        // After Request bill a new round waits for the waiter (B-04).
        setPin(null);
        setCart(emptyCart());
        reload();
        nav(`/s/${sessionId}/orders`, { state: { awaitingApproval: true } });
      } else {
        setPin(null);
        setCart(emptyCart());
        reload();
        nav(`/s/${sessionId}/orders`, { state: { placedRound: r.order.round_no } });
      }
    } catch (e) {
      if (e instanceof NetworkError) {
        setError("No connection — try again"); // same key, so a retry can't duplicate (5.6)
      } else if (e instanceof ApiError) {
        switch (e.code) {
          case "order_rejected":
            setPin(null);
            setProblems(problemsByUid(keyed, (e.details.lines as LineProblem[]) ?? []));
            setError("Some items changed or are not available. Please check the highlighted lines.");
            break;
          case "pin_incorrect":
            setPin({ error: e.message, attemptsLeft: Number(e.details.attempts_left ?? 0), lockedUntil: null });
            break;
          case "pin_locked":
            setPin({ error: e.message, attemptsLeft: 0, lockedUntil: String(e.details.locked_until ?? "") || null });
            break;
          case "validation_failed":
            // Most likely a round tag the outlet no longer offers; the menu refresh drops it.
            setPin(null);
            setError(e.message === "One or more fields are invalid" ? "Something in your order changed. Please check it and try again." : e.message);
            break;
          case "round_rejected":
          case "order_expired":
          case "idempotency_key_reused":
            setPin(null);
            setCart({ ...keyed, pendingKey: null, pendingFor: null });
            setError("Your order wasn’t sent. Please tap Place order again.");
            break;
          default:
            setPin(null);
            setError(e.message);
        }
      } else {
        setError(errorMessage(e));
      }
    } finally {
      setBusy(false);
    }
  };

  const onPlace = () => {
    if (!allergyAsked(sessionId)) setAskAllergy(true);
    else void place();
  };

  if (cart.entries.length === 0) {
    return (
      <main className="page stack">
        <h1>Your cart</h1>
        <div className="card">
          <p className="muted" style={{ margin: 0 }}>
            Your cart is empty. Add dishes from the menu.
          </p>
        </div>
      </main>
    );
  }
  return (
    <main className="page stack">
      <h1>Your cart</h1>
      <div className="g-tray">
      {cart.entries.map((e) => {
        const line = priced.get(cart.entries.indexOf(e));
        const prob = problems.get(e.uid);
        const item = findItem(e.menu_item_id);
        return (
          <div key={e.uid} className={"card g-line" + (prob ? " line-problem" : "")}>
            <div className="g-line-head">
              <span className="g-line-name">{e.name}</span>
              <span className="g-line-price">{line ? formatMoney(line.line_total) : "—"}</span>
            </div>
            {e.modifier_names.length > 0 && <div className="small muted">{e.modifier_names.join(", ")}</div>}
            {e.note && <div className="small">Note: “{e.note}”</div>}
            <Tags tags={e.tags} />
            {prob && (
              <div className="small" role="alert">
                <strong>{prob.message}</strong>
                {prob.reason === "price_changed" && prob.current_price !== undefined && <> · now {formatMoney(prob.current_price)} before options</>}
              </div>
            )}
            <div className="spread">
              <div className="qty" role="group" aria-label={`Quantity of ${e.name}`}>
                <button onClick={() => setCart(updateQty(cart, e.uid, e.qty - 1))} aria-label={`One fewer ${e.name}`}>−</button>
                <output>{e.qty}</output>
                <button onClick={() => setCart(updateQty(cart, e.uid, e.qty + 1))} aria-label={`One more ${e.name}`}>+</button>
              </div>
              <div className="row">
                {prob?.reason === "price_changed" && item && (
                  <button onClick={() => setCart(acceptCurrent(cart, e.uid, item))}>Use new price</button>
                )}
                <button className="btn-link" onClick={() => setCart(removeEntry(cart, e.uid))}>
                  Remove
                </button>
              </div>
            </div>
          </div>
        );
      })}
      </div>

      {offered.length > 0 && (
        <div className="card">
          <TagPicker legend="Dietary preferences for the whole order" offered={offered} value={cart.tags ?? []} onChange={(t) => setCart(setRoundTags(cart, t))} />
        </div>
      )}

      <div className="card totals">
        <span>Subtotal</span>
        <strong>{quote ? formatMoney(quote.subtotal) : "—"}</strong>
        <span className="small muted" style={{ gridColumn: "1 / -1" }}>
          Taxes are added on the bill
        </span>
      </div>
      <ErrorAlert error={error} />
      {data.session.status === "bill_requested" && (
        <div className="alert alert-info">The bill has been requested, so your waiter will approve this order before it goes to the kitchen.</div>
      )}
      <button className="btn-primary btn-block" onClick={onPlace} disabled={busy || data.session.status === "closed"}>
        {busy ? "Sending…" : data.session.status === "bill_requested" ? "Send for approval" : "Place order"}
      </button>
      {!data.verified && <p className="small muted center">You’ll be asked for the table PIN from your waiter.</p>}

      {askAllergy && (
        <AllergyModal
          initial={data.session.allergies ?? ""}
          firstOrder
          onClose={() => setAskAllergy(false)}
          onSkip={() => {
            markAllergyAsked(sessionId);
            setAskAllergy(false);
            void place();
          }}
          onSave={async (text) => {
            await guest.setAllergies(sessionId, text);
            markAllergyAsked(sessionId);
            setAskAllergy(false);
            reload();
            void place();
          }}
        />
      )}
      {pin && (
        <PinPad
          busy={busy}
          error={pin.error}
          attemptsLeft={pin.attemptsLeft}
          lockedUntil={pin.lockedUntil}
          onClose={() => setPin(null)}
          onSubmit={(p) => void place(p)}
        />
      )}
    </main>
  );
}
