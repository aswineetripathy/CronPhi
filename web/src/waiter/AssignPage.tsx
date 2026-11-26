import { useCallback, useEffect, useMemo, useState } from "react";
import { Link } from "react-router-dom";
import { errorMessage } from "../api/client";
import type { FloorSnapshot } from "../api/types";
import { ErrorAlert, Modal } from "../components/ui";
import { useDebounced } from "../live/useLive";
import { waiterApi } from "./api";
import { useAuth } from "./auth";
import { useStaffEvents } from "./live";

// W-36: assign tables to waiters at shift start. Pick whose tables you're setting, then tap tables
// to give them to (or take them from) that person. A waiter can only set their own; a manager can
// set anyone's and clear every assignment for a new shift.

export function AssignPage() {
  const auth = useAuth();
  const api = useMemo(() => waiterApi(auth.api), [auth.api]);
  const me = auth.staff!;
  const manager = me.roles.includes("manager");
  const [snap, setSnap] = useState<FloorSnapshot | null>(null);
  const [people, setPeople] = useState<{ id: string; name: string }[]>([]);
  const [who, setWho] = useState(me.id);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [clearing, setClearing] = useState(false);

  const load = useCallback(async () => {
    try {
      setSnap(await api.floor());
    } catch (e) {
      setError(errorMessage(e));
    }
  }, [api]);
  useEffect(() => void load(), [load]);
  const reload = useDebounced(load, 200);
  useStaffEvents(reload, reload);
  useEffect(() => {
    if (manager) api.floorStaff().then((r) => setPeople(r.staff)).catch((e) => setError(errorMessage(e)));
  }, [api, manager]);

  const run = async (fn: () => Promise<unknown>) => {
    setBusy(true);
    setError(null);
    try {
      await fn();
      await load();
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  };

  if (!snap) return <main className="page"><ErrorAlert error={error} />{!error && <p aria-busy="true">Loading…</p>}</main>;
  const whoName = who === me.id ? "you" : (people.find((p) => p.id === who)?.name ?? "—");
  const tiles = snap.areas.flatMap((a) => a.tables);
  const theirs = tiles.filter((t) => t.assigned_to?.id === who).map((t) => t.id);

  return (
    <main className="page wide stack">
      <div className="spread">
        <h1>Assign tables</h1>
        <Link className="btn" to="/waiter">
          Back to the floor
        </Link>
      </div>
      {manager ? (
        <div className="row" style={{ alignItems: "flex-end" }}>
          <div className="field" style={{ margin: 0 }}>
            <label htmlFor="who">Setting the tables of</label>
            <select id="who" value={who} onChange={(e) => setWho(e.target.value)}>
              {people.length === 0 && <option value={me.id}>{me.name}</option>}
              {people.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.name}
                  {p.id === me.id ? " (you)" : ""}
                </option>
              ))}
            </select>
          </div>
          <button disabled={busy || theirs.length === 0} onClick={() => void run(() => api.assign(theirs, null))}>
            Unassign all of {whoName === "you" ? "yours" : `${whoName}’s`}
          </button>
          <span className="grow" />
          <button className="btn-danger" disabled={busy} onClick={() => setClearing(true)}>
            New shift: clear every assignment
          </button>
        </div>
      ) : (
        <p className="muted">Tap your tables. Tables assigned to a colleague can only be changed by a manager.</p>
      )}
      <p className="small" role="status">
        {theirs.length} {theirs.length === 1 ? "table" : "tables"} assigned to {whoName}.
      </p>
      <ErrorAlert error={error} />
      {snap.areas.map((area) => (
        <section key={area.id} className="stack" aria-label={area.name}>
          <h2>{area.name}</h2>
          <div className="grid-tables assign-grid">
            {area.tables.map((t) => {
              const mine = t.assigned_to?.id === who;
              const other = t.assigned_to && !mine;
              return (
                <button
                  key={t.id}
                  className={`tile tile-${t.state}`}
                  aria-pressed={mine}
                  disabled={busy || (!manager && !!other)}
                  onClick={() => void run(() => api.assign([t.id], mine ? null : who))}
                >
                  <div className="spread">
                    <span className="num">{t.number}</span>
                    <strong>{mine ? "✓" : ""}</strong>
                  </div>
                  <div className="small">{t.assigned_to ? (t.assigned_to.id === me.id ? "You" : t.assigned_to.name) : "Unassigned"}</div>
                </button>
              );
            })}
          </div>
        </section>
      ))}
      {clearing && (
        <Modal title="Clear every assignment?" onClose={() => setClearing(false)}>
          <p>Every table becomes unassigned, ready for the new shift.</p>
          <div className="row">
            <button onClick={() => setClearing(false)}>Cancel</button>
            <button
              className="btn-danger grow"
              disabled={busy}
              onClick={() =>
                void run(async () => {
                  await api.clearAssignments();
                  setClearing(false);
                })
              }
            >
              Clear all
            </button>
          </div>
        </Modal>
      )}
    </main>
  );
}
