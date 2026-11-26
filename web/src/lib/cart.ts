import { randomId } from "./uuid";
import type { CartLineInput, LineProblem, MenuItem, UUID } from "../api/types";

export interface CartEntry {
  uid: string;
  menu_item_id: UUID;
  name: string;
  qty: number;
  modifier_ids: UUID[];
  modifier_names: string[];
  note: string;
  price_version: number;
  /** Dietary preference tags for this line (C-24). Older stored carts don't have it. */
  tags?: string[];
}

export interface Cart {
  entries: CartEntry[];
  /** Dietary preference tags for the whole round (C-24). */
  tags?: string[];
  /** Idempotency-Key of the submission in flight; reused for retries and the PIN step (C-30). */
  pendingKey: string | null;
  /** Fingerprint of the cart the pending key was issued for; any change issues a new key. */
  pendingFor: string | null;
}

export const emptyCart = (): Cart => ({ entries: [], pendingKey: null, pendingFor: null });

export const newUid = (): string => randomId();

export function toInput(cart: Cart): CartLineInput[] {
  return cart.entries.map((e) => ({
    menu_item_id: e.menu_item_id,
    qty: e.qty,
    modifier_ids: e.modifier_ids,
    note: e.note,
    price_version: e.price_version,
    ...(e.tags?.length ? { tags: e.tags } : {}),
  }));
}

/** The round's tags, if any (sent only when there are some). */
export function roundTags(cart: Cart): { tags?: string[] } {
  return cart.tags?.length ? { tags: cart.tags } : {};
}

export function fingerprint(cart: Cart): string {
  // Unchanged for carts without round tags, so a stored pending key still matches.
  const items = JSON.stringify(toInput(cart));
  return cart.tags?.length ? items + "|" + JSON.stringify(cart.tags) : items;
}

export function setRoundTags(cart: Cart, tags: string[]): Cart {
  return { ...cart, tags };
}

/** Keeps only tags the outlet still offers (an admin may have changed the list). */
export function pruneTags(cart: Cart, offered: string[]): Cart {
  const ok = (t: string) => offered.includes(t);
  const lines = cart.entries.map((e) => (e.tags?.some((t) => !ok(t)) ? { ...e, tags: e.tags.filter(ok) } : e));
  const changed = lines.some((e, i) => e !== cart.entries[i]) || (cart.tags?.some((t) => !ok(t)) ?? false);
  return changed ? { ...cart, entries: lines, tags: cart.tags?.filter(ok) } : cart;
}

/** The key for submitting this cart: the same while the cart is unchanged, a new one otherwise. */
export function submissionKey(cart: Cart): { cart: Cart; key: string } {
  const fp = fingerprint(cart);
  if (cart.pendingKey && cart.pendingFor === fp) return { cart, key: cart.pendingKey };
  const key = randomId();
  return { cart: { ...cart, pendingKey: key, pendingFor: fp }, key };
}

export function addEntry(cart: Cart, entry: Omit<CartEntry, "uid">): Cart {
  return { ...cart, entries: [...cart.entries, { ...entry, uid: newUid() }] };
}

export function updateQty(cart: Cart, uid: string, qty: number): Cart {
  if (qty < 1) return removeEntry(cart, uid);
  return { ...cart, entries: cart.entries.map((e) => (e.uid === uid ? { ...e, qty: Math.min(99, qty) } : e)) };
}

export function removeEntry(cart: Cart, uid: string): Cart {
  return { ...cart, entries: cart.entries.filter((e) => e.uid !== uid) };
}

/** Takes a re-quoted item's new price_version (the guest accepted the new price, C-35). */
export function acceptCurrent(cart: Cart, uid: string, item: MenuItem): Cart {
  return { ...cart, entries: cart.entries.map((e) => (e.uid === uid ? { ...e, price_version: item.price_version, name: item.name } : e)) };
}

/** Problems keyed by entry uid (the server reports them by line index). */
export function problemsByUid(cart: Cart, problems: LineProblem[]): Map<string, LineProblem> {
  const m = new Map<string, LineProblem>();
  for (const p of problems) {
    const e = cart.entries[p.index];
    if (e) m.set(e.uid, p);
  }
  return m;
}

/** Validates a modifier selection against the item's groups (the server re-checks). */
export function selectionError(item: MenuItem, chosen: Set<UUID>): string | null {
  for (const g of item.modifier_groups) {
    const n = g.modifiers.filter((m) => chosen.has(m.id)).length;
    if (n < g.min) return g.min === 1 ? `Choose a ${g.name.toLowerCase()}` : `Choose at least ${g.min} in ${g.name}`;
    if (n > g.max) return `Choose at most ${g.max} in ${g.name}`;
  }
  return null;
}
