import { useState } from "react";
import { Link, useLocation } from "react-router-dom";
import { errorMessage } from "../api/client";
import type { Order } from "../api/types";
import { BillView, ErrorAlert, Modal, RoundCard, timeOf } from "../components/ui";
import { ArrowIcon, CheckIcon, Zigzag } from "./icons";
import { guest } from "./api";
import { AllergyModal } from "./AllergyModal";
import { useSession } from "./Session";

/** My orders: every round with live item status (C-40). */
export function OrdersTab() {
  const { data, sessionId } = useSession();
  const loc = useLocation();
  const placed = (loc.state as { placedRound?: number } | null)?.placedRound;
  const waitingPIN = data.my_pending.filter((o) => o.status === "pending_pin");
  const waitingWaiter = data.my_pending.filter((o) => o.status === "pending_approval");
  const declined = data.my_pending.filter((o) => o.status === "rejected");
  // G-01 / G-02: PLAY GAME while any of the table's dishes is on its way.
  const foodWaiting = data.rounds.some((r) => r.items.some((i) => i.status === "sent" || i.status === "preparing" || i.status === "ready"));
  const canPlay = data.games.enabled && data.verified && data.session.status !== "closed" && foodWaiting;
  return (
    <main className="page stack">
      <h1>Orders</h1>
      {canPlay && (
        <section className="g-feature g-play-card" aria-labelledby="play-h">
          <Zigzag className="g-zig" />
          <h2 id="play-h">Waiting for your food?</h2>
          <p>Play a quick game with friends at your table or any table here. Your order keeps going.</p>
          <Link className="btn" to={`/s/${sessionId}/play`}>
            PLAY GAME
            <ArrowIcon />
          </Link>
        </section>
      )}
      {placed && (
        <div className="alert alert-ok" role="status">
          Round {placed} sent to the kitchen.
        </div>
      )}
      {waitingPIN.length > 0 && (
        <div className="alert alert-warn">Your order is waiting for the table PIN. Open your cart and tap Place order to enter it.</div>
      )}
      {waitingWaiter.map((o) => (
        <div key={o.id} className="alert alert-info stack" role="status">
          <div>
            <strong>Waiting for your waiter to approve this order</strong>
          </div>
          <div className="small">
            {o.items.map((i) => `${i.qty} × ${i.name}`).join(", ")} · sent {timeOf(o.created_at)}
          </div>
        </div>
      ))}
      {declined.map((o) => (
        <div key={o.id} className="alert alert-warn stack" role="status">
          <div>
            <strong>Your waiter declined this order{o.reject_reason ? `: ${o.reject_reason}` : ""}</strong>
          </div>
          <div className="small">{o.items.map((i) => `${i.qty} × ${i.name}`).join(", ")}. Ask them if you’d like anything else.</div>
        </div>
      ))}
      {!data.verified ? (
        <p className="muted">The table’s orders appear here once you’ve entered the table PIN.</p>
      ) : data.rounds.length === 0 ? (
        <p className="muted">No orders yet.</p>
      ) : (
        [...data.rounds].reverse().map((o) => <RoundCard key={o.id} order={o} header={<RoundTracker order={o} />} />)
      )}
    </main>
  );
}

/** Running bill (C-41) and the table's declared allergies, editable (C-21). */
export function BillTab() {
  const { data, sessionId, reload } = useSession();
  const [editing, setEditing] = useState(false);
  const [asking, setAsking] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const billAsked = data.session.status === "bill_requested" || data.open_requests.includes("bill");
  return (
    <main className="page stack">
      <h1>Bill</h1>
      {data.verified &&
        (billAsked ? (
          <div className="alert alert-ok" role="status">
            Bill requested: your waiter will bring it. Anything more you order now waits for their approval.
          </div>
        ) : (
          <section className="g-feature" aria-labelledby="pay-h">
            <Zigzag className="g-zig" />
            <h2 id="pay-h">Ready to pay?</h2>
            <p>Your waiter brings the bill to the table and takes the payment.</p>
            <button onClick={() => setAsking(true)}>
              Request bill
              <ArrowIcon />
            </button>
          </section>
        ))}
      <ErrorAlert error={error} />
      {asking && (
        <Modal title="Ask for the bill?" onClose={() => setAsking(false)}>
          <p>Your waiter will bring the bill. If you order more after this, your waiter approves it before it goes to the kitchen.</p>
          <div className="row">
            <button onClick={() => setAsking(false)}>Not yet</button>
            <button
              className="btn-primary grow"
              onClick={() => {
                guest
                  .serviceRequest(sessionId, "bill")
                  .then(() => {
                    setAsking(false);
                    reload();
                  })
                  .catch((e) => {
                    setAsking(false);
                    setError(errorMessage(e));
                  });
              }}
            >
              Request bill
            </button>
          </div>
        </Modal>
      )}
      <div className="card spread">
        <div>
          <strong>Allergies</strong>
          <div>{data.session.allergies ?? <span className="muted">None declared</span>}</div>
        </div>
        <button onClick={() => setEditing(true)}>Edit</button>
      </div>
      {data.bill ? (
        <BillView bill={data.bill} />
      ) : (
        <p className="muted">The running bill appears here once you’ve entered the table PIN.</p>
      )}
      <p className="small muted">Pay your waiter when you’re ready; they’ll close the bill.</p>
      {editing && (
        <AllergyModal
          initial={data.session.allergies ?? ""}
          firstOrder={false}
          onClose={() => setEditing(false)}
          onSkip={() => setEditing(false)}
          onSave={async (t) => {
            await guest.setAllergies(sessionId, t);
            setEditing(false);
            reload();
          }}
        />
      )}
    </main>
  );
}

// The round's journey in the guest's words; each dish keeps its own status label below.
const STEPS = [
  ["sent", "Received"],
  ["preparing", "Cooking"],
  ["ready", "On its way"],
  ["served", "At your table"],
] as const;

/** Where a round has got to: its least advanced dish that isn't cancelled (the reference's tracker). */
function RoundTracker({ order }: { order: Order }) {
  const live = order.items.filter((i) => i.status !== "voided");
  if (live.length === 0) return null;
  const at = Math.min(...live.map((i) => Math.max(0, STEPS.findIndex(([s]) => s === i.status))));
  return (
    <ol className="g-track" aria-label="Progress">
      {STEPS.map(([key, label], i) => {
        const state = i < at ? "done" : i === at ? (at === STEPS.length - 1 ? "done" : "now") : "";
        return (
          <li key={key} className={state} aria-current={i === at ? "step" : undefined}>
            <span className="g-step">{state === "done" && <CheckIcon />}</span>
            {label}
          </li>
        );
      })}
    </ol>
  );
}
