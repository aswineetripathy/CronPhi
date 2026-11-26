import { useId, useState } from "react";
import type { MenuItem, UUID } from "../api/types";
import { selectionError } from "../lib/cart";
import { formatMoney } from "../lib/money";
import { DietMark, Modal, Spice } from "./ui";

export interface Chosen {
  qty: number;
  modifier_ids: UUID[];
  modifier_names: string[];
  note: string;
  tags: string[];
}

const NOTE_MAX = 200;

/** Item detail: quantity, modifier groups (required/optional, single/multi) and a note (C-12). */
export function ItemChooser(props: {
  item: MenuItem;
  onAdd: (c: Chosen) => void;
  onClose: () => void;
  addLabel?: string;
  /** The outlet's dietary preference tags (C-24). */
  dietaryTags?: string[];
}) {
  const { item } = props;
  const [qty, setQty] = useState(1);
  const [chosen, setChosen] = useState<Set<UUID>>(() => {
    // Preselect the only choice of a required single-choice group.
    const s = new Set<UUID>();
    for (const g of item.modifier_groups) {
      const avail = g.modifiers.filter((m) => m.available);
      if (g.min === 1 && g.max === 1 && avail.length === 1) s.add(avail[0]!.id);
    }
    return s;
  });
  const [note, setNote] = useState("");
  const [tags, setTags] = useState<string[]>([]);
  const [touched, setTouched] = useState(false);
  const noteId = useId();
  const err = selectionError(item, chosen);

  const toggle = (groupId: UUID, id: UUID, single: boolean) => {
    setChosen((prev) => {
      const next = new Set(prev);
      if (single) {
        const g = item.modifier_groups.find((x) => x.id === groupId);
        g?.modifiers.forEach((m) => next.delete(m.id));
        next.add(id);
      } else if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  };

  const add = () => {
    setTouched(true);
    if (err) return;
    const mods = item.modifier_groups.flatMap((g) => g.modifiers.filter((m) => chosen.has(m.id)));
    props.onAdd({ qty, modifier_ids: mods.map((m) => m.id), modifier_names: mods.map((m) => m.name), note: note.trim(), tags });
  };

  return (
    <Modal title={item.name} onClose={props.onClose}>
      {item.image_url && <img src={item.image_url} alt="" style={{ width: "100%", maxHeight: 220, objectFit: "cover", borderRadius: 12 }} />}
      <div className="row">
        <DietMark diet={item.diet} />
        <Spice level={item.spice_level} />
        <span className="price">{formatMoney(item.price)}</span>
      </div>
      {item.description && <p className="muted">{item.description}</p>}

      {item.modifier_groups.map((g) => {
        const single = g.max === 1;
        const count = g.modifiers.filter((m) => chosen.has(m.id)).length;
        return (
          <fieldset key={g.id} className="card" style={{ margin: 0 }}>
            <legend style={{ fontWeight: 700, padding: "0 4px" }}>
              {g.name}{" "}
              <span className="small muted">
                {g.min > 0 ? (g.min === g.max ? `Choose ${g.min}` : `Choose ${g.min}–${g.max}`) : g.max > 1 ? `Optional, up to ${g.max}` : "Optional"}
              </span>
            </legend>
            {g.modifiers.map((m) => {
              const checked = chosen.has(m.id);
              const disabled = !m.available || (!single && !checked && count >= g.max);
              return (
                <label key={m.id} className="toggle-row" style={{ fontWeight: 400, minHeight: 44 }}>
                  <span>
                    {m.name}
                    {!m.available && <span className="muted"> (not available)</span>}
                  </span>
                  <span className="row">
                    {m.price_delta !== 0 && <span className="small">{m.price_delta > 0 ? "+" : ""}{formatMoney(m.price_delta)}</span>}
                    <input
                      type={single ? "radio" : "checkbox"}
                      name={g.id}
                      checked={checked}
                      disabled={disabled}
                      onChange={() => toggle(g.id, m.id, single)}
                      style={{ width: 24, minHeight: 24 }}
                    />
                  </span>
                </label>
              );
            })}
          </fieldset>
        );
      })}

      {(props.dietaryTags?.length ?? 0) > 0 && (
        <TagPicker legend="Dietary preferences for this dish" offered={props.dietaryTags!} value={tags} onChange={setTags} />
      )}

      <div className="field">
        <label htmlFor={noteId}>Note for the kitchen</label>
        <textarea id={noteId} maxLength={NOTE_MAX} value={note} onChange={(e) => setNote(e.target.value)} placeholder="e.g. less oil, extra chutney" />
        <div className="hint">{note.length}/{NOTE_MAX}</div>
      </div>

      <div className="spread">
        <div className="qty" role="group" aria-label="Quantity">
          <button onClick={() => setQty((q) => Math.max(1, q - 1))} aria-label="Fewer">−</button>
          <output aria-live="polite">{qty}</output>
          <button onClick={() => setQty((q) => Math.min(99, q + 1))} aria-label="More">+</button>
        </div>
        <button className="btn-primary grow" onClick={add}>
          {props.addLabel ?? "Add to cart"}
        </button>
      </div>
      {touched && err && (
        <div className="alert alert-danger" role="alert">
          {err}
        </div>
      )}
    </Modal>
  );
}

/** Dietary preference tags as toggles (C-24), e.g. Jain, No garlic. */
export function TagPicker(props: { legend: string; offered: string[]; value: string[]; onChange: (tags: string[]) => void }) {
  return (
    <fieldset className="tag-picker">
      <legend>{props.legend}</legend>
      <div className="row">
        {props.offered.map((t) => {
          const on = props.value.includes(t);
          return (
            <label key={t} className={"tag-toggle" + (on ? " on" : "")}>
              <input
                type="checkbox"
                checked={on}
                onChange={() => props.onChange(on ? props.value.filter((x) => x !== t) : [...props.value, t])}
              />
              {t}
            </label>
          );
        })}
      </div>
    </fieldset>
  );
}
