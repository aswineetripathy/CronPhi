import { useState } from "react";
import { useLocation } from "react-router-dom";
import { BillView, RoundCard } from "../components/ui";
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
  return (
    <main className="page stack">
      <h1>Bill</h1>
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
