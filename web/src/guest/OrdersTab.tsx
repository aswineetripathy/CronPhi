import { useState } from "react";
import { useLocation } from "react-router-dom";
import { errorMessage } from "../api/client";
import { BillView, ErrorAlert, Modal, RoundCard } from "../components/ui";
import { guest } from "./api";
import { AllergyModal } from "./AllergyModal";
import { useSession } from "./Session";

/** My orders: every round with live item status (C-40). */
export function OrdersTab() {
  const { data } = useSession();
  const loc = useLocation();
  const placed = (loc.state as { placedRound?: number } | null)?.placedRound;
  return (
    <main className="page stack">
      <h1>Orders</h1>
      {placed && (
        <div className="alert alert-ok" role="status">
          Round {placed} sent to the kitchen.
        </div>
      )}
      {data.my_pending.length > 0 && (
        <div className="alert alert-warn">Your order is waiting for the table PIN. Open your cart and tap Place order to enter it.</div>
      )}
      {!data.verified ? (
        <p className="muted">The table’s orders appear here once you’ve entered the table PIN.</p>
      ) : data.rounds.length === 0 ? (
        <p className="muted">No orders yet.</p>
      ) : (
        [...data.rounds].reverse().map((o) => <RoundCard key={o.id} order={o} />)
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
            Bill requested: your waiter will bring it. Ask them if you’d like to order more.
          </div>
        ) : (
          <button className="btn-primary btn-block" onClick={() => setAsking(true)}>
            Request bill
          </button>
        ))}
      <ErrorAlert error={error} />
      {asking && (
        <Modal title="Ask for the bill?" onClose={() => setAsking(false)}>
          <p>Your waiter will bring the bill. You won’t be able to order more from your phone unless they reopen ordering.</p>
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
