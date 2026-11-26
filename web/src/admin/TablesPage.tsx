import { useState } from "react";
import { ErrorAlert, Modal } from "../components/ui";
import { downloadFile } from "../lib/download";
import { useAuth } from "../waiter/auth";
import type { AdminTable, Area } from "./api";
import { Confirm, Loading, useAction, useAdmin, useLoad } from "./common";

// A-03: areas, tables, and their QR codes (one PNG per table, or printable cards for all).

const fileSafe = (s: string) => s.replace(/[^A-Za-z0-9_-]+/g, "_");

export function TablesPage() {
  const api = useAdmin();
  const { header } = useAuth();
  const data = useLoad(async () => {
    const [a, t] = await Promise.all([api.areas(), api.tables()]);
    return { areas: a.areas, tables: t.tables };
  }, [api]);
  const [editTable, setEditTable] = useState<AdminTable | "new" | null>(null);
  const [confirm, setConfirm] = useState<{ title: string; body: string; label: string; danger?: boolean; go: () => Promise<unknown> } | null>(null);
  const a = useAction();
  const d = data.data;
  if (!d) return <main className="page wide"><Loading error={data.error} /></main>;

  return (
    <main className="page wide stack">
      <div className="spread">
        <h1>Tables &amp; QR codes</h1>
        <span className="row">
          <button
            disabled={d.tables.length === 0 || a.busy}
            onClick={() => void a.run(() => downloadFile("/api/v1/admin/tables/qr-cards.pdf", header(), "table-qr-cards.pdf"))}
          >
            Download QR cards (PDF)
          </button>
          <button className="btn-primary" disabled={d.areas.length === 0} onClick={() => setEditTable("new")}>
            Add table
          </button>
        </span>
      </div>
      <ErrorAlert error={a.error} />
      <Areas areas={d.areas} onChange={data.reload} />
      {d.areas.map((area) => {
        const tables = d.tables.filter((t) => t.area_id === area.id);
        return (
          <section key={area.id} className="card stack" aria-labelledby={`area-${area.id}`}>
            <h2 id={`area-${area.id}`}>{area.name}</h2>
            {tables.length === 0 ? (
              <p className="small muted">No tables in this area.</p>
            ) : (
              <table className="data">
                <thead>
                  <tr>
                    <th scope="col">Table</th>
                    <th scope="col">Seats</th>
                    <th scope="col">Now</th>
                    <th scope="col">Guest link</th>
                    <th scope="col"><span className="sr-only">Actions</span></th>
                  </tr>
                </thead>
                <tbody>
                  {tables.map((t) => (
                    <tr key={t.id}>
                      <td><strong>{t.number}</strong></td>
                      <td>{t.capacity}</td>
                      <td>{t.state === "empty" ? "Empty" : t.state === "reserved" ? "Reserved" : "Booked"}</td>
                      <td className="small">
                        <code>{t.qr_url}</code>
                      </td>
                      <td className="actions">
                        <button
                          disabled={a.busy}
                          onClick={() => void a.run(() => downloadFile(`/api/v1/admin/tables/${t.id}/qr.png?size=1024`, header(), `table-${fileSafe(t.number)}.png`))}
                        >
                          QR image<span className="sr-only"> for {t.number}</span>
                        </button>
                        <button
                          onClick={() =>
                            setConfirm({
                              title: `New QR code for ${t.number}?`,
                              body: "The printed card for this table will stop working. Print and place the new one straight away.",
                              label: "Make a new QR code",
                              danger: true,
                              go: () => api.regenerateQR(t.id).then(data.reload),
                            })
                          }
                        >
                          New QR<span className="sr-only"> for {t.number}</span>
                        </button>
                        <button onClick={() => setEditTable(t)}>
                          Edit<span className="sr-only"> {t.number}</span>
                        </button>
                        <button
                          onClick={() =>
                            setConfirm({
                              title: `Delete table ${t.number}?`,
                              body: "Its QR code stops working. Past bills keep the table number.",
                              label: "Delete",
                              danger: true,
                              go: () => api.deleteTable(t.id).then(data.reload),
                            })
                          }
                        >
                          Delete<span className="sr-only"> {t.number}</span>
                        </button>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            )}
          </section>
        );
      })}
      {editTable && (
        <TableDialog table={editTable === "new" ? null : editTable} areas={d.areas} onClose={() => setEditTable(null)} onDone={() => { setEditTable(null); data.reload(); }} />
      )}
      {confirm && (
        <Confirm title={confirm.title} confirm={confirm.label} danger={confirm.danger} onCancel={() => setConfirm(null)} onConfirm={() => confirm.go().then(() => setConfirm(null))}>
          <p>{confirm.body}</p>
        </Confirm>
      )}
    </main>
  );
}

function Areas({ areas, onChange }: { areas: Area[]; onChange: () => void }) {
  const api = useAdmin();
  const a = useAction();
  const [name, setName] = useState("");
  const [names, setNames] = useState<Record<string, string>>({});
  return (
    <section className="card stack" aria-labelledby="areas-h">
      <h2 id="areas-h">Areas</h2>
      <p className="small muted">Sections of the floor, such as Indoor or Terrace. Add an area before its tables.</p>
      <ul className="list-plain">
        {areas.map((ar) => {
          const v = names[ar.id] ?? ar.name;
          return (
            <li key={ar.id} className="row">
              <input aria-label={`Name of area ${ar.name}`} value={v} onChange={(e) => setNames({ ...names, [ar.id]: e.target.value })} style={{ maxWidth: 260 }} />
              <button disabled={v === ar.name || !v.trim() || a.busy} onClick={() => void a.run(() => api.updateArea(ar.id, { name: v.trim() }).then(onChange))}>
                Rename<span className="sr-only"> {ar.name}</span>
              </button>
              <button disabled={a.busy} onClick={() => void a.run(() => api.deleteArea(ar.id).then(onChange))}>
                Delete<span className="sr-only"> area {ar.name}</span>
              </button>
            </li>
          );
        })}
      </ul>
      <div className="row">
        <input aria-label="New area name" placeholder="e.g. Terrace" value={name} onChange={(e) => setName(e.target.value)} style={{ maxWidth: 260 }} />
        <button
          disabled={!name.trim() || a.busy}
          onClick={() =>
            void a.run(async () => {
              await api.createArea({ name: name.trim(), sort: areas.length });
              setName("");
              onChange();
            })
          }
        >
          Add area
        </button>
      </div>
      <ErrorAlert error={a.error} />
    </section>
  );
}

function TableDialog(props: { table: AdminTable | null; areas: Area[]; onClose: () => void; onDone: () => void }) {
  const api = useAdmin();
  const a = useAction();
  const t = props.table;
  const [number, setNumber] = useState(t?.number ?? "");
  const [area, setArea] = useState(t?.area_id ?? props.areas[0]?.id ?? "");
  const [cap, setCap] = useState(String(t?.capacity ?? 4));
  const capacity = Number(cap);
  const ok = number.trim() && area && Number.isInteger(capacity) && capacity >= 1 && capacity <= 50;
  return (
    <Modal title={t ? `Edit table ${t.number}` : "Add table"} onClose={props.onClose}>
      <div className="field">
        <label htmlFor="tn">Table number or name</label>
        <input id="tn" maxLength={20} placeholder="e.g. T12" value={number} onChange={(e) => setNumber(e.target.value)} />
      </div>
      <div className="row">
        <div className="field">
          <label htmlFor="ta">Area</label>
          <select id="ta" value={area} onChange={(e) => setArea(e.target.value)}>
            {props.areas.map((ar) => (
              <option key={ar.id} value={ar.id}>
                {ar.name}
              </option>
            ))}
          </select>
        </div>
        <div className="field">
          <label htmlFor="tc">Seats</label>
          <input id="tc" type="number" min={1} max={50} value={cap} onChange={(e) => setCap(e.target.value)} style={{ width: 100 }} />
        </div>
      </div>
      {!t && <p className="small muted">A QR code is made for the table automatically.</p>}
      <ErrorAlert error={a.error} />
      <button
        className="btn-primary btn-block"
        disabled={!ok || a.busy}
        onClick={() =>
          void a.run(async () => {
            const body = { number: number.trim(), area_id: area, capacity };
            if (t) await api.updateTable(t.id, body);
            else await api.createTable(body);
            props.onDone();
          })
        }
      >
        {t ? "Save table" : "Add table"}
      </button>
    </Modal>
  );
}
