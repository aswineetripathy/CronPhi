import { useState } from "react";
import type { MenuItem } from "../api/types";
import { ItemChooser } from "../components/ItemChooser";
import { DietMark, Spice } from "../components/ui";
import { addEntry } from "../lib/cart";
import { formatMoney } from "../lib/money";
import { useSession } from "./Session";

/** Categories and items with photo, price, diet mark and spice; 86'd items greyed live (C-10, C-11). */
export function MenuTab() {
  const { menu, cart, setCart } = useSession();
  const [open, setOpen] = useState<MenuItem | null>(null);
  const [added, setAdded] = useState<string | null>(null);

  if (!menu) return <main className="page"><p aria-busy="true">Loading the menu…</p></main>;
  const cats = menu.categories.filter((c) => c.items.length > 0);
  return (
    <main className="page stack">
      <nav className="cat-nav" aria-label="Categories">
        {cats.map((c) => (
          <a key={c.id} className="btn" href={`#cat-${c.id}`}>
            {c.name}
          </a>
        ))}
      </nav>
      {added && (
        <div className="alert alert-ok" role="status">
          Added {added} to your cart
        </div>
      )}
      {cats.map((c) => (
        <section key={c.id} id={`cat-${c.id}`} className="stack">
          <h2>{c.name}</h2>
          {!c.available_now && c.available_from && (
            <p className="small muted">Available {c.available_from}–{c.available_to}</p>
          )}
          {c.items.map((it) => (
            <button
              key={it.id}
              className={"card item" + (it.available_now ? "" : " unavailable")}
              disabled={!it.available_now}
              onClick={() => setOpen(it)}
              aria-label={`${it.name}, ${formatMoney(it.price)}${it.available_now ? "" : ", not available"}`}
            >
              {it.image_url ? <img src={it.image_url} alt="" loading="lazy" /> : null}
              <span className="grow stack" style={{ display: "block" }}>
                <span className="spread">
                  <strong>{it.name}</strong>
                  <span className="price">{formatMoney(it.price)}</span>
                </span>
                <span className="row">
                  <DietMark diet={it.diet} />
                  <Spice level={it.spice_level} />
                  {!it.available_now && <strong className="small">Not available</strong>}
                </span>
                {it.description && <span className="small muted" style={{ display: "block" }}>{it.description}</span>}
              </span>
            </button>
          ))}
        </section>
      ))}
      {open && (
        <ItemChooser
          item={open}
          onClose={() => setOpen(null)}
          onAdd={(ch) => {
            setCart(addEntry(cart, { menu_item_id: open.id, name: open.name, price_version: open.price_version, ...ch }));
            setAdded(open.name);
            setOpen(null);
            setTimeout(() => setAdded(null), 2500);
          }}
        />
      )}
    </main>
  );
}
