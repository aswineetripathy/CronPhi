import { useEffect, useState } from "react";
import { ErrorAlert } from "../components/ui";
import type { AuditEntry } from "./api";
import { useAction, useAdmin, useLoad } from "./common";

// A-08: the audit log, read-only, filtered by table, staff, action and date. Every state change
// records who did it, from which device, and when (section 2).

/** Today's date (YYYY-MM-DD) in the outlet's time zone, which is how the server reads the dates:
 *  the browser's own zone can be a different day (an admin abroad, or a UTC machine at night). */
const today = (timeZone: string) => {
  try {
    return new Intl.DateTimeFormat("en-CA", { timeZone, year: "numeric", month: "2-digit", day: "2-digit" }).format(new Date());
  } catch {
    return new Intl.DateTimeFormat("en-CA", { year: "numeric", month: "2-digit", day: "2-digit" }).format(new Date());
  }
};

/** "order_item.voided" → "Order item voided". */
const humanize = (a: string) => {
  const s = a.replace(/[._]/g, " ");
  return s.charAt(0).toUpperCase() + s.slice(1);
};

function who(e: AuditEntry): string {
  const name = e.actor.name || (e.actor.type === "staff" ? "Staff (removed)" : humanize(e.actor.type));
  if (e.actor.type === "guest") return e.device ? "Guest phone" : "Guest";
  if (e.device && e.actor.type !== "device") return `${name} · ${e.device.name}`;
  return name;
}

/** A short line from the "after" record, e.g. reason: Spilled · amount: 230. */
function summary(e: AuditEntry): string {
  const a = e.after;
  if (!a || typeof a !== "object") return "";
  return Object.entries(a as Record<string, unknown>)
    .filter(([k, v]) => v !== null && v !== "" && typeof v !== "object" && !k.endsWith("_id") && k !== "id")
    .slice(0, 4)
    .map(([k, v]) => `${k.replace(/_/g, " ")}: ${String(v)}`)
    .join(" · ");
}

interface Filter {
  from: string;
  to: string;
  table_id: string;
  staff_id: string;
  action: string;
}

export function AuditPage() {
  const api = useAdmin();
  const lists = useLoad(async () => {
    const [t, s, a, o] = await Promise.all([api.tables(), api.staff(), api.auditActions(), api.settings()]);
    return { tables: t.tables, staff: s.staff, actions: a.actions, timezone: o.timezone };
  }, [api]);
  const [f, setF] = useState<Filter>({ from: "", to: "", table_id: "", staff_id: "", action: "" });
  const outletTz = lists.data?.timezone;
  useEffect(() => {
    if (outletTz === undefined) return;
    const d = today(outletTz);
    setF((cur) => (cur.from ? cur : { ...cur, from: d, to: d }));
  }, [outletTz]);
  const [entries, setEntries] = useState<AuditEntry[] | null>(null);
  const [next, setNext] = useState<string | undefined>();
  const [tz, setTz] = useState("");
  const a = useAction();
  const run = (more: boolean) =>
    a.run(async () => {
      const p = await api.audit({ ...f, before: more ? next : undefined });
      setEntries(more && entries ? [...entries, ...p.entries] : p.entries);
      setNext(p.next);
      setTz(p.timezone);
    });
  const families = [...new Set((lists.data?.actions ?? []).map((x) => x.split(".")[0] + "."))];

  return (
    <main className="page wide stack">
      <h1>Audit log</h1>
      <p className="muted">Every change, who made it, from which device and when. Nobody can edit or delete it.</p>
      <form
        className="card row"
        style={{ alignItems: "flex-end" }}
        onSubmit={(e) => {
          e.preventDefault();
          void run(false);
        }}
      >
        <div className="field">
          <label htmlFor="af">From</label>
          <input id="af" type="date" value={f.from} max={f.to} onChange={(e) => setF({ ...f, from: e.target.value })} />
        </div>
        <div className="field">
          <label htmlFor="at">To</label>
          <input id="at" type="date" value={f.to} min={f.from} onChange={(e) => setF({ ...f, to: e.target.value })} />
        </div>
        <div className="field">
          <label htmlFor="atb">Table</label>
          <select id="atb" value={f.table_id} onChange={(e) => setF({ ...f, table_id: e.target.value })}>
            <option value="">Any table</option>
            {lists.data?.tables.map((t) => (
              <option key={t.id} value={t.id}>
                {t.number}
              </option>
            ))}
          </select>
        </div>
        <div className="field">
          <label htmlFor="as">Staff</label>
          <select id="as" value={f.staff_id} onChange={(e) => setF({ ...f, staff_id: e.target.value })}>
            <option value="">Anyone</option>
            {lists.data?.staff.map((s) => (
              <option key={s.id} value={s.id}>
                {s.name}
              </option>
            ))}
          </select>
        </div>
        <div className="field">
          <label htmlFor="aa">Action</label>
          <select id="aa" value={f.action} onChange={(e) => setF({ ...f, action: e.target.value })}>
            <option value="">Any action</option>
            {families.map((fam) => (
              <optgroup key={fam} label={humanize(fam.slice(0, -1))}>
                <option value={fam}>All {humanize(fam.slice(0, -1)).toLowerCase()} actions</option>
                {lists.data!.actions
                  .filter((x) => x.startsWith(fam))
                  .map((x) => (
                    <option key={x} value={x}>
                      {humanize(x)}
                    </option>
                  ))}
              </optgroup>
            ))}
          </select>
        </div>
        <div className="field">
          <button className="btn-primary" type="submit" disabled={a.busy || !f.from || !f.to}>
            Show
          </button>
        </div>
      </form>
      <ErrorAlert error={a.error ?? lists.error} />
      {entries && (
        <section className="stack" aria-label="Audit entries">
          <p className="small muted">
            {entries.length} {entries.length === 1 ? "entry" : "entries"}
            {next ? " so far" : ""}, newest first · times in {tz}
          </p>
          {entries.length === 0 ? (
            <p>Nothing matches.</p>
          ) : (
            <div className="table-scroll">
              <table className="data audit">
                <thead>
                  <tr>
                    <th scope="col">When</th>
                    <th scope="col">Who</th>
                    <th scope="col">Action</th>
                    <th scope="col">Table</th>
                    <th scope="col">Details</th>
                  </tr>
                </thead>
                <tbody>
                  {entries.map((e) => (
                    <tr key={e.id}>
                      <td className="small" style={{ whiteSpace: "nowrap" }}>
                        {new Date(e.at).toLocaleString(undefined, { timeZone: tz || undefined, dateStyle: "short", timeStyle: "medium" })}
                      </td>
                      <td>{who(e)}</td>
                      <td>
                        <span title={e.action}>{humanize(e.action)}</span>
                      </td>
                      <td>{e.table_number ?? "—"}</td>
                      <td className="small">
                        {summary(e)}
                        <details>
                          <summary>Full record</summary>
                          <pre className="audit-json">{JSON.stringify({ before: e.before, after: e.after, entity: e.entity, entity_id: e.entity_id, ip: e.ip }, null, 2)}</pre>
                        </details>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
          {next && (
            <button disabled={a.busy} onClick={() => void run(true)}>
              Show older entries
            </button>
          )}
        </section>
      )}
    </main>
  );
}
