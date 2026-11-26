import { useState } from "react";
import { errorMessage } from "../api/client";
import type { Diet, MenuCategory, MenuItem, ModifierGroup } from "../api/types";
import { DietMark, ErrorAlert, Modal } from "../components/ui";
import { formatMoney } from "../lib/money";
import { parseRupees, toRupeeInput } from "../lib/rupees";
import type { AdminMenu, ItemInput, TaxClass } from "./api";
import { Confirm, Loading, parsePercent, percentInput, useAction, useAdmin, useLoad } from "./common";

// A-01: tax classes, categories (with optional time windows), dishes, option groups and options.
// Deleting archives: past orders and bills keep their snapshots.

const DIETS: [Diet, string][] = [
  ["veg", "Veg"],
  ["non_veg", "Non-veg"],
  ["vegan", "Vegan"],
  ["egg", "Contains egg"],
];

/** Signed rupees ("-20", "30.50") for option price changes. */
function parseDelta(s: string): number | null {
  const t = s.trim();
  const neg = t.startsWith("-");
  const v = parseRupees(neg ? t.slice(1) : t.replace(/^\+/, ""));
  return v === null ? null : neg ? -v : v;
}

export function MenuAdmin() {
  const api = useAdmin();
  const menu = useLoad(() => api.menu(), [api]);
  const [editCat, setEditCat] = useState<MenuCategory | "new" | null>(null);
  const [editItem, setEditItem] = useState<{ item: MenuItem | null; categoryId: string } | null>(null);
  const [confirm, setConfirm] = useState<{ title: string; body: string; go: () => Promise<unknown> } | null>(null);
  const a = useAction();
  const m = menu.data;
  if (!m) return <main className="page wide"><Loading error={menu.error} /></main>;
  const taxName = (id: string) => m.tax_classes.find((t) => t.id === id)?.name ?? "—";

  return (
    <main className="page wide stack">
      <h1>Menu</h1>
      <TaxClasses classes={m.tax_classes} onChange={menu.reload} />

      <div className="spread">
        <h2>Categories and dishes</h2>
        <button className="btn-primary" onClick={() => setEditCat("new")}>
          Add category
        </button>
      </div>
      <ErrorAlert error={a.error} />
      {m.categories.length === 0 && <p className="muted">No categories yet. Add a tax class, then a category, then its dishes.</p>}
      {m.categories.map((c) => (
        <section key={c.id} className="card stack" aria-labelledby={`cat-${c.id}`}>
          <div className="spread">
            <div>
              <h3 id={`cat-${c.id}`}>{c.name}</h3>
              <span className="small muted">
                {c.available_from ? `Served ${c.available_from}–${c.available_to}` : "Served all day"}
                {!c.available_now && " · not being served right now"}
              </span>
            </div>
            <span className="row">
              <button onClick={() => setEditItem({ item: null, categoryId: c.id })}>
                Add dish<span className="sr-only"> to {c.name}</span>
              </button>
              <button onClick={() => setEditCat(c)}>
                Edit<span className="sr-only"> category {c.name}</span>
              </button>
              <button
                onClick={() =>
                  setConfirm({
                    title: `Delete category ${c.name}?`,
                    body: c.items.length ? "Its dishes must be moved or deleted first." : "Guests will no longer see it.",
                    go: () => api.deleteCategory(c.id).then(menu.reload),
                  })
                }
              >
                Delete<span className="sr-only"> category {c.name}</span>
              </button>
            </span>
          </div>
          {c.items.length === 0 ? (
            <p className="small muted">No dishes.</p>
          ) : (
            <table className="data">
              <thead>
                <tr>
                  <th scope="col">Dish</th>
                  <th scope="col">Price</th>
                  <th scope="col">Tax</th>
                  <th scope="col">Prep</th>
                  <th scope="col">Options</th>
                  <th scope="col">Available</th>
                  <th scope="col"><span className="sr-only">Actions</span></th>
                </tr>
              </thead>
              <tbody>
                {c.items.map((it) => (
                  <tr key={it.id}>
                    <td>
                      <DietMark diet={it.diet} /> {it.name}
                    </td>
                    <td>{formatMoney(it.price)}</td>
                    <td>{taxName(it.tax_class_id)}</td>
                    <td>{it.prep_minutes} min</td>
                    <td>{it.modifier_groups.length || "—"}</td>
                    <td>
                      <Toggle
                        value={it.available}
                        label={`${it.name} available`}
                        text={(on) => (on ? "Yes" : "86’d")}
                        save={(on) => api.updateItem(it.id, { available: on }).then(menu.reload)}
                        onError={a.setError}
                      />
                    </td>
                    <td className="actions">
                      <button onClick={() => setEditItem({ item: it, categoryId: c.id })}>
                        Edit<span className="sr-only"> {it.name}</span>
                      </button>
                      <button
                        onClick={() =>
                          setConfirm({
                            title: `Delete ${it.name}?`,
                            body: "Guests will no longer see it. Past orders and bills are not changed.",
                            go: () => api.deleteItem(it.id).then(menu.reload),
                          })
                        }
                      >
                        Delete<span className="sr-only"> {it.name}</span>
                      </button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
        </section>
      ))}

      {editCat && <CategoryDialog cat={editCat === "new" ? null : editCat} nextSort={m.categories.length} onClose={() => setEditCat(null)} onDone={() => { setEditCat(null); menu.reload(); }} />}
      {editItem && (
        <ItemDialog
          menu={m}
          item={editItem.item ? findItem(m, editItem.item.id) ?? editItem.item : null}
          categoryId={editItem.categoryId}
          onClose={() => setEditItem(null)}
          onSaved={(close) => {
            menu.reload();
            if (close) setEditItem(null);
          }}
        />
      )}
      {confirm && (
        <Confirm title={confirm.title} confirm="Delete" danger onCancel={() => setConfirm(null)} onConfirm={() => confirm.go().then(() => setConfirm(null))}>
          <p>{confirm.body}</p>
        </Confirm>
      )}
    </main>
  );
}

/** A checkbox that moves at once and goes back if the save fails. */
function Toggle(props: { value: boolean; label: string; text: (on: boolean) => string; save: (on: boolean) => Promise<unknown>; onError: (e: string | null) => void }) {
  const [on, setOn] = useState(props.value);
  const [busy, setBusy] = useState(false);
  const [seen, setSeen] = useState(props.value);
  if (props.value !== seen) {
    // The server's value changed (after a reload): follow it.
    setSeen(props.value);
    setOn(props.value);
  }
  return (
    <label className="row" style={{ margin: 0, fontWeight: 400 }}>
      <input
        type="checkbox"
        checked={on}
        disabled={busy}
        onChange={(e) => {
          const next = e.target.checked;
          setOn(next);
          setBusy(true);
          props.onError(null);
          props
            .save(next)
            .catch((err) => {
              setOn(!next);
              props.onError(errorMessage(err));
            })
            .finally(() => setBusy(false));
        }}
      />
      <span className="sr-only">{props.label}</span>
      <span aria-hidden="true">{props.text(on)}</span>
    </label>
  );
}

function findItem(m: AdminMenu, id: string): MenuItem | undefined {
  for (const c of m.categories) for (const i of c.items) if (i.id === id) return i;
  return undefined;
}

function TaxClasses({ classes, onChange }: { classes: TaxClass[]; onChange: () => void }) {
  const api = useAdmin();
  const a = useAction();
  const [name, setName] = useState("");
  const [rate, setRate] = useState("");
  const [edits, setEdits] = useState<Record<string, { name: string; rate: string }>>({});
  const bp = parsePercent(rate);
  return (
    <section className="card stack" aria-labelledby="tax-h">
      <h2 id="tax-h">Tax classes (GST)</h2>
      <p className="small muted">Every dish belongs to one. Changing a rate affects new orders only.</p>
      <table className="data">
        <thead>
          <tr>
            <th scope="col">Name</th>
            <th scope="col">Rate (%)</th>
            <th scope="col"><span className="sr-only">Actions</span></th>
          </tr>
        </thead>
        <tbody>
          {classes.map((t) => {
            const e = edits[t.id] ?? { name: t.name, rate: percentInput(t.rate_bp) };
            const ebp = parsePercent(e.rate);
            const dirty = e.name !== t.name || ebp !== t.rate_bp;
            return (
              <tr key={t.id}>
                <td>
                  <input aria-label={`Name of tax class ${t.name}`} value={e.name} onChange={(x) => setEdits({ ...edits, [t.id]: { ...e, name: x.target.value } })} />
                </td>
                <td>
                  <input aria-label={`Rate of ${t.name} (%)`} inputMode="decimal" value={e.rate} onChange={(x) => setEdits({ ...edits, [t.id]: { ...e, rate: x.target.value } })} style={{ width: 100 }} />
                </td>
                <td className="actions">
                  <button
                    disabled={!dirty || ebp === null || !e.name.trim() || a.busy}
                    onClick={() => void a.run(() => api.updateTax(t.id, { name: e.name.trim(), rate_bp: ebp! }).then(onChange))}
                  >
                    Save<span className="sr-only"> {t.name}</span>
                  </button>
                  <button disabled={a.busy} onClick={() => void a.run(() => api.deleteTax(t.id).then(onChange))}>
                    Delete<span className="sr-only"> {t.name}</span>
                  </button>
                </td>
              </tr>
            );
          })}
          <tr>
            <td>
              <input aria-label="New tax class name" placeholder="e.g. Food" value={name} onChange={(e) => setName(e.target.value)} />
            </td>
            <td>
              <input aria-label="New tax class rate (%)" placeholder="5" inputMode="decimal" value={rate} onChange={(e) => setRate(e.target.value)} style={{ width: 100 }} />
            </td>
            <td className="actions">
              <button
                className="btn-primary"
                disabled={!name.trim() || bp === null || a.busy}
                onClick={() =>
                  void a.run(async () => {
                    await api.createTax({ name: name.trim(), rate_bp: bp! });
                    setName("");
                    setRate("");
                    onChange();
                  })
                }
              >
                Add tax class
              </button>
            </td>
          </tr>
        </tbody>
      </table>
      <ErrorAlert error={a.error} />
    </section>
  );
}

function CategoryDialog(props: { cat: MenuCategory | null; nextSort: number; onClose: () => void; onDone: () => void }) {
  const api = useAdmin();
  const a = useAction();
  const c = props.cat;
  const [name, setName] = useState(c?.name ?? "");
  const [sort, setSort] = useState(String(c?.sort ?? props.nextSort));
  const [windowed, setWindowed] = useState(!!c?.available_from);
  const [from, setFrom] = useState(c?.available_from ?? "07:00");
  const [to, setTo] = useState(c?.available_to ?? "11:00");
  const save = () =>
    a.run(async () => {
      const body = {
        name: name.trim(),
        sort: Number(sort) || 0,
        available_from: windowed ? from : null,
        available_to: windowed ? to : null,
      };
      if (c) await api.updateCategory(c.id, body);
      else await api.createCategory(body);
      props.onDone();
    });
  return (
    <Modal title={c ? `Edit ${c.name}` : "Add category"} onClose={props.onClose}>
      <div className="field">
        <label htmlFor="cn">Name</label>
        <input id="cn" maxLength={80} value={name} onChange={(e) => setName(e.target.value)} />
      </div>
      <div className="field">
        <label htmlFor="cs">Position (lower comes first)</label>
        <input id="cs" type="number" value={sort} onChange={(e) => setSort(e.target.value)} />
      </div>
      <label className="row" style={{ fontWeight: 400 }}>
        <input type="checkbox" checked={windowed} onChange={(e) => setWindowed(e.target.checked)} />
        Only served at certain times (e.g. breakfast)
      </label>
      {windowed && (
        <div className="row">
          <div className="field">
            <label htmlFor="cf">From</label>
            <input id="cf" type="time" value={from} onChange={(e) => setFrom(e.target.value)} />
          </div>
          <div className="field">
            <label htmlFor="ct">Until</label>
            <input id="ct" type="time" value={to} onChange={(e) => setTo(e.target.value)} />
          </div>
        </div>
      )}
      <ErrorAlert error={a.error} />
      <button className="btn-primary btn-block" disabled={!name.trim() || a.busy} onClick={() => void save()}>
        {c ? "Save category" : "Add category"}
      </button>
    </Modal>
  );
}

function ItemDialog(props: { menu: AdminMenu; item: MenuItem | null; categoryId: string; onClose: () => void; onSaved: (close: boolean) => void }) {
  const api = useAdmin();
  const a = useAction();
  const it = props.item;
  const [f, setF] = useState({
    category_id: it?.category_id ?? props.categoryId,
    name: it?.name ?? "",
    description: it?.description ?? "",
    price: it ? toRupeeInput(it.price) : "",
    tax_class_id: it?.tax_class_id ?? props.menu.tax_classes[0]?.id ?? "",
    diet: (it?.diet ?? "veg") as Diet,
    spice_level: String(it?.spice_level ?? 0),
    prep_minutes: String(it?.prep_minutes ?? 15),
    image_url: it?.image_url ?? "",
    available: it?.available ?? true,
  });
  const set = <K extends keyof typeof f>(k: K, v: (typeof f)[K]) => setF((x) => ({ ...x, [k]: v }));
  const price = parseRupees(f.price);
  const prep = Number(f.prep_minutes);
  const valid = f.name.trim() && price !== null && f.tax_class_id && Number.isInteger(prep) && prep >= 1 && prep <= 240;
  const save = () =>
    a.run(async () => {
      const body: ItemInput = {
        category_id: f.category_id,
        name: f.name.trim(),
        description: f.description.trim(),
        price: price!,
        tax_class_id: f.tax_class_id,
        diet: f.diet,
        spice_level: Number(f.spice_level),
        prep_minutes: prep,
        image_url: f.image_url.trim(),
        available: f.available,
        sort: it?.sort ?? 0,
      };
      if (it) await api.updateItem(it.id, body);
      else await api.createItem(body);
      props.onSaved(true);
    });

  return (
    <Modal title={it ? `Edit ${it.name}` : "Add dish"} onClose={props.onClose}>
      {props.menu.tax_classes.length === 0 && <div className="alert alert-warn">Add a tax class first.</div>}
      <div className="field">
        <label htmlFor="in">Name</label>
        <input id="in" maxLength={120} value={f.name} onChange={(e) => set("name", e.target.value)} />
      </div>
      <div className="field">
        <label htmlFor="id">Description</label>
        <textarea id="id" maxLength={1000} rows={2} value={f.description} onChange={(e) => set("description", e.target.value)} />
      </div>
      <div className="row">
        <div className="field">
          <label htmlFor="ip">Price (₹, before tax)</label>
          <input id="ip" inputMode="decimal" value={f.price} onChange={(e) => set("price", e.target.value)} style={{ width: 140 }} />
        </div>
        <div className="field">
          <label htmlFor="it">Tax class</label>
          <select id="it" value={f.tax_class_id} onChange={(e) => set("tax_class_id", e.target.value)}>
            {props.menu.tax_classes.map((t) => (
              <option key={t.id} value={t.id}>
                {t.name} ({percentInput(t.rate_bp)}%)
              </option>
            ))}
          </select>
        </div>
        <div className="field">
          <label htmlFor="ic">Category</label>
          <select id="ic" value={f.category_id} onChange={(e) => set("category_id", e.target.value)}>
            {props.menu.categories.map((c) => (
              <option key={c.id} value={c.id}>
                {c.name}
              </option>
            ))}
          </select>
        </div>
      </div>
      {f.price !== "" && price === null && <div className="hint" style={{ color: "var(--danger)" }}>Enter a price like 180 or 99.50</div>}
      <div className="row">
        <div className="field">
          <label htmlFor="idt">Diet</label>
          <select id="idt" value={f.diet} onChange={(e) => set("diet", e.target.value as Diet)}>
            {DIETS.map(([v, l]) => (
              <option key={v} value={v}>
                {l}
              </option>
            ))}
          </select>
        </div>
        <div className="field">
          <label htmlFor="isp">Spice (0–5)</label>
          <select id="isp" value={f.spice_level} onChange={(e) => set("spice_level", e.target.value)}>
            {[0, 1, 2, 3, 4, 5].map((n) => (
              <option key={n} value={n}>
                {n}
              </option>
            ))}
          </select>
        </div>
        <div className="field">
          <label htmlFor="ipm">Target prep time (minutes)</label>
          <input id="ipm" type="number" min={1} max={240} value={f.prep_minutes} onChange={(e) => set("prep_minutes", e.target.value)} style={{ width: 100 }} />
        </div>
      </div>
      <div className="field">
        <label htmlFor="iu">Photo URL (optional)</label>
        <input id="iu" type="url" maxLength={1000} placeholder="https://…" value={f.image_url} onChange={(e) => set("image_url", e.target.value)} />
      </div>
      <label className="row" style={{ fontWeight: 400 }}>
        <input type="checkbox" checked={f.available} onChange={(e) => set("available", e.target.checked)} />
        Available to order
      </label>
      <ErrorAlert error={a.error} />
      <button className="btn-primary btn-block" disabled={!valid || a.busy} onClick={() => void save()}>
        {it ? "Save dish" : "Add dish"}
      </button>
      {it ? (
        <OptionGroups item={it} onChange={() => props.onSaved(false)} />
      ) : (
        <p className="small muted">Save the dish first, then add options such as size or add-ons.</p>
      )}
    </Modal>
  );
}

function OptionGroups({ item, onChange }: { item: MenuItem; onChange: () => void }) {
  const api = useAdmin();
  const a = useAction();
  const [name, setName] = useState("");
  const [min, setMin] = useState("0");
  const [max, setMax] = useState("1");
  const okRange = (lo: number, hi: number) => Number.isInteger(lo) && Number.isInteger(hi) && lo >= 0 && hi >= 1 && hi <= 50 && lo <= hi;
  return (
    <section className="stack" aria-labelledby="og-h">
      <h3 id="og-h">Options</h3>
      <p className="small muted">For example “Size” (choose exactly 1) or “Add-ons” (choose up to 3).</p>
      {item.modifier_groups.map((g) => (
        <GroupEditor key={g.id} group={g} onChange={onChange} okRange={okRange} />
      ))}
      <div className="card stack">
        <div className="row">
          <div className="field grow">
            <label htmlFor="ng">New option group</label>
            <input id="ng" maxLength={80} placeholder="e.g. Size" value={name} onChange={(e) => setName(e.target.value)} />
          </div>
          <div className="field">
            <label htmlFor="ngmin">Choose at least</label>
            <input id="ngmin" type="number" min={0} max={50} value={min} onChange={(e) => setMin(e.target.value)} style={{ width: 90 }} />
          </div>
          <div className="field">
            <label htmlFor="ngmax">At most</label>
            <input id="ngmax" type="number" min={1} max={50} value={max} onChange={(e) => setMax(e.target.value)} style={{ width: 90 }} />
          </div>
        </div>
        <button
          disabled={!name.trim() || !okRange(Number(min), Number(max)) || a.busy}
          onClick={() =>
            void a.run(async () => {
              await api.createGroup(item.id, { name: name.trim(), min: Number(min), max: Number(max), sort: item.modifier_groups.length });
              setName("");
              onChange();
            })
          }
        >
          Add option group
        </button>
        <ErrorAlert error={a.error} />
      </div>
    </section>
  );
}

function GroupEditor({ group: g, onChange, okRange }: { group: ModifierGroup; onChange: () => void; okRange: (lo: number, hi: number) => boolean }) {
  const api = useAdmin();
  const a = useAction();
  const [name, setName] = useState(g.name);
  const [min, setMin] = useState(String(g.min));
  const [max, setMax] = useState(String(g.max));
  const [optName, setOptName] = useState("");
  const [optPrice, setOptPrice] = useState("0");
  const delta = parseDelta(optPrice);
  const dirty = name !== g.name || Number(min) !== g.min || Number(max) !== g.max;
  return (
    <div className="card stack">
      <div className="row">
        <div className="field grow">
          <label htmlFor={`gn-${g.id}`}>Group name</label>
          <input id={`gn-${g.id}`} value={name} onChange={(e) => setName(e.target.value)} />
        </div>
        <div className="field">
          <label htmlFor={`gmin-${g.id}`}>At least</label>
          <input id={`gmin-${g.id}`} type="number" value={min} onChange={(e) => setMin(e.target.value)} style={{ width: 90 }} />
        </div>
        <div className="field">
          <label htmlFor={`gmax-${g.id}`}>At most</label>
          <input id={`gmax-${g.id}`} type="number" value={max} onChange={(e) => setMax(e.target.value)} style={{ width: 90 }} />
        </div>
      </div>
      <div className="row">
        <button
          disabled={!dirty || !name.trim() || !okRange(Number(min), Number(max)) || a.busy}
          onClick={() => void a.run(() => api.updateGroup(g.id, { name: name.trim(), min: Number(min), max: Number(max) }).then(onChange))}
        >
          Save group<span className="sr-only"> {g.name}</span>
        </button>
        <button disabled={a.busy} onClick={() => void a.run(() => api.deleteGroup(g.id).then(onChange))}>
          Delete group<span className="sr-only"> {g.name}</span>
        </button>
      </div>
      <ul className="list-plain">
        {g.modifiers.map((o) => (
          <li key={o.id} className="spread">
            <span>
              {o.name} <span className="small muted">{o.price_delta === 0 ? "no extra charge" : `${o.price_delta > 0 ? "+" : "−"}${formatMoney(Math.abs(o.price_delta))}`}</span>
            </span>
            <span className="row">
              <Toggle
                value={o.available}
                label={`${o.name} available`}
                text={() => "Available"}
                save={(on) => api.updateModifier(o.id, { available: on }).then(onChange)}
                onError={a.setError}
              />
              <button disabled={a.busy} onClick={() => void a.run(() => api.deleteModifier(o.id).then(onChange))}>
                Delete<span className="sr-only"> option {o.name}</span>
              </button>
            </span>
          </li>
        ))}
      </ul>
      <div className="row">
        <div className="field grow">
          <label htmlFor={`on-${g.id}`}>New option in {g.name}</label>
          <input id={`on-${g.id}`} maxLength={80} placeholder="e.g. Large" value={optName} onChange={(e) => setOptName(e.target.value)} />
        </div>
        <div className="field">
          <label htmlFor={`op-${g.id}`}>Price change (₹)</label>
          <input id={`op-${g.id}`} inputMode="decimal" value={optPrice} onChange={(e) => setOptPrice(e.target.value)} style={{ width: 110 }} />
        </div>
        <button
          disabled={!optName.trim() || delta === null || a.busy}
          onClick={() =>
            void a.run(async () => {
              await api.createModifier(g.id, { name: optName.trim(), price_delta: delta!, available: true, sort: g.modifiers.length });
              setOptName("");
              setOptPrice("0");
              onChange();
            })
          }
        >
          Add option
        </button>
      </div>
      <ErrorAlert error={a.error} />
    </div>
  );
}
