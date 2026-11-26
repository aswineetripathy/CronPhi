import { useId, useState } from "react";
import type { Diet, MenuItem } from "../api/types";
import { ItemChooser } from "../components/ItemChooser";
import { DietMark, Spice } from "../components/ui";
import { addEntry } from "../lib/cart";
import { formatMoney } from "../lib/money";
import { PlusIcon, SearchIcon, Zigzag } from "./icons";
import { useSession } from "./Session";

type DietFilter = "all" | "veg" | "vegan";

/** Veg includes vegan dishes; egg and non-veg dishes are neither. */
const dietOk = (d: Diet, f: DietFilter) => f === "all" || (f === "vegan" ? d === "vegan" : d === "veg" || d === "vegan");

/** Search by name, case and accents ignored (C-13). */
const fold = (s: string) => s.normalize("NFD").replace(/\p{M}/gu, "").toLowerCase();

/** Categories and items with photo, price, diet mark and spice; 86'd items greyed live (C-10, C-11).
 * Search by name and Veg / Vegan filters (C-13). */
export function MenuTab() {
  const { menu, cart, setCart, data, outletName } = useSession();
  const [open, setOpen] = useState<MenuItem | null>(null);
  const [added, setAdded] = useState<string | null>(null);
  const [query, setQuery] = useState("");
  const [diet, setDiet] = useState<DietFilter>("all");
  const searchId = useId();

  if (!menu) return <main className="page"><p aria-busy="true">Loading the menu…</p></main>;
  const q = fold(query.trim());
  const filtering = q !== "" || diet !== "all";
  const cats = menu.categories
    .map((c) => ({ ...c, items: c.items.filter((it) => dietOk(it.diet, diet) && (q === "" || fold(it.name).includes(q))) }))
    .filter((c) => c.items.length > 0);
  const shown = cats.reduce((n, c) => n + c.items.length, 0);
  const party = data.session.party_size;
  return (
    <main className="page stack">
      <header className="g-hero">
        {party > 0 && <p className="g-eyebrow">Party of {party}</p>}
        <h1>{outletName ? `Welcome to ${outletName}.` : "Welcome."}</h1>
      </header>
      <div className="menu-tools stack">
        <div className="g-search">
          <label htmlFor={searchId} className="sr-only">
            Search the menu
          </label>
          <SearchIcon />
          <input id={searchId} type="search" placeholder="Search dishes" value={query} onChange={(e) => setQuery(e.target.value)} />
        </div>
        <div className="row" role="group" aria-label="Diet">
          {(
            [
              ["veg", "Veg"],
              ["vegan", "Vegan"],
            ] as const
          ).map(([v, l]) => (
            <button key={v} aria-pressed={diet === v} className={"diet-filter" + (diet === v ? " on" : "")} onClick={() => setDiet(diet === v ? "all" : v)}>
              <span className="veg-dot" aria-hidden="true" />
              {l} only
            </button>
          ))}
        </div>
        {filtering && (
          <p className="small muted" role="status">
            {shown === 0 ? "No dishes match." : `${shown} ${shown === 1 ? "dish" : "dishes"}`}
            {shown === 0 && (
              <>
                {" "}
                <button
                  className="btn-link"
                  onClick={() => {
                    setQuery("");
                    setDiet("all");
                  }}
                >
                  Show everything
                </button>
              </>
            )}
          </p>
        )}
      </div>
      {cats.length > 1 && (
        <nav className="cat-nav" aria-label="Categories">
          {cats.map((c) => (
            <a key={c.id} className="btn" href={`#cat-${c.id}`}>
              <Zigzag className="g-zig" />
              {c.name}
            </a>
          ))}
        </nav>
      )}
      {added && (
        <div className="alert alert-ok" role="status">
          Added {added} to your cart
        </div>
      )}
      {cats.map((c) => (
        <section key={c.id} id={`cat-${c.id}`} className="stack">
          <h2 className="g-section-title">{c.name}</h2>
          {!c.available_now && c.available_from && (
            <p className="small muted">
              Served {c.available_from}–{c.available_to}
            </p>
          )}
          {c.items.map((it) => (
            <button
              key={it.id}
              className={"card item" + (it.available_now ? "" : " unavailable")}
              disabled={!it.available_now}
              onClick={() => setOpen(it)}
            >
              {it.image_url ? <img src={it.image_url} alt="" loading="lazy" /> : null}
              <span className="item-body">
                <span className="spread" style={{ alignItems: "baseline" }}>
                  <span className="item-name">{it.name}</span>
                  <span className="price">{formatMoney(it.price)}</span>
                </span>
                {it.description && <span className="item-desc">{it.description}</span>}
                <span className="row">
                  <DietMark diet={it.diet} />
                  <Spice level={it.spice_level} />
                  {!it.available_now && <span className="g-unavailable">Not available</span>}
                </span>
              </span>
              {it.available_now && (
                <span className="item-add" aria-hidden="true">
                  <PlusIcon />
                </span>
              )}
            </button>
          ))}
        </section>
      ))}
      {open && (
        <ItemChooser
          item={open}
          dietaryTags={menu.dietary_tags}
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
