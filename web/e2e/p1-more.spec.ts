import AxeBuilder from "@axe-core/playwright";
import { expect, test, type Page } from "@playwright/test";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { call, waiterAuth } from "./api";
import type { Seed } from "./global-setup";
import { totp } from "./totp";

// The remaining P1 features through the real UI: menu search and filters (C-13), dietary tags on a
// dish and on the round, shown in the kitchen (C-24), table assignment and "My tables" (W-36,
// W-04), waiter approval of rounds after Request bill (B-04), the admin's tag list and the audit
// log viewer (A-08). Every new screen goes through the accessibility audit.

const seed = (): Seed => JSON.parse(readFileSync(join(import.meta.dirname, ".state", "seed.json"), "utf8"));
const TAGS = ["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa"];
const failures: string[] = [];
async function audit(page: Page, screen: string) {
  const r = await new AxeBuilder({ page }).withTags(TAGS).analyze();
  for (const v of r.violations) {
    if (v.impact === "serious" || v.impact === "critical") failures.push(`${screen}: [${v.impact}] ${v.id} — ${v.help}: ${v.nodes.slice(0, 3).map((n) => n.target.join(" ")).join(", ")}`);
  }
}

test("menu search and filters, dietary tags, assignment, approval after Request bill, tag list and audit log", async ({ browser }) => {
  test.setTimeout(150_000);
  const s = seed();
  const apiWaiter = await waiterAuth(s.apiWaiterPhone, s.apiWaiterPin);

  // ---- A guest at T9.
  const phone = await browser.newContext({ viewport: { width: 390, height: 844 }, isMobile: true });
  const g = await phone.newPage();
  await g.goto(`/t/${s.qrT9}`);
  await g.getByRole("button", { name: "Request table" }).click();
  await expect(g.getByRole("heading", { name: "Waiting for staff to confirm your table" })).toBeVisible(); // the request has reached the server
  const fl = await call<{ seat_requests: { id: string; table_number: string }[] }>("GET", "/api/v1/staff/floor", apiWaiter);
  const seated = await call<{ session: { id: string; pin: string } }>(
    "POST", `/api/v1/staff/seat-requests/${fl.seat_requests.find((r) => r.table_number === "T9")!.id}/confirm`, apiWaiter, {});
  const sid = seated.session.id;

  // ---- Search and diet filters (C-13).
  const dosa = g.getByRole("button", { name: /Masala Dosa/ });
  const cola = g.getByRole("button", { name: /Cola.*₹90\.00/ });
  await g.getByRole("searchbox", { name: "Search the menu" }).fill("DOS");
  await expect(dosa).toBeVisible();
  await expect(cola).toHaveCount(0);
  await expect(g.getByText("1 dish")).toBeVisible();
  await g.getByRole("searchbox", { name: "Search the menu" }).fill("");
  await g.getByRole("button", { name: "Vegan only" }).click();
  await expect(cola).toBeVisible();
  await expect(dosa).toHaveCount(0);
  await audit(g, "guest: menu filtered");
  await g.getByRole("button", { name: "Veg only" }).click(); // vegan dishes count as veg
  await expect(cola).toBeVisible();
  await expect(dosa).toBeVisible();
  await g.getByRole("button", { name: "Veg only" }).click();

  // ---- Dietary tags on a dish and on the whole order (C-24).
  await dosa.click();
  const sheet = g.getByRole("dialog", { name: "Masala Dosa" });
  await sheet.getByLabel("Regular").check();
  await sheet.getByRole("group", { name: "Dietary preferences for this dish" }).getByLabel("Jain").check();
  await audit(g, "guest: dish with dietary tags");
  await sheet.getByRole("button", { name: "Add to cart" }).click();
  await g.getByRole("link", { name: /Cart/ }).click();
  await expect(g.locator(".diet-tag", { hasText: "Jain" })).toBeVisible();
  await g.getByRole("group", { name: "Dietary preferences for the whole order" }).getByLabel("No egg").check();
  await audit(g, "guest: cart with dietary tags");
  await g.getByRole("button", { name: "Place order" }).click();
  await g.getByRole("button", { name: "No allergies / skip" }).click();
  for (const d of seated.session.pin) await g.locator(".pinpad").getByRole("button", { name: d, exact: true }).click();
  await expect(g.getByText("Round 1 sent to the kitchen.")).toBeVisible();
  await expect(g.getByText("Whole order:")).toContainText("No egg");

  // The kitchen screen shows both.
  const kitchen = await browser.newContext({ viewport: { width: 1280, height: 800 } });
  const k = await kitchen.newPage();
  await k.goto("/kds");
  await k.getByLabel("Device token").fill(s.kdsToken);
  await k.getByRole("button", { name: "Connect" }).click();
  const ticket = k.getByRole("article", { name: "Table T9 round 1" });
  await expect(ticket.getByLabel("Dietary preferences for the whole order")).toContainText("No egg");
  await expect(ticket.locator(".diet-tag", { hasText: "Jain" })).toBeVisible();

  // ---- The waiter takes T9 (W-36) and filters to "My tables" (W-04).
  const tablet = await browser.newContext({ viewport: { width: 1180, height: 820 } });
  const w = await tablet.newPage();
  await w.goto("/waiter");
  await w.getByLabel("Phone").fill(s.waiterPhone);
  await w.getByLabel("6-digit staff PIN").fill(s.waiterPin);
  await w.getByRole("button", { name: "Sign in" }).click();
  await w.getByRole("button", { name: "Assign tables" }).click();
  await expect(w.getByRole("heading", { name: "Assign tables" })).toBeVisible();
  const t9 = w.getByRole("button", { name: /^T9/ });
  await t9.click();
  await expect(t9).toHaveAttribute("aria-pressed", "true");
  await audit(w, "waiter: assign tables");
  await w.getByRole("link", { name: "Back to the floor" }).click();
  await w.getByRole("button", { name: /^My tables \(1\)$/ }).click();
  const tiles = w.locator(".grid-tables .tile");
  await expect(tiles).toHaveCount(1);
  await expect(tiles.first()).toContainText("T9");
  await expect(tiles.first()).toContainText("Yours");
  await audit(w, "waiter: floor, my tables");

  // ---- Request bill, then order more: it waits for the waiter (B-04).
  await g.getByRole("link", { name: "Bill" }).click();
  await g.getByRole("button", { name: "Request bill" }).click();
  await g.getByRole("dialog").getByRole("button", { name: "Request bill" }).click();
  await g.getByRole("link", { name: "Menu" }).click();
  await cola.click();
  await g.getByRole("button", { name: "Add to cart" }).click();
  await g.getByRole("link", { name: /Cart/ }).click();
  await expect(g.getByText("your waiter will approve this order")).toBeVisible();
  await g.getByRole("button", { name: "Send for approval" }).click();
  await expect(g.getByText("Waiting for your waiter to approve this order")).toBeVisible();
  await audit(g, "guest: order waiting for approval");
  await expect(k.getByRole("article", { name: "Table T9 round 2" })).toHaveCount(0);

  const ask = w.getByRole("listitem").filter({ hasText: "T9 · Order waiting for your approval" });
  await expect(ask).toBeVisible();
  await expect(w.locator(".tile", { hasText: "T9" }).getByText("Approve order")).toBeVisible();
  await ask.getByRole("button", { name: "Open table" }).click();
  await expect(w.getByText("The table ordered this after asking for the bill.")).toBeVisible();
  await expect(w.locator(".chip", { hasText: "Awaiting approval" })).toBeVisible();
  await expect(w.locator(".chip", { hasText: "Waiting for PIN" })).toHaveCount(0);
  await audit(w, "waiter: round waiting for approval");
  await w.getByRole("button", { name: "Approve and send this order" }).click();
  await expect(w.locator(".card").filter({ hasText: "Round 2" })).toBeVisible();
  await expect(k.getByRole("article", { name: "Table T9 round 2" })).toBeVisible();
  await expect(g.getByText("Waiting for your waiter to approve this order")).toHaveCount(0);
  await g.getByRole("link", { name: "Orders" }).click();
  await expect(g.getByRole("heading", { name: "Round 2" })).toBeVisible();

  // …and a declined one: the guest sees why.
  await g.getByRole("link", { name: "Menu" }).click();
  await cola.click();
  await g.getByRole("button", { name: "Add to cart" }).click();
  await g.getByRole("link", { name: /Cart/ }).click();
  await g.getByRole("button", { name: "Send for approval" }).click();
  await w.getByRole("button", { name: "Decline this order" }).click();
  const dd = w.getByRole("dialog", { name: "Decline this order?" });
  await dd.getByLabel("Reason for the guest (optional)").fill("The kitchen is closing");
  await audit(w, "waiter: decline dialog");
  await dd.getByRole("button", { name: "Decline order" }).click();
  await expect(g.getByText("Your waiter declined this order: The kitchen is closing")).toBeVisible();
  await expect(w.getByRole("button", { name: "Decline this order" })).toHaveCount(0);

  // ---- Admin: the tag list (C-24) and the audit log (A-08).
  const desk = await browser.newContext({ viewport: { width: 1280, height: 860 } });
  const a = await desk.newPage();
  await a.goto("/admin");
  await a.getByLabel("Email").fill(s.consoleEmail);
  await a.getByLabel("Password").fill(s.consolePassword);
  // A step ahead of the code the admin console test used (codes are single-use; ±1 step is accepted).
  await a.getByLabel("Authenticator code").fill(totp(s.consoleSecret, Date.now() + 30_000));
  await a.getByRole("button", { name: "Sign in" }).click();
  await a.getByRole("link", { name: "Settings" }).click();
  await a.getByLabel("New dietary preference").fill("Satvik");
  await a.getByRole("button", { name: "Add preference" }).click();
  await audit(a, "admin: settings with dietary tags");
  await a.getByRole("button", { name: "Save settings" }).click();
  await expect(a.getByText("Settings saved.")).toBeVisible();
  // Open menus pick it up live.
  await g.getByRole("link", { name: "Menu" }).click();
  await dosa.click();
  await expect(g.getByRole("dialog", { name: "Masala Dosa" }).getByLabel("Satvik")).toBeVisible();
  await g.keyboard.press("Escape");
  await a.getByRole("button", { name: "Remove Satvik" }).click();
  await a.getByRole("button", { name: "Save settings" }).click();
  await expect(a.getByText("Settings saved.")).toBeVisible();

  await a.getByRole("link", { name: "Audit log" }).click();
  await a.getByLabel("Table", { exact: true }).selectOption({ label: "T9" });
  await a.getByRole("button", { name: "Show" }).click();
  const log = a.getByRole("region", { name: "Audit entries" });
  for (const action of ["Order approved", "Order rejected", "Order awaiting approval", "Table assigned", "Session opened"]) {
    await expect(log.getByRole("cell", { name: action, exact: true }).first()).toBeVisible();
  }
  await expect(log.getByRole("row").filter({ hasText: "Order rejected" })).toContainText("The kitchen is closing");
  await audit(a, "admin: audit log");
  await a.getByLabel("Action", { exact: true }).selectOption({ label: "Order approved" });
  await a.getByRole("button", { name: "Show" }).click();
  await expect(log.locator("tbody tr")).toHaveCount(1);

  // Tidy up: T9 unassigned and closed.
  const due = await call<{ bill: { balance: number } }>("GET", `/api/v1/staff/sessions/${sid}`, apiWaiter);
  await call("POST", `/api/v1/staff/sessions/${sid}/payments`, apiWaiter, { method: "cash", amount: due.bill.balance });
  await call("POST", `/api/v1/staff/sessions/${sid}/close`, apiWaiter, {});
  await w.goto("/waiter/assign");
  await w.getByRole("button", { name: /^T9/ }).click();
  await expect(w.getByRole("button", { name: /^T9/ })).toHaveAttribute("aria-pressed", "false");
  await w.goto("/waiter");
  await w.getByRole("button", { name: /^My tables/ }).click(); // leave the filter off for later tests

  for (const c of [phone, kitchen, tablet, desk]) await c.close();
  expect(failures, failures.join("\n")).toEqual([]);
});
