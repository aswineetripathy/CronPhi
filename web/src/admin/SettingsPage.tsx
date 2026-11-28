import { useEffect, useState } from "react";
import { ErrorAlert } from "../components/ui";
import type { Outlet, OutletSettings } from "./api";
import { Loading, useAction, useAdmin, useLoad } from "./common";

// A-06: outlet details (printed on bills) and the operating limits from 10.2 and 10.5.

const NUMBERS: [keyof OutletSettings, string, string, number, number][] = [
  ["seat_request_expiry_minutes", "Seat request expires after (minutes)", "A table request no waiter confirms is cancelled.", 1, 60],
  ["pending_pin_expiry_minutes", "Order waiting for the PIN expires after (minutes)", "", 1, 60],
  ["pin_lockout_attempts", "Wrong table PINs before a phone is locked", "", 3, 20],
  ["pin_lockout_minutes", "Phone lockout (minutes)", "", 1, 120],
  ["table_pin_regen_attempts", "Wrong PINs at one table before its PIN is changed", "Counted across all phones at the table.", 5, 100],
];

export function SettingsPage() {
  const api = useAdmin();
  const cur = useLoad(() => api.settings(), [api]);
  const [f, setF] = useState<Outlet | null>(null);
  const [saved, setSaved] = useState(false);
  const a = useAction();
  useEffect(() => {
    if (cur.data) setF(cur.data);
  }, [cur.data]);
  if (!f) return <main className="page"><Loading error={cur.error} /></main>;
  const set = (p: Partial<Outlet>) => {
    setSaved(false);
    setF({ ...f, ...p });
  };
  const setS = (p: Partial<OutletSettings>) => set({ settings: { ...f.settings, ...p } });
  const gstinOk = f.gstin === "" || /^[0-9A-Z]{15}$/.test(f.gstin);
  const numbersOk = NUMBERS.every(([k, , , lo, hi]) => {
    const v = f.settings[k] as number;
    return Number.isInteger(v) && v >= lo && v <= hi;
  });
  const tags = f.settings.dietary_tags ?? [];
  const tagsOk = tags.length <= 20 && tags.every((t) => t.trim() && t.trim().length <= 30) && new Set(tags.map((t) => t.trim().toLowerCase())).size === tags.length;
  const ok = tagsOk && f.name.trim() && gstinOk && f.timezone.trim() && /^\d{2}:\d{2}$/.test(f.settings.closing_time) && numbersOk;

  return (
    <main className="page stack">
      <h1>Settings</h1>
      <form
        className="stack"
        onSubmit={(e) => {
          e.preventDefault();
          void a.run(async () => {
            const r = await api.updateSettings({ name: f.name.trim(), gstin: f.gstin, timezone: f.timezone.trim(), settings: f.settings });
            setF(r);
            setSaved(true);
          });
        }}
      >
        <section className="card stack" aria-labelledby="o-h">
          <h2 id="o-h">Restaurant (printed on bills)</h2>
          <div className="field">
            <label htmlFor="on">Name</label>
            <input id="on" maxLength={120} value={f.name} onChange={(e) => set({ name: e.target.value })} />
          </div>
          <div className="field">
            <label htmlFor="oa">Address</label>
            <textarea id="oa" maxLength={300} rows={2} value={f.settings.address} onChange={(e) => setS({ address: e.target.value })} />
          </div>
          <div className="field">
            <label htmlFor="og">GSTIN</label>
            <input id="og" maxLength={15} value={f.gstin} onChange={(e) => set({ gstin: e.target.value.toUpperCase() })} />
            {!gstinOk && <div className="hint" style={{ color: "var(--danger)" }}>A GSTIN is 15 letters and digits.</div>}
          </div>
          <div className="field">
            <label htmlFor="otz">Time zone</label>
            <input id="otz" value={f.timezone} onChange={(e) => set({ timezone: e.target.value })} placeholder="Asia/Kolkata" />
            <div className="hint">Used for menu time windows, the financial year and reports.</div>
          </div>
          <div className="field">
            <label htmlFor="or">Bill rounding</label>
            <select id="or" value={f.settings.rounding} onChange={(e) => setS({ rounding: e.target.value as OutletSettings["rounding"] })}>
              <option value="nearest_rupee">To the nearest rupee</option>
              <option value="none">No rounding</option>
            </select>
          </div>
        </section>

        <DietaryTags tags={f.settings.dietary_tags ?? []} onChange={(dietary_tags) => setS({ dietary_tags })} />

        <section className="card stack" aria-labelledby="g-h">
          <h2 id="g-h">Games while guests wait</h2>
          <label className="row" style={{ fontWeight: 400 }}>
            <input type="checkbox" checked={f.settings.games_enabled ?? true} onChange={(e) => setS({ games_enabled: e.target.checked })} />
            Show PLAY GAME to guests whose food is on its way
          </label>
          <p className="small muted" style={{ margin: 0 }}>
            Turning it off hides the button and stops new rooms; games already running finish.
          </p>
        </section>

        <section className="card stack" aria-labelledby="l-h">
          <h2 id="l-h">Service and security limits</h2>
          <div className="field">
            <label htmlFor="oc">Closing time</label>
            <input id="oc" type="time" value={f.settings.closing_time} onChange={(e) => setS({ closing_time: e.target.value })} style={{ width: 160 }} />
            <div className="hint">Managers are shown tables still open after this.</div>
          </div>
          {NUMBERS.map(([k, label, hint, lo, hi]) => (
            <div className="field" key={k}>
              <label htmlFor={`s-${k}`}>{label}</label>
              <input
                id={`s-${k}`}
                type="number"
                min={lo}
                max={hi}
                value={String(f.settings[k])}
                onChange={(e) => setS({ [k]: e.target.value === "" ? NaN : Number(e.target.value) } as Partial<OutletSettings>)}
                style={{ width: 120 }}
              />
              <div className="hint">
                {hint} {lo}–{hi}.
              </div>
            </div>
          ))}
        </section>
        <ErrorAlert error={a.error} />
        {saved && (
          <div className="alert alert-ok" role="status">
            Settings saved.
          </div>
        )}
        <button className="btn-primary btn-block" type="submit" disabled={!ok || a.busy}>
          Save settings
        </button>
      </form>
    </main>
  );
}

/** C-24: the dietary preference tags guests can put on an order or a dish (e.g. Jain, No garlic). */
function DietaryTags({ tags, onChange }: { tags: string[]; onChange: (t: string[]) => void }) {
  const [draft, setDraft] = useState("");
  const d = draft.trim();
  const dup = tags.some((t) => t.trim().toLowerCase() === d.toLowerCase());
  const add = () => {
    if (!d || dup || d.length > 30 || tags.length >= 20) return;
    onChange([...tags, d]);
    setDraft("");
  };
  return (
    <section className="card stack" aria-labelledby="dt-h">
      <h2 id="dt-h">Dietary preferences</h2>
      <p className="small muted">Guests can tap these on a dish or on the whole order; the kitchen sees them on the ticket. Up to 20.</p>
      {tags.length === 0 && <p className="small">None: guests won’t see dietary preference options.</p>}
      <ul className="tag-list">
        {tags.map((t) => (
          <li key={t}>
            <span className="diet-tag">{t}</span>
            <button type="button" className="btn-link" onClick={() => onChange(tags.filter((x) => x !== t))}>
              Remove<span className="sr-only"> {t}</span>
            </button>
          </li>
        ))}
      </ul>
      <div className="row">
        <label htmlFor="newtag" className="sr-only">
          New dietary preference
        </label>
        <input
          id="newtag"
          maxLength={30}
          placeholder="e.g. Satvik"
          value={draft}
          onChange={(e) => setDraft(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Enter") {
              e.preventDefault();
              add();
            }
          }}
          style={{ maxWidth: 240 }}
        />
        <button type="button" disabled={!d || dup || tags.length >= 20} onClick={add}>
          Add preference
        </button>
        {dup && <span className="small" style={{ color: "var(--danger)" }}>Already listed</span>}
      </div>
    </section>
  );
}
