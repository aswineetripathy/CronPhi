import { describe, expect, it } from "vitest";
import { formatMoney, formatRate } from "./money";
import { addEntry, emptyCart, problemsByUid, removeEntry, selectionError, submissionKey, updateQty } from "./cart";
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
