import { describe, expect, it } from "vitest";
import { formatMoney, formatRate } from "./money";
import { addEntry, emptyCart, problemsByUid, removeEntry, selectionError, submissionKey, updateQty, fingerprint, toInput, roundTags, setRoundTags, pruneTags } from "./cart";
import type { MenuItem } from "../api/types";

describe("money", () => {
  it("formats integer paise in Indian grouping", () => {
    expect(formatMoney(18050)).toBe("₹180.50");
    expect(formatMoney(12345678)).toBe("₹1,23,456.78");
    expect(formatMoney(0)).toBe("₹0.00");
    expect(formatMoney(-20)).toBe("−₹0.20");
    expect(() => formatMoney(1.5)).toThrow();
  });
  it("formats basis-point rates", () => {
    expect(formatRate(500)).toBe("5%");
    expect(formatRate(1800)).toBe("18%");
    expect(formatRate(250)).toBe("2.5%");
    expect(formatRate(1225)).toBe("12.25%");
  });
});

const entry = { menu_item_id: "i1", name: "Dosa", qty: 1, modifier_ids: [], modifier_names: [], note: "", price_version: 1 };

describe("cart", () => {
  it("keeps the same idempotency key until the cart changes", () => {
    let c = addEntry(emptyCart(), entry);
    const a = submissionKey(c);
    c = a.cart;
    const b = submissionKey(c);
    expect(b.key).toBe(a.key);
    c = updateQty(c, c.entries[0]!.uid, 2);
    expect(submissionKey(c).key).not.toBe(a.key);
  });
  it("removes lines at qty 0 and caps at 99", () => {
    let c = addEntry(emptyCart(), entry);
    const uid = c.entries[0]!.uid;
    expect(updateQty(c, uid, 500).entries[0]!.qty).toBe(99);
    c = updateQty(c, uid, 0);
    expect(c.entries).toHaveLength(0);
    expect(removeEntry(c, "nope").entries).toHaveLength(0);
  });
  it("maps server problems (by index) to lines", () => {
    let c = addEntry(addEntry(emptyCart(), entry), { ...entry, name: "Cola" });
    const m = problemsByUid(c, [{ index: 1, menu_item_id: "i1", reason: "item_unavailable", message: "Not available" }]);
    expect(m.get(c.entries[1]!.uid)?.reason).toBe("item_unavailable");
    expect(m.has(c.entries[0]!.uid)).toBe(false);
    c = removeEntry(c, c.entries[0]!.uid);
  });
  it("checks modifier group bounds", () => {
    const item = {
      modifier_groups: [{ id: "g", name: "Size", min: 1, max: 1, modifiers: [{ id: "s" }, { id: "l" }] }],
    } as unknown as MenuItem;
    expect(selectionError(item, new Set())).toBe("Choose a size");
    expect(selectionError(item, new Set(["s", "l"]))).toBe("Choose at most 1 in Size");
    expect(selectionError(item, new Set(["l"]))).toBeNull();
  });
});

import { parseRupees, toRupeeInput } from "./rupees";

describe("rupee input", () => {
  it("parses typed amounts into integer paise without floats", () => {
    expect(parseRupees("348")).toBe(34800);
    expect(parseRupees("348.5")).toBe(34850);
    expect(parseRupees("1,234.05")).toBe(123405);
    expect(parseRupees("₹ 0.10")).toBe(10);
    expect(parseRupees("0.1")).toBe(10);
    expect(parseRupees("12.345")).toBeNull();
    expect(parseRupees("-5")).toBeNull();
    expect(parseRupees("abc")).toBeNull();
    expect(toRupeeInput(34805)).toBe("348.05");
  });
});

describe("cart dietary tags (C-24)", () => {
  const base = {
    entries: [{ uid: "a", menu_item_id: "m1", name: "Dosa", qty: 1, modifier_ids: [], modifier_names: [], note: "", price_version: 3 }],
    pendingKey: null,
    pendingFor: null,
  };
  it("leaves carts without tags exactly as before (stored keys still match)", () => {
    expect(fingerprint(base)).toBe(JSON.stringify([{ menu_item_id: "m1", qty: 1, modifier_ids: [], note: "", price_version: 3 }]));
    expect(toInput({ ...base, tags: [] })[0]).not.toHaveProperty("tags");
    expect(roundTags({ ...base, tags: [] })).toEqual({});
  });
  it("sends tags only when there are some, and any change gives a new key", () => {
    const tagged = { ...base, entries: [{ ...base.entries[0]!, tags: ["Jain"] }], tags: ["No egg"] };
    expect(toInput(tagged)[0]!.tags).toEqual(["Jain"]);
    expect(roundTags(tagged)).toEqual({ tags: ["No egg"] });
    const k1 = submissionKey(tagged);
    expect(submissionKey(k1.cart).key).toBe(k1.key);
    expect(submissionKey(setRoundTags(k1.cart, [])).key).not.toBe(k1.key);
  });
  it("drops tags the outlet no longer offers, and is a no-op otherwise", () => {
    const tagged = { ...base, entries: [{ ...base.entries[0]!, tags: ["Jain", "Keto"] }], tags: ["Keto"] };
    const p = pruneTags(tagged, ["Jain"]);
    expect(p.entries[0]!.tags).toEqual(["Jain"]);
    expect(p.tags).toEqual([]);
    expect(pruneTags(p, ["Jain"])).toBe(p);
  });
});

describe("randomId on a plain-HTTP page (no crypto.randomUUID)", () => {
  it("still makes distinct v4 UUIDs", async () => {
    const { randomId } = await import("./uuid");
    const orig = crypto.randomUUID;
    Object.defineProperty(crypto, "randomUUID", { value: undefined, configurable: true });
    try {
      const a = randomId();
      const b = randomId();
      expect(a).toMatch(/^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/);
      expect(a).not.toBe(b);
      // the cart works there too
      expect(submissionKey(emptyCart()).key).toMatch(/^[0-9a-f-]{36}$/);
    } finally {
      Object.defineProperty(crypto, "randomUUID", { value: orig, configurable: true });
    }
  });
});
